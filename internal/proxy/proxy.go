// Package proxy is the HTTP layer: a reverse proxy to the Anthropic API that
// enriches main-loop requests with recalled memory and hands finished turns
// to the retain worker.
package proxy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/concernedrat/hindsight-proxy/internal/config"
	"github.com/concernedrat/hindsight-proxy/internal/gate"
	"github.com/concernedrat/hindsight-proxy/internal/hindsight"
	"github.com/concernedrat/hindsight-proxy/internal/inject"
	"github.com/concernedrat/hindsight-proxy/internal/retain"
	"github.com/concernedrat/hindsight-proxy/internal/stats"
)

// Proxy serves the API.
type Proxy struct {
	cfg      config.Config
	upstream *url.URL
	rp       *httputil.ReverseProxy
	hs       *hindsight.Client
	gate     *gate.Gate
	sessions *inject.Sessions
	worker   *retain.Worker
	log      *slog.Logger
	settings *SettingsStore
	stats    *stats.Store

	// pending holds the human turns whose answer has not yet ended. A turn
	// that uses tools spans several requests: the one carrying the prompt
	// ends with stop_reason tool_use, and the final text arrives on a later
	// tool-loop continuation. Keeping the state here lets the continuation's
	// response be tapped and the turn retained on end_turn.
	//
	// The key is the session plus the prompt's position and content (the
	// same key the cache re-insertion uses), never the session alone:
	// subagents and the status-line side call share the parent's session
	// id, carry tools, and run in the middle of the parent's turn, so a
	// per-session entry would be overwritten or cleared by them.
	pendingMu sync.Mutex
	pending   map[string]*turnState
	// closed remembers the keys of turns that ended, so a stray resend of
	// a finished turn's continuation is not rebuilt and retained twice.
	// A continuation whose key is in neither map belongs to a turn that
	// was open when the proxy last stopped: its state is rebuilt from the
	// request itself, which carries the whole conversation.
	closed map[string]time.Time
}

// New wires the components.
func New(cfg config.Config, hs *hindsight.Client, g *gate.Gate, w *retain.Worker, st *stats.Store, log *slog.Logger) (*Proxy, error) {
	u, err := url.Parse(cfg.Upstream)
	if err != nil {
		return nil, fmt.Errorf("upstream: %w", err)
	}
	p := &Proxy{
		cfg:      cfg,
		upstream: u,
		hs:       hs,
		gate:     g,
		sessions: inject.NewSessions(200, 24*time.Hour),
		worker:   w,
		log:      log,
		settings: NewSettings(cfg, st),
		stats:    st,
		pending:  map[string]*turnState{},
		closed:   map[string]time.Time{},
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true // so the tee sees plain bytes
	transport.ResponseHeaderTimeout = 0 // long thinking turns
	p.rp = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(u)
			r.Out.Host = u.Host
			r.Out.Header.Del("Accept-Encoding")
		},
		Transport:      transport,
		FlushInterval:  -1,
		ModifyResponse: p.modifyResponse,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Error("upstream error", "path", r.URL.Path, "err", err)
			http.Error(w, "hindsight-proxy: upstream error: "+err.Error(), http.StatusBadGateway)
		},
	}
	return p, nil
}

// Settings exposes the runtime knobs.
func (p *Proxy) Settings() *SettingsStore { return p.settings }

// Gate reports the gate in use.
func (p *Proxy) Gate() *gate.Gate { return p.gate }

type ctxKey struct{}

// turnState travels with a main-loop request to the response tee.
type turnState struct {
	session string
	project string
	index   int
	intent  string
	prompt  string
	stream  bool
	id      int64 // stats record
	started time.Time
}

// key identifies the turn among the open ones.
func (st *turnState) key() string { return st.session + "|" + inject.Key(st.index, st.prompt) }

// maxPending bounds the pending map; a session whose turn never ends (the
// user interrupted, the client died) would otherwise leak its state.
const maxPending = 200

// setPending records st as an open turn. A request with no session id
// cannot be matched to its continuation, so it is not tracked. A resend of
// the same prompt at the same position (a client retry) replaces the
// earlier state; an open turn that never ends (the user interrupted it) is
// evicted by the cap, oldest first.
func (p *Proxy) setPending(st *turnState) {
	if st.session == "" {
		return
	}
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	if _, exists := p.pending[st.key()]; !exists && len(p.pending) >= maxPending {
		var oldest string
		var at time.Time
		for id, s := range p.pending {
			if oldest == "" || s.started.Before(at) {
				oldest, at = id, s.started
			}
		}
		o := p.pending[oldest]
		delete(p.pending, oldest)
		p.log.Warn("pending turn evicted at cap; rebuilt from its next continuation if still open", "session", short(o.session), "msg", o.index, "age", time.Since(o.started).Round(time.Second))
	}
	p.pending[st.key()] = st
}

