package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/concernedrat/hindsight-proxy/internal/config"
	"github.com/concernedrat/hindsight-proxy/internal/gate"
	"github.com/concernedrat/hindsight-proxy/internal/hindsight"
	"github.com/concernedrat/hindsight-proxy/internal/inject"
	"github.com/concernedrat/hindsight-proxy/internal/retain"
	"github.com/concernedrat/hindsight-proxy/internal/stats"
)

const system = `You are Claude Code.
# Environment
 - Primary working directory: /home/user/Bender
 - Is a git repository: true`

func body(stream bool, msgs ...string) []byte {
	m := map[string]any{
		"model":               "claude-opus-5-5",
		"max_tokens":          100,
		"system":              []map[string]any{{"type": "text", "text": system, "cache_control": map[string]string{"type": "ephemeral"}}},
		"tools":               []map[string]any{{"name": "Bash", "input_schema": map[string]any{"type": "object"}}},
		"metadata":            map[string]string{"user_id": "user_abc_account_def_session_11111111-2222-3333-4444-555555555555"},
		"stream":              stream,
		"extra_unknown_field": map[string]any{"keep": true},
	}
	var list []json.RawMessage
	for _, s := range msgs {
		list = append(list, json.RawMessage(s))
	}
	m["messages"] = list
	b, _ := json.Marshal(m)
	return b
}

// fakeHindsight records retains and answers recalls.
type fakeHindsight struct {
	mu      sync.Mutex
	retains []map[string]any
	recalls []string
}

func (f *fakeHindsight) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/default/banks/team/memories/recall", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		f.recalls = append(f.recalls, req["query"].(string))
		f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{
			{"id": "1", "text": "bender is retired as of 2026-10-14.", "mentioned_at": "2026-10-14T15:00:00Z", "scores": map[string]float64{"final": 0.9}},
			{"id": "2", "text": "noise", "scores": map[string]float64{"final": 0.05}},
		}})
	})
	mux.HandleFunc("POST /v1/default/banks/team/memories", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		f.retains = append(f.retains, req)
		f.mu.Unlock()
		w.Write([]byte(`{"status":"accepted"}`))
	})
	mux.HandleFunc("GET /v1/default/banks/team/knowledge-base/tree", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"roots": []map[string]any{
			{"id": "kf-1", "kind": "folder", "name": "bender", "children": []map[string]any{
				{"id": "kp-1", "kind": "page", "name": "Overview"},
				{"id": "kp-2", "kind": "page", "name": "Hard rules and gotchas"},
			}},
		}})
	})
	mux.HandleFunc("GET /v1/default/banks/team/knowledge-base/pages/kp-1", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"content": "## Overview\nBender is a Go MCP server."})
	})
	mux.HandleFunc("GET /v1/default/banks/team/knowledge-base/pages/kp-2", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"content": "No content yet."})
	})
	return mux
}

// fakeUpstream records request bodies and streams a fixed answer.
type fakeUpstream struct {
	mu     sync.Mutex
	bodies [][]byte
	stop   string
	stops  []string // per-request stop reasons, consumed in order; falls back to stop
}

func (u *fakeUpstream) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		u.mu.Lock()
		u.bodies = append(u.bodies, b)
		stop := u.stop
		if len(u.stops) > 0 {
			stop, u.stops = u.stops[0], u.stops[1:]
		}
		u.mu.Unlock()
		if r.Header.Get("x-api-key") != "sk-test" {
			http.Error(w, "no key", 401)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		events := []string{
			`event: message_start` + "\n" + `data: {"type":"message_start","message":{"id":"m1"}}`,
			`event: content_block_start` + "\n" + `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`event: content_block_delta` + "\n" + `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Bender was retired "}}`,
			`event: content_block_delta` + "\n" + `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"because Hindsight won."}}`,
			`event: content_block_stop` + "\n" + `data: {"type":"content_block_stop","index":0}`,
			`event: message_delta` + "\n" + `data: {"type":"message_delta","delta":{"stop_reason":"` + stop + `"},"usage":{"output_tokens":9}}`,
			`event: message_stop` + "\n" + `data: {"type":"message_stop"}`,
		}
		for _, e := range events {
			fmt.Fprint(w, e+"\n\n")
			fl.Flush()
		}
	})
}

