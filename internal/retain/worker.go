// Package retain writes finished turns back to Hindsight from a background
// queue so the response path never waits on memory.
package retain

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/concernedrat/hindsight-proxy/internal/hindsight"
	"github.com/concernedrat/hindsight-proxy/internal/stats"
)

// Turn is one finished exchange.
type Turn struct {
	Session   string
	Project   string
	Index     int    // position of the user message in the conversation
	Key       string // inject.Key of the prompt: tells apart turns that share session and index (subagents)
	Intent    string
	Prompt    string
	Answer    string
	Timestamp time.Time
}

// Fact is an explicit "remember this" statement.
type Fact struct {
	Session string
	Project string
	Kind    string
	Text    string
}

// Worker drains the queue.
type Worker struct {
	hs       *hindsight.Client
	log      *slog.Logger
	maxChars int
	queue    chan func(context.Context)
	wg       sync.WaitGroup
	stats    *stats.Store
}

// New returns a worker with a bounded queue.
func New(hs *hindsight.Client, size, maxChars int, st *stats.Store, log *slog.Logger) *Worker {
	if size <= 0 {
		size = 64
	}
	return &Worker{hs: hs, log: log, maxChars: maxChars, stats: st, queue: make(chan func(context.Context), size)}
}

// Depth returns the queued jobs and the queue capacity.
func (w *Worker) Depth() (int, int) { return len(w.queue), cap(w.queue) }

// Start runs the worker until ctx is cancelled.
func (w *Worker) Start(ctx context.Context) {
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case job := <-w.queue:
				jctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				job(jctx)
				cancel()
			}
		}
	}()
}

// Drain processes what is queued, bounded by ctx, then stops.
func (w *Worker) Drain(ctx context.Context) {
	for {
		select {
		case job := <-w.queue:
			job(ctx)
		default:
			return
		}
	}
}

// Wait blocks until the worker goroutine has exited.
func (w *Worker) Wait() { w.wg.Wait() }

func (w *Worker) enqueue(job func(context.Context)) {
	select {
	case w.queue <- job:
	default:
		// Full: drop the oldest so the newest turn is kept.
		select {
		case <-w.queue:
			w.stats.Count(func(c *stats.Counters) { c.RetainDropped++ })
		default:
		}
		select {
		case w.queue <- job:
		default:
		}
	}
}

var fenceRe = regexp.MustCompile("(?s)```.*?```")

// Clean strips fenced code and clips to max characters.
func Clean(s string, max int) string {
	s = fenceRe.ReplaceAllString(s, "[code omitted]")
	s = strings.TrimSpace(s)
	if len(s) > max {
		s = s[:max] + "…"
	}
	return s
}

// Skip reports whether a turn carries nothing worth remembering.
func Skip(t Turn) bool {
	if strings.TrimSpace(t.Answer) == "" {
		return true
	}
	return t.Intent == "transient" && len(t.Answer) < 400
}

// Enqueue queues a turn for retain and reports whether it was queued.
func (w *Worker) Enqueue(t Turn) bool {
	if Skip(t) {
		w.stats.Count(func(c *stats.Counters) { c.RetainSkipped++ })
		return false
	}
	prompt := Clean(t.Prompt, w.maxChars)
	answer := Clean(t.Answer, w.maxChars)
	content := fmt.Sprintf("Transcript of one Claude Code turn in project %s on %s. Keep only durable facts about the project or the user; the assistant's remarks about its own memory or context are not facts.\n\nUser: %s\n\nAssistant: %s",
		t.Project, t.Timestamp.Format("2006-01-02"), prompt, answer)
	item := hindsight.Item{
		Content:    content,
		Timestamp:  t.Timestamp.UTC().Format(time.RFC3339),
		Context:    "claude code turn",
		Tags:       []string{"project:" + t.Project, "kind:journal"},
		DocumentID: fmt.Sprintf("session:%s:turn:%s", t.Session, t.Key),
		Metadata:   map[string]string{"session": t.Session, "intent": t.Intent, "source": "hindsight-proxy"},
	}
	opID := uuidFrom(t.Session, t.Key)
	w.stats.Count(func(c *stats.Counters) { c.RetainQueued++ })
	w.enqueue(func(ctx context.Context) {
		ev := stats.Retain{Kind: "turn", Project: t.Project, Session: t.Session, Turn: t.Index, Chars: len(content), Text: content}
		if err := w.hs.Retain(ctx, []hindsight.Item{item}, true, opID); err != nil {
			w.log.Warn("retain: turn failed", "session", t.Session, "turn", t.Index, "err", err)
			ev.Err = err.Error()
			w.stats.Count(func(c *stats.Counters) { c.RetainFailed++ })
		} else {
			ev.OK = true
			w.stats.Count(func(c *stats.Counters) { c.RetainOK++ })
			w.log.Info("retain: turn stored", "session", t.Session, "turn", t.Index, "chars", len(content))
		}
		w.stats.AddRetain(ev)
	})
	return true
}

// EnqueueFact stores an explicit statement right away (synchronously on
// the worker so it is recallable soon after).
func (w *Worker) EnqueueFact(f Fact) {
	kind := f.Kind
	if kind == "" {
		kind = "note"
	}
	item := hindsight.Item{
		Content:   f.Text,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Context:   "stated by the user in a claude code session",
		Tags:      []string{"project:" + f.Project, "kind:" + kind},
		Metadata:  map[string]string{"session": f.Session, "source": "hindsight-proxy"},
	}
	w.stats.Count(func(c *stats.Counters) { c.RetainQueued++ })
	w.enqueue(func(ctx context.Context) {
		ev := stats.Retain{Kind: "fact", Project: f.Project, Session: f.Session, Chars: len(f.Text), Text: f.Text}
		if err := w.hs.Retain(ctx, []hindsight.Item{item}, false, ""); err != nil {
			w.log.Warn("retain: fact failed", "err", err)
			ev.Err = err.Error()
			w.stats.Count(func(c *stats.Counters) { c.RetainFailed++ })
		} else {
			ev.OK = true
			w.stats.Count(func(c *stats.Counters) { c.RetainOK++ })
			w.log.Info("retain: fact stored", "kind", kind, "text", f.Text)
		}
		w.stats.AddRetain(ev)
	})
}

// uuidFrom derives a stable UUID (v4 layout) from a session and turn.
func uuidFrom(session, key string) string {
	h := sha256.Sum256([]byte(session + ":" + key))
	b := h[:16]
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