// continuationOf finds the open turn a tool-loop continuation belongs to:
// the nearest earlier human message is its prompt. A turn that is in
// neither map was open when the proxy last stopped (a restart mid-turn
// loses the pending map), so its state is rebuilt from the request, which
// carries the whole conversation; otherwise the turn's final answer would
// never be retained. The intent is not re-gated: it only decides whether a
// short answer is skipped, and a turn long enough to span a restart is
// kept.
func (p *Proxy) continuationOf(session string, req *request, last int) *turnState {
	if session == "" {
		return nil
	}
	msgs := req.messages
	for i := last - 1; i >= 0; i-- {
		t := msgs[i].humanText()
		if t == "" {
			continue
		}
		key := session + "|" + inject.Key(i, t)
		p.pendingMu.Lock()
		st := p.pending[key]
		_, done := p.closed[key]
		p.pendingMu.Unlock()
		if st != nil || done {
			return st
		}
		// Rebuild only when the request itself shows the turn is open:
		// every assistant message since the prompt called a tool. One
		// that did not ended the turn, and this request is a later turn
		// whose prompt carries no text (an image, say); attaching it to
		// the earlier prompt would retain its answer under that prompt's
		// key. Neither map survives a restart, so this is the fence.
		for j := i + 1; j < last; j++ {
			if msgs[j].Role == "assistant" && !msgs[j].callsTool() {
				return nil
			}
		}
		return p.rebuildPending(session, req, i, t)
	}
	return nil
}

// rebuildPending registers a turn whose prompt request the proxy never
// saw (or lost on restart) from one of its continuations.
func (p *Proxy) rebuildPending(session string, req *request, index int, prompt string) *turnState {
	project := projectSlug(req.systemText())
	if project == "" {
		project = projectSlug(req.contextText())
	}
	if project == "" {
		project = "global"
	}
	st := &turnState{session: session, project: project, index: index, intent: "recall", prompt: prompt, started: time.Now()}
	if s, ok := req.top["stream"]; ok && string(s) == "true" {
		st.stream = true
	}
	st.id = p.stats.AddTurn(stats.Turn{
		Project: project, Session: session, Msg: index,
		Intent: st.intent, Via: "rebuilt", Prompt: prompt,
	})
	p.log.Info("turn rebuilt from continuation", "project", project, "session", short(session), "msg", index)
	p.setPending(st)
	return st
}

// clearPending forgets st once its turn ended, unless a retry of the same
// prompt has already replaced it.
func (p *Proxy) clearPending(st *turnState) {
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	if p.pending[st.key()] == st {
		delete(p.pending, st.key())
	}
	if len(p.closed) >= maxPending {
		var oldest string
		var at time.Time
		for k, t := range p.closed {
			if oldest == "" || t.Before(at) {
				oldest, at = k, t
			}
		}
		delete(p.closed, oldest)
	}
	p.closed[st.key()] = time.Now()
}

// ServeHTTP handles every request; only POST /v1/messages gets memory.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.log.Debug("request", "method", r.Method, "path", r.URL.Path, "auth", authKind(r.Header))
	p.stats.Count(func(c *stats.Counters) { c.Requests++ })
	if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
		p.rp.ServeHTTP(w, r)
		return
	}
	body, err := io.ReadAll(r.Body)
	r.Body.Close()
	if err != nil {
		http.Error(w, "read body: "+err.Error(), http.StatusBadRequest)
		return
	}
	newBody, state := p.enrich(r.Context(), body)
	r.Body = io.NopCloser(bytes.NewReader(newBody))
	r.ContentLength = int64(len(newBody))
	r.Header.Set("Content-Length", fmt.Sprint(len(newBody)))
	if state != nil {
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, state))
	}
	p.rp.ServeHTTP(w, r)
}

