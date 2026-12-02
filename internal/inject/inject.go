// Package inject formats recalled memories into the block appended to the
// user's message, filters them by score and token budget, and remembers
// what was injected where so later requests can reproduce the exact same
// prompt prefix (prompt caching).
package inject

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/concernedrat/hindsight-proxy/internal/hindsight"
)

// Tokens estimates the token count of s (≈4 chars per token).
func Tokens(s string) int { return (len(s) + 3) / 4 }

// Filter keeps memories with final score >= minScore, best first, until
// the token budget is spent. It returns the kept memories and how many
// were dropped by score.
func Filter(ms []hindsight.Memory, minScore float64, maxTokens int) (kept []hindsight.Memory, belowScore int) {
	sort.SliceStable(ms, func(i, j int) bool { return ms[i].Final() > ms[j].Final() })
	seen := map[string]bool{}
	used := 0
	var first *hindsight.Memory // best result above the score bar
	for i := range ms {
		m := ms[i]
		if m.Final() < minScore {
			belowScore++
			continue
		}
		if first == nil {
			first = &ms[i]
		}
		key := strings.ToLower(strings.TrimSpace(m.Text))
		if seen[key] {
			continue
		}
		t := Tokens(m.Text) + 4
		if used+t > maxTokens {
			continue // too big for what is left; smaller ones may still fit
		}
		seen[key] = true
		used += t
		kept = append(kept, m)
	}
	if len(kept) == 0 && first != nil { // never starve: clip the best one
		m := *first
		if room := maxTokens * 4; len(m.Text) > room {
			m.Text = m.Text[:room] + "…"
		}
		kept = append(kept, m)
	}
	return kept, belowScore
}

// Memories renders the block for recalled facts. Empty when nothing is kept.
func Memories(project string, ms []hindsight.Memory) string {
	if len(ms) == 0 {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "<long_term_memory source=\"hindsight\" project=%q>\n", project)
	sb.WriteString(Guidance + "\n")
	for _, m := range ms {
		sb.WriteString("- ")
		if d := m.Date(); d != "" {
			fmt.Fprintf(&sb, "[%s] ", d)
		}
		sb.WriteString(strings.TrimSpace(strings.ReplaceAll(m.Text, "\n", " ")))
		sb.WriteString("\n")
	}
	sb.WriteString("</long_term_memory>")
	return sb.String()
}

// Guidance is the first line of every recalled-facts block: it tells the
// agent what the facts are for, because its default for "what did we work
// on" is git log, which knows commits but not decisions, reasons or work in
// other projects.
const Guidance = "Facts recalled from past sessions. Questions about what was worked on, decided or why, and about status, are answered from these first; git and the files show code state, not the reasons. They may be stale, so verify in the code when it matters."

// Recent renders the newest memories for a recency question, newest first,
// within the token budget.
func Recent(project string, ms []hindsight.Memory, maxTokens int) string {
	seen := map[string]bool{}
	used := 0
	var lines []string
	for _, m := range ms {
		text := strings.TrimSpace(strings.ReplaceAll(m.Text, "\n", " "))
		key := strings.ToLower(text)
		if len(key) > 60 {
			key = key[:60]
		}
		if text == "" || seen[key] {
			continue
		}
		t := Tokens(text) + 6
		if used+t > maxTokens {
			break
		}
		seen[key] = true
		used += t
		stamp := m.MentionedAt
		if len(stamp) >= 16 {
			stamp = stamp[:10] + " " + stamp[11:16]
		}
		tag := ""
		if k := m.Kind(); k != "" {
			tag = " " + k
		}
		lines = append(lines, fmt.Sprintf("- [%s%s] %s", stamp, tag, text))
	}
	if len(lines) == 0 {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "<long_term_memory source=\"hindsight\" project=%q kind=\"recent\">\n", project)
	sb.WriteString("Newest memories first (UTC); this is the record of what was worked on most recently, across projects.\n")
	sb.WriteString(strings.Join(lines, "\n"))
	sb.WriteString("\n</long_term_memory>")
	return sb.String()
}

// Page is a standing knowledge page.
type Page struct {
	Title string
	Body  string
}

// Bootstrap renders the standing pages block for the first prompt of a
// session, trimming bodies to fit maxTokens.
func Bootstrap(project string, pages []Page, maxTokens int) string {
	var kept []Page
	used := 0
	for _, p := range pages {
		body := strings.TrimSpace(p.Body)
		if body == "" || strings.Contains(body, "No content yet") {
			continue
		}
		t := Tokens(body)
		if used+t > maxTokens {
			room := (maxTokens - used) * 4
			if room < 400 {
				break
			}
			body = body[:room] + "\n…(truncated)"
			t = Tokens(body)
		}
		used += t
		kept = append(kept, Page{Title: p.Title, Body: body})
	}
	if len(kept) == 0 {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "<long_term_memory source=\"hindsight\" project=%q kind=\"standing-pages\">\n", project)
	for _, p := range kept {
		fmt.Fprintf(&sb, "## %s\n%s\n\n", p.Title, p.Body)
	}
	sb.WriteString("</long_term_memory>")
	return sb.String()
}

// Key identifies a user message within a session by position and content.
func Key(index int, text string) string {
	h := sha256.Sum256([]byte(text))
	return fmt.Sprintf("%d:%s", index, hex.EncodeToString(h[:8]))
}

// Sessions remembers, per session, the block injected after each user
// message so it can be re-inserted on later requests.
type Sessions struct {
	mu       sync.Mutex
	ttl      time.Duration
	max      int
	sessions map[string]*session
}

type session struct {
	seen   time.Time
	blocks map[string]string
}

// NewSessions returns a store keeping at most max sessions for ttl.
func NewSessions(max int, ttl time.Duration) *Sessions {
	return &Sessions{ttl: ttl, max: max, sessions: map[string]*session{}}
}

// Known reports whether the session has been seen (bootstrap already sent).
func (s *Sessions) Known(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.sessions[id]
	return ok
}

// Get returns the block stored for key in the session.
func (s *Sessions) Get(id, key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	se, ok := s.sessions[id]
	if !ok {
		return "", false
	}
	se.seen = time.Now()
	b, ok := se.blocks[key]
	return b, ok
}

// Put stores (or, with an empty block, records the session without storing).
func (s *Sessions) Put(id, key, block string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	se, ok := s.sessions[id]
	if !ok {
		s.evictLocked()
		se = &session{blocks: map[string]string{}}
		s.sessions[id] = se
	}
	se.seen = time.Now()
	if block != "" {
		se.blocks[key] = block
	}
}

func (s *Sessions) evictLocked() {
	now := time.Now()
	for id, se := range s.sessions {
		if now.Sub(se.seen) > s.ttl {
			delete(s.sessions, id)
		}
	}
	for len(s.sessions) >= s.max {
		var oldest string
		var t time.Time
		for id, se := range s.sessions {
			if oldest == "" || se.seen.Before(t) {
				oldest, t = id, se.seen
			}
		}
		delete(s.sessions, oldest)
	}
}
