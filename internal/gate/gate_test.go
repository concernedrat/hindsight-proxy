package gate

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	d, err := Parse("Sure:\n```json\n{\"intent\":\"recall\",\"query\":\"bender retirement reason hindsight\"}\n```")
	if err != nil || d.Intent != Recall || d.Query == "" {
		t.Fatalf("parse: %v %+v", err, d)
	}
	if _, err := Parse(`{"intent":"recall"}`); err == nil {
		t.Error("recall without query accepted")
	}
	if _, err := Parse(`{"intent":"weird"}`); err == nil {
		t.Error("unknown intent accepted")
	}
	if _, err := Parse("no json"); err == nil {
		t.Error("prose accepted")
	}
	d, _ = Parse(`{"intent":"retain","remember":"Jorge decided X","kind":"decision"}`)
	if !d.WantsRetain() || d.WantsRecall() {
		t.Errorf("retain flags: %+v", d)
	}
}

func TestPreGate(t *testing.T) {
	g := New("", "m", "http://x", time.Second, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for _, p := range []string{"ok", "OK!", "yes", "continue", "go ahead", "/clear", "thanks", "k"} {
		if d := g.Classify(context.Background(), Input{Prompt: p}); d.Intent != Transient {
			t.Errorf("%q → %s, want transient", p, d.Intent)
		}
	}
	d := g.Classify(context.Background(), Input{Prompt: "Remember: the UI lives at /_/. Then reply with exactly: noted"})
	if d.Intent != Both || d.Remember != "the UI lives at /_/." || d.Source != "regex" {
		t.Errorf("explicit remember: %+v", d)
	}
	if d := g.Classify(context.Background(), Input{Prompt: "what was the last thing we worked on?"}); !d.Recent {
		t.Errorf("recent not detected: %+v", d)
	}
	d = g.Classify(context.Background(), Input{Prompt: "why did we stop using that driver?"})
	if d.Intent != Recall || d.Source != "fallback" || d.Query == "" || d.Recent {
		t.Errorf("fallback: %+v", d)
	}
}