func newTestProxy(t *testing.T, hsURL, upURL string) (*Proxy, *retain.Worker) {
	t.Helper()
	cfg := config.Default()
	cfg.Upstream = upURL
	cfg.Hindsight.URL = hsURL
	cfg.Recall.MinScore = 0.3
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	hs := hindsight.New(hsURL, "team")
	g := gate.New("", "x", upURL, time.Second, log) // heuristics only
	st, err := stats.Open(":memory:", 100, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := retain.New(hs, 8, 4000, st, log)
	p, err := New(cfg, hs, g, w, st, log)
	if err != nil {
		t.Fatal(err)
	}
	return p, w
}

func TestEndToEnd(t *testing.T) {
	fh := &fakeHindsight{}
	hsSrv := httptest.NewServer(fh.handler())
	defer hsSrv.Close()
	fu := &fakeUpstream{stop: "end_turn"}
	upSrv := httptest.NewServer(fu.handler())
	defer upSrv.Close()
	p, w := newTestProxy(t, hsSrv.URL, upSrv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)
	srv := httptest.NewServer(p)
	defer srv.Close()

	post := func(b []byte) string {
		req, _ := http.NewRequest("POST", srv.URL+"/v1/messages", bytes.NewReader(b))
		req.Header.Set("x-api-key", "sk-test")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("status %d: %s", resp.StatusCode, out)
		}
		return string(out)
	}

	// Turn 1: human prompt → bootstrap + recall injected, stream passed through.
	first := `{"role":"user","content":"why did we retire bender?"}`
	out := post(body(true, first))
	if !strings.Contains(out, "because Hindsight won.") {
		t.Fatalf("stream not passed through: %s", out)
	}
	sent := fu.bodies[0]
	var got map[string]json.RawMessage
	json.Unmarshal(sent, &got)
	if _, ok := got["extra_unknown_field"]; !ok {
		t.Fatal("unknown top-level field dropped")
	}
	req, _ := parseRequest(sent)
	last := req.messages[len(req.messages)-1]
	blocks := last.blocks()
	if len(blocks) != 2 {
		t.Fatalf("want 2 blocks (prompt + memory), got %d: %s", len(blocks), last.raw)
	}
	var mem block
	json.Unmarshal(blocks[1], &mem)
	if !strings.Contains(mem.Text, `kind="standing-pages"`) || !strings.Contains(mem.Text, "Bender is a Go MCP server") {
		t.Errorf("bootstrap page missing: %s", mem.Text)
	}
	if strings.Contains(mem.Text, "No content yet") {
		t.Errorf("empty page injected")
	}
	if !strings.Contains(mem.Text, "[2026-10-14] bender is retired") || strings.Contains(mem.Text, "noise") {
		t.Errorf("recall filtering wrong: %s", mem.Text)
	}
	if fh.recalls[0] != "why did we retire bender?" {
		t.Errorf("fallback query = %q", fh.recalls[0])
	}
	if last.humanText() != "why did we retire bender?" {
		t.Errorf("humanText after injection = %q", last.humanText())
	}

	// Retain happens in the background after end_turn.
	deadline := time.Now().Add(3 * time.Second)
	for {
		fh.mu.Lock()
		n := len(fh.retains)
		fh.mu.Unlock()
		if n == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(fh.retains) != 1 {
		t.Fatalf("want 1 retain, got %d", len(fh.retains))
	}
	items := fh.retains[0]["items"].([]any)
	content := items[0].(map[string]any)["content"].(string)
	if !strings.Contains(content, "User: why did we retire bender?") || !strings.Contains(content, "Assistant: Bender was retired because Hindsight won.") {
		t.Errorf("retain content: %s", content)
	}
	if fh.retains[0]["async"] != true || fh.retains[0]["operation_id"] == "" {
		t.Errorf("retain not async/idempotent: %v", fh.retains[0])
	}

	// Turn 2: tool-loop continuation is untouched (no recall, no retain).
	toolLoop := body(true, first,
		`{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}`,
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"},{"type":"text","text":"<system-reminder>x</system-reminder>"}]}`)
	post(toolLoop)
	if len(fh.recalls) != 1 {
		t.Errorf("tool loop triggered recall")
	}
	// But the first user message got its injection re-inserted.
	req2, _ := parseRequest(fu.bodies[1])
	if b := req2.messages[0].blocks(); len(b) != 2 {
		t.Errorf("injection not re-inserted on history: %d blocks", len(b))
	} else {
		var again block
		json.Unmarshal(b[1], &again)
		if again.Text != mem.Text {
			t.Errorf("re-inserted block differs")
		}
	}

	// Turn 3: a short ack is transient: no recall, history still re-inserted.
	ack := body(true, first,
		`{"role":"assistant","content":[{"type":"text","text":"Because Hindsight won."}]}`,
		`{"role":"user","content":"ok"}`)
	post(ack)
	if len(fh.recalls) != 1 {
		t.Errorf("ack triggered recall")
	}
	req3, _ := parseRequest(fu.bodies[2])
	if b := req3.messages[0].blocks(); len(b) != 2 {
		t.Errorf("history injection lost on turn 3")
	}
	if b := req3.messages[2].blocks(); len(b) != 1 {
		t.Errorf("ack got an injection: %s", req3.messages[2].raw)
	}

	// Side call without tools is a pure pass-through.
	side := []byte(`{"model":"claude-haiku-5-5","max_tokens":10,"messages":[{"role":"user","content":"title?"}]}`)
	post(side)
	if !bytes.Equal(fu.bodies[3], side) {
		t.Errorf("side call modified: %s", fu.bodies[3])
	}
}

func TestNoRetainWithoutEndTurn(t *testing.T) {
	fh := &fakeHindsight{}
	hsSrv := httptest.NewServer(fh.handler())
	defer hsSrv.Close()
	fu := &fakeUpstream{stop: "tool_use"}
	upSrv := httptest.NewServer(fu.handler())
	defer upSrv.Close()
	p, w := newTestProxy(t, hsSrv.URL, upSrv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)
	srv := httptest.NewServer(p)
	defer srv.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/v1/messages", bytes.NewReader(body(true, `{"role":"user","content":"list the files please"}`)))
	req.Header.Set("x-api-key", "sk-test")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.ReadAll(resp.Body)
	resp.Body.Close()
	time.Sleep(200 * time.Millisecond)
	if len(fh.retains) != 0 {
		t.Errorf("retained on tool_use stop")
	}
}

// A turn that uses tools ends on a later request than the one carrying the
// prompt: the prompt's response stops with tool_use and the final text
// arrives on a tool-loop continuation. That continuation is where the
// turn is retained, with the original prompt and the final answer.
func TestRetainAfterToolLoop(t *testing.T) {
	fh := &fakeHindsight{}
	hsSrv := httptest.NewServer(fh.handler())
	defer hsSrv.Close()
	fu := &fakeUpstream{stops: []string{"tool_use", "tool_use", "end_turn", "end_turn", "end_turn"}}
	upSrv := httptest.NewServer(fu.handler())
	defer upSrv.Close()
	p, w := newTestProxy(t, hsSrv.URL, upSrv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)
	srv := httptest.NewServer(p)
	defer srv.Close()
	post := func(b []byte) {
		req, _ := http.NewRequest("POST", srv.URL+"/v1/messages", bytes.NewReader(b))
		req.Header.Set("x-api-key", "sk-test")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.ReadAll(resp.Body)
		resp.Body.Close()
	}
	retains := func() int {
		fh.mu.Lock()
		defer fh.mu.Unlock()
		return len(fh.retains)
	}
	waitRetains := func(n int) {
		deadline := time.Now().Add(3 * time.Second)
		for retains() < n && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
	}

	prompt := `{"role":"user","content":"why did we retire bender?"}`
	call1 := `{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}`
	result1 := `{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}`
	call2 := `{"role":"assistant","content":[{"type":"text","text":"Checking the log too."},{"type":"tool_use","id":"t2","name":"Bash","input":{}}]}`
	result2 := `{"role":"user","content":[{"type":"tool_result","tool_use_id":"t2","content":"ok"},{"type":"text","text":"<system-reminder>x</system-reminder>"}]}`

	// Claude Code's status-line side call ("Describe your most recent
	// action") shares the parent's session id, carries tools, runs in the
	// middle of the parent's tool loop and ends at once. The test gate's
	// fallback classifies it as recall, so it is retained on its own, which
	// is the harsher case (a concurrent subagent is retainable too): it must
	// neither clear the parent's open turn nor lend its prompt to it.
	sideCall := `{"role":"user","content":"Describe your most recent action in 3-5 words"}`

	post(body(true, prompt))                           // stops tool_use
	post(body(true, prompt, call1, result1))           // stops tool_use
	post(body(true, prompt, call1, result1, sideCall)) // side call, stops end_turn
	waitRetains(1)
	if n := retains(); n != 1 {
		t.Fatalf("want the side call retained on its own, got %d retains", n)
	}
	retained := func(i int) (string, any) {
		fh.mu.Lock()
		defer fh.mu.Unlock()
		item := fh.retains[i]["items"].([]any)[0].(map[string]any)
		return item["content"].(string), item["document_id"]
	}
	if c, id := retained(0); !strings.Contains(c, "User: Describe your most recent action") || id != "session:11111111-2222-3333-4444-555555555555:turn:"+inject.Key(3, "Describe your most recent action in 3-5 words") {
		t.Errorf("side call retained under the wrong turn: %v %s", id, c)
	}
	post(body(true, prompt, call1, result1, call2, result2)) // stops end_turn
	waitRetains(2)
	if n := retains(); n != 2 {
		t.Fatalf("want the parent turn retained after its tool loop ended, got %d retains", n)
	}
	content, id := retained(1)
	if !strings.Contains(content, "User: why did we retire bender?") {
		t.Errorf("retain lost the prompt: %s", content)
	}
	if strings.Contains(content, "Describe your most recent action") {
		t.Errorf("retain carries the side call's prompt: %s", content)
	}
	if !strings.Contains(content, "Assistant: Bender was retired because Hindsight won.") {
		t.Errorf("retain lost the final answer: %s", content)
	}
	if want := "session:11111111-2222-3333-4444-555555555555:turn:" + inject.Key(0, "why did we retire bender?"); id != want {
		t.Errorf("document_id = %v, want %s", id, want)
	}

	// The turn is closed: a stray resend of its continuation retains
	// nothing, even though it ends with end_turn. (A continuation of a turn
	// the proxy never saw open is a different case: TestRetainAfterRestart.)
	post(body(true, prompt, call1, result1, call2, result2, call1, result1))
	time.Sleep(200 * time.Millisecond)
	if n := retains(); n != 2 {
		t.Errorf("a continuation with no open turn was retained: %d", n)
	}
}

// A proxy restart loses the pending map. The turn that was open when it
// stopped goes on: its next continuation carries the whole conversation,
// so the proxy rebuilds the turn from it and still retains the final
// answer under the original prompt's key. A second, stray resend of the
// finished continuation is not retained again.
func TestRetainAfterRestart(t *testing.T) {
	fh := &fakeHindsight{}
	hsSrv := httptest.NewServer(fh.handler())
	defer hsSrv.Close()
	fu := &fakeUpstream{stops: []string{"tool_use", "end_turn", "end_turn"}}
	upSrv := httptest.NewServer(fu.handler())
	defer upSrv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	post := func(p *Proxy, b []byte) {
		srv := httptest.NewServer(p)
		defer srv.Close()
		req, _ := http.NewRequest("POST", srv.URL+"/v1/messages", bytes.NewReader(b))
		req.Header.Set("x-api-key", "sk-test")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.ReadAll(resp.Body)
		resp.Body.Close()
	}
	retains := func() int {
		fh.mu.Lock()
		defer fh.mu.Unlock()
		return len(fh.retains)
	}
	prompt := `{"role":"user","content":"why did we retire bender?"}`
	call1 := `{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}`
	result1 := `{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}`

	p1, w1 := newTestProxy(t, hsSrv.URL, upSrv.URL)
	w1.Start(ctx)
	post(p1, body(true, prompt)) // stops tool_use: the turn is open in p1

	// Restart: a fresh proxy with an empty pending map.
	p2, w2 := newTestProxy(t, hsSrv.URL, upSrv.URL)
	w2.Start(ctx)
	post(p2, body(true, prompt, call1, result1)) // stops end_turn
	deadline := time.Now().Add(3 * time.Second)
	for retains() < 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := retains(); n != 1 {
		t.Fatalf("want the turn retained after a restart mid-turn, got %d retains", n)
	}
	fh.mu.Lock()
	item := fh.retains[0]["items"].([]any)[0].(map[string]any)
	fh.mu.Unlock()
	content := item["content"].(string)
	if !strings.Contains(content, "User: why did we retire bender?") {
		t.Errorf("rebuilt turn lost the prompt: %s", content)
	}
	if !strings.Contains(content, "Assistant: Bender was retired because Hindsight won.") {
		t.Errorf("rebuilt turn lost the final answer: %s", content)
	}
	if want := "session:11111111-2222-3333-4444-555555555555:turn:" + inject.Key(0, "why did we retire bender?"); item["document_id"] != want {
		t.Errorf("document_id = %v, want %s", item["document_id"], want)
	}
	turns := p2.stats.Turns(10, "", false)
	if len(turns) != 1 || turns[0].Via != "rebuilt" || turns[0].Retained != "queued" || turns[0].Msg != 0 {
		t.Errorf("rebuilt turn not recorded as such: %+v", turns)
	}

	// The turn is now closed in p2: a stray resend is not rebuilt again.
	post(p2, body(true, prompt, call1, result1))
	time.Sleep(200 * time.Millisecond)
	if n := retains(); n != 1 {
		t.Errorf("a resend of a finished turn was retained again: %d", n)
	}
}

// After a restart, a NEW turn whose prompt carries no text (an image-only
// message) looks like a continuation: its last message has no human text
// and the nearest earlier human message is the previous, finished turn's
// prompt. Neither map survives the restart, so the request shape is the
// only fence: the previous turn's assistant message called no tool, so
// that turn ended, and nothing is rebuilt or retained under its key.
func TestNoRebuildOfFinishedTurnAfterRestart(t *testing.T) {
	fh := &fakeHindsight{}
	hsSrv := httptest.NewServer(fh.handler())
	defer hsSrv.Close()
	fu := &fakeUpstream{stop: "end_turn"}
	upSrv := httptest.NewServer(fu.handler())
	defer upSrv.Close()
	p, w := newTestProxy(t, hsSrv.URL, upSrv.URL) // fresh: nothing pending, nothing closed
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)
	srv := httptest.NewServer(p)
	defer srv.Close()
	prompt := `{"role":"user","content":"why did we retire bender?"}`
	answer := `{"role":"assistant","content":[{"type":"text","text":"Bender was retired because Hindsight won."}]}`
	image := `{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}},{"type":"text","text":"<system-reminder>x</system-reminder>"}]}`
	req, _ := http.NewRequest("POST", srv.URL+"/v1/messages", bytes.NewReader(body(true, prompt, answer, image)))
	req.Header.Set("x-api-key", "sk-test")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.ReadAll(resp.Body)
	resp.Body.Close()
	time.Sleep(200 * time.Millisecond)
	fh.mu.Lock()
	n := len(fh.retains)
	fh.mu.Unlock()
	if n != 0 {
		t.Errorf("the image turn was retained under the finished turn's prompt: %d retains", n)
	}
	if turns := p.stats.Turns(10, "", false); len(turns) != 0 {
		t.Errorf("a finished turn was rebuilt: %+v", turns)
	}
}

func TestProjectSlug(t *testing.T) {
	cases := map[string]string{
		system: "bender",
		"Primary working directory: /home/user/Some-Project\n": "some-project",
		"no cwd here": "",
	}
	for in, want := range cases {
		if got := projectSlug(in); got != want {
			t.Errorf("projectSlug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTeeJSON(t *testing.T) {
	var got result
	tr := newTee(io.NopCloser(strings.NewReader(`{"stop_reason":"end_turn","content":[{"type":"thinking","thinking":"hmm"},{"type":"text","text":"hi"}]}`)), false, func(r result) { got = r })
	io.ReadAll(tr)
	tr.Close()
	if got.StopReason != "end_turn" || strings.TrimSpace(got.Text) != "hi" {
		t.Errorf("tee json: %+v", got)
	}
}
