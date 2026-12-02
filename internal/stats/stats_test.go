package stats

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"
)

func TestPersistsAcrossReopen(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	path := filepath.Join(t.TempDir(), "proxy.db")
	s, err := Open(path, 100, log)
	if err != nil {
		t.Fatal(err)
	}
	id := s.AddTurn(Turn{Project: "p", Session: "s1", Prompt: "hello", Block: "<mem/>", Kept: 2, InjectedTokens: 40, Recent: true})
	s.UpdateTurn(id, func(t *Turn) { t.StopReason = "end_turn"; t.Retained = "queued" })
	s.AddTurn(Turn{Project: "q", Session: "s2", Prompt: "second"})
	s.AddRetain(Retain{Kind: "turn", Project: "p", Session: "s1", OK: true, Text: "User: hello"})
	s.Count(func(c *Counters) { c.Requests += 3 })
	if err := s.SaveJSON("settings", map[string]int{"maxTokens": 900}); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = Open(path, 100, log)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, ok := s.Turn(id)
	if !ok || got.Block != "<mem/>" || !got.Recent || got.StopReason != "end_turn" || got.Retained != "queued" {
		t.Errorf("turn not persisted: %+v", got)
	}
	if ts := s.Turns(10, "p", false); len(ts) != 1 || ts[0].Block != "" {
		t.Errorf("project filter or summary wrong: %+v", ts)
	}
	if ts := s.Turns(10, "", false); len(ts) != 2 || ts[0].Prompt != "second" {
		t.Errorf("turns not newest first: %+v", ts)
	}
	if rs := s.Retains(10); len(rs) != 1 || !rs[0].OK || rs[0].Text != "User: hello" {
		t.Errorf("retain not persisted: %+v", rs)
	}
	if c := s.Counters(); c.Requests != 3 {
		t.Errorf("counters not persisted: %+v", c)
	}
	se := s.Sessions()
	if len(se) != 2 || se[0].ID != "s2" || se[1].Project != "p" || se[1].Recalls != 1 || se[1].InjectedTokens != 40 || se[1].Retained != 1 {
		t.Errorf("sessions wrong: %+v", se)
	}
	var settings map[string]int
	if ok, err := s.LoadJSON("settings", &settings); !ok || err != nil || settings["maxTokens"] != 900 {
		t.Errorf("settings not persisted: %v %v %v", ok, err, settings)
	}
}

func TestPrune(t *testing.T) {
	s, err := Open(":memory:", 50, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for range 200 {
		s.AddTurn(Turn{Session: "s"})
	}
	if n := len(s.Turns(0, "", false)); n != 50 {
		t.Errorf("kept %d turns, want 50", n)
	}
}