// enrich decides whether the request is a human turn of the agent's main
// loop and, if so, injects memory. Any failure returns the body unchanged.
func (p *Proxy) enrich(ctx context.Context, body []byte) ([]byte, *turnState) {
	req, err := parseRequest(body)
	if err != nil {
		p.log.Debug("skip: unparsable body", "err", err, "bytes", len(body))
		return body, nil
	}
	if len(req.messages) == 0 || !req.hasTools() {
		p.log.Debug("skip: side call", "messages", len(req.messages), "tools", req.hasTools(), "bytes", len(body))
		p.stats.Count(func(c *stats.Counters) { c.Passthrough++ })
		return body, nil
	}
	set := p.settings.Get()
	// The human turn is the last user message; Claude Code may append
	// mid-conversation system messages after it.
	last := -1
	for i := len(req.messages) - 1; i >= 0; i-- {
		if req.messages[i].Role == "user" {
			last = i
			break
		}
	}
	if last < 0 {
		return body, nil
	}
	session := req.sessionID()
	started := time.Now()

	// Re-insert earlier injections on every main-loop request, tool-loop
	// continuations included, so the cached prefix stays identical.
	reinserted := 0
	for i := 0; i < last; i++ {
		t := req.messages[i].humanText()
		if t == "" {
			continue
		}
		if blk, ok := p.sessions.Get(session, inject.Key(i, t)); ok {
			if m, err := req.messages[i].withAppendedText(blk); err == nil {
				req.messages[i] = m
				reinserted++
			}
		}
	}

	prompt := req.messages[last].humanText()
	if prompt == "" { // tool-loop continuation: nothing new to recall
		// The turn's answer may end on this request, so its state rides
		// along for the response tee.
		cont := p.continuationOf(session, req, last)
		p.log.Debug("skip: no human text in last message", "msg", last, "role", req.messages[last].Role, "reinserted", reinserted, "pending", cont != nil)
		p.stats.Count(func(c *stats.Counters) { c.ToolLoop++ })
		if reinserted == 0 {
			return body, cont
		}
		out, err := req.encode()
		if err != nil {
			return body, cont
		}
		return out, cont
	}
	project := projectSlug(req.systemText())
	if project == "" {
		project = projectSlug(req.contextText())
	}
	if project == "" {
		project = "global"
	}
	st := &turnState{session: session, project: project, index: last, prompt: prompt, started: started}
	if s, ok := req.top["stream"]; ok && string(s) == "true" {
		st.stream = true
	}

	var blocks []string
	firstTurn := !p.sessions.Known(session)
	if set.RecallEnabled && set.Bootstrap && firstTurn {
		if b := p.bootstrap(ctx, project); b != "" {
			blocks = append(blocks, b)
		}
	}

	recent := recentTurns(req.messages[:last], 4)
	d := p.gate.Classify(ctx, gate.Input{Project: project, Recent: recent, Prompt: prompt})
	st.intent = string(d.Intent)
	gateMS := time.Since(started).Milliseconds()
	p.stats.Count(func(c *stats.Counters) {
		c.MainTurns++
		switch d.Source {
		case "llm":
			c.GateLLM++
		case "regex":
			c.GateRegex++
		default:
			c.GateFallback++
		}
	})

	recalled, kept, belowScore := 0, 0, 0
	if set.RecallEnabled && d.WantsRecall() {
		ms, err := p.hs.Recall(ctx, hindsight.RecallRequest{
			Query:              d.Query,
			Tags:               []string{"project:" + project, "project:global"},
			TagsMatch:          "any",
			Budget:             "mid",
			MaxTokens:          set.MaxTokens * 3,
			PreferObservations: true,
			QueryTimestamp:     time.Now().UTC().Format(time.RFC3339),
		})
		if err != nil {
			p.log.Warn("recall failed", "err", err)
			p.stats.Count(func(c *stats.Counters) { c.RecallErrors++ })
		} else {
			p.stats.Count(func(c *stats.Counters) { c.Recalls++ })
			recalled = len(ms)
			var k []hindsight.Memory
			k, belowScore = inject.Filter(ms, set.MinScore, set.MaxTokens)
			kept = len(k)
			if b := inject.Memories(project, k); b != "" {
				blocks = append(blocks, b)
			}
		}
	}
	if set.RecallEnabled && d.WantsRecall() && d.Recent {
		ms, err := p.hs.Recent(ctx, []string{"project:" + project, "project:global"}, time.Now().Add(-14*24*time.Hour), 40)
		if err != nil {
			p.log.Warn("recent failed", "err", err)
		} else if b := inject.Recent(project, ms, set.MaxTokens); b != "" {
			blocks = append(blocks, b)
		}
	}
	if d.WantsRetain() && set.RetainEnabled {
		p.worker.EnqueueFact(retain.Fact{Session: session, Project: project, Kind: d.Kind, Text: d.Remember})
	}

	block := strings.Join(blocks, "\n\n")
	p.sessions.Put(session, inject.Key(last, prompt), block)
	if block != "" {
		if m, err := req.messages[last].withAppendedText(block); err == nil {
			req.messages[last] = m
		}
	}
	p.log.Info("turn",
		"project", project, "session", short(session), "msg", last,
		"intent", d.Intent, "via", d.Source, "query", d.Query, "recent", d.Recent,
		"recalled", recalled, "kept", kept, "below_score", belowScore,
		"injected_tokens", inject.Tokens(block), "reinserted", reinserted,
		"bootstrap", firstTurn, "gate_ms", gateMS, "total_ms", time.Since(started).Milliseconds())
	p.stats.Count(func(c *stats.Counters) { c.InjectedTokens += int64(inject.Tokens(block)) })
	st.id = p.stats.AddTurn(stats.Turn{
		Project: project, Session: session, Msg: last,
		Intent: string(d.Intent), Via: d.Source, Query: d.Query, Remember: d.Remember, Recent: d.Recent,
		Recalled: recalled, Kept: kept, BelowScore: belowScore,
		InjectedTokens: inject.Tokens(block), Reinserted: reinserted, Bootstrap: firstTurn,
		GateMS: gateMS, TotalMS: time.Since(started).Milliseconds(),
		Prompt: prompt, Block: block,
	})

	out, err := req.encode()
	if err != nil {
		p.log.Error("encode failed, forwarding original", "err", err)
		return body, nil
	}
	p.setPending(st) // published last: intent and stats id are set, and the continuation can read them
	return out, st
}

