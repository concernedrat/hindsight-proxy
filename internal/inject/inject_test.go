package inject

import (
	"strings"
	"testing"
	"time"

	"github.com/concernedrat/hindsight-proxy/internal/hindsight"
)

func mem(text string, score float64) hindsight.Memory {
	return hindsight.Memory{Text: text, Scores: map[string]float64{"final": score}}
}

func TestFilter(t *testing.T) {
	ms := []hindsight.Memory{mem("low", 0.1), mem("b", 0.5), mem("a", 0.9), mem("B", 0.4), mem(strings.Repeat("x", 4000), 0.8)}
	kept, below := Filter(ms, 0.3, 1000)
	if below != 1 {
		t.Errorf("below = %d", below)
	}
	var texts []string
	for _, m := range kept {
		texts = append(texts, m.Text)
	}
	// "B" is a case-insensitive duplicate of "b"; the 4000-char memory does not
	// fit the budget but must not block the smaller ones behind it.
	if len(texts) != 2 || texts[0] != "a" || texts[1] != "b" {
		t.Errorf("kept = %v", texts)
	}
	// Budget never yields nothing when there is a candidate.
	kept, _ = Filter([]hindsight.Memory{mem(strings.Repeat("y", 4000), 0.9)}, 0.3, 100)
	if len(kept) != 1 {
		t.Error("budget starved the only result")
	}
}

func TestBootstrap(t *testing.T) {
	out := Bootstrap("bender", []Page{{"A", "No content yet."}, {"B", "real text"}, {"C", strings.Repeat("z", 20000)}}, 500)
	if strings.Contains(out, "## A") || !strings.Contains(out, "## B") {
		t.Errorf("bootstrap: %s", out)
	}
	if Tokens(out) > 700 {
		t.Errorf("bootstrap over budget: %d tokens", Tokens(out))
	}
}

func TestSessions(t *testing.T) {
	s := NewSessions(2, time.Hour)
	s.Put("s1", Key(0, "hi"), "block1")
	if b, ok := s.Get("s1", Key(0, "hi")); !ok || b != "block1" {
		t.Error("get after put")
	}
	if _, ok := s.Get("s1", Key(1, "hi")); ok {
		t.Error("index not part of key")
	}
	s.Put("s2", "k", "")
	if !s.Known("s2") {
		t.Error("empty block should still mark the session known")
	}
	s.Put("s3", "k", "b")
	if s.Known("s1") && s.Known("s2") && s.Known("s3") {
		t.Error("max sessions not enforced")
	}
}