// bootstrap fetches the standing knowledge pages for the project.
func (p *Proxy) bootstrap(ctx context.Context, project string) string {
	roots, err := p.hs.Tree(ctx)
	if err != nil {
		p.log.Warn("bootstrap: tree failed", "err", err)
		return ""
	}
	var pages []inject.Page
	add := func(folder, title string) {
		for _, f := range roots {
			if f.Kind != "folder" || !strings.EqualFold(f.Name, folder) {
				continue
			}
			for _, c := range f.Children {
				if c.Kind == "page" && strings.EqualFold(c.Name, title) {
					body, err := p.hs.Page(ctx, c.ID)
					if err != nil {
						p.log.Warn("bootstrap: page failed", "page", c.Name, "err", err)
						continue
					}
					pages = append(pages, inject.Page{Title: folder + " / " + c.Name, Body: body})
				}
			}
		}
	}
	add("global", "Hard rules for every agent")
	add(project, "Overview")
	add(project, "Hard rules and gotchas")
	add(project, "Current state")
	return inject.Bootstrap(project, pages, p.settings.Get().BootstrapMaxTokens)
}

// recentTurns returns the last n human/assistant text exchanges.
func recentTurns(msgs []message, n int) []gate.Turn {
	var out []gate.Turn
	for i := len(msgs) - 1; i >= 0 && len(out) < n*2; i-- {
		var t gate.Turn
		if s := msgs[i].humanText(); s != "" {
			t = gate.Turn{Role: "user", Text: s}
		} else if s := msgs[i].assistantText(); s != "" {
			t = gate.Turn{Role: "assistant", Text: s}
		} else {
			continue
		}
		out = append(out, t)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// modifyResponse attaches the tee to main-loop responses.
func (p *Proxy) modifyResponse(resp *http.Response) error {
	st, _ := resp.Request.Context().Value(ctxKey{}).(*turnState)
	if st == nil || resp.StatusCode != http.StatusOK {
		return nil
	}
	streaming := strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream")
	resp.Body = newTee(resp.Body, streaming, func(r result) {
		p.stats.UpdateTurn(st.id, func(t *stats.Turn) {
			t.StopReason = r.StopReason
			t.AnswerChars = len(r.Text)
		})
		if r.StopReason != "end_turn" {
			return // tool_use: the turn goes on, its state stays pending
		}
		p.clearPending(st)
		if !p.settings.Get().RetainEnabled {
			return
		}
		queued := p.worker.Enqueue(retain.Turn{
			Session:   st.session,
			Project:   st.project,
			Index:     st.index,
			Key:       inject.Key(st.index, st.prompt),
			Intent:    st.intent,
			Prompt:    st.prompt,
			Answer:    r.Text,
			Timestamp: time.Now(),
		})
		p.stats.UpdateTurn(st.id, func(t *stats.Turn) {
			if queued {
				t.Retained = "queued"
			} else {
				t.Retained = "skipped"
			}
		})
	})
	return nil
}

// authKind names the credential type on a request without logging it.
func authKind(h http.Header) string {
	switch {
	case h.Get("x-api-key") != "":
		return "api-key"
	case strings.HasPrefix(h.Get("Authorization"), "Bearer "):
		return "bearer"
	}
	return "none"
}

func short(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}
