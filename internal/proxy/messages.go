package proxy

import (
	"encoding/json"
	"regexp"
	"strings"
)

// request is a parsed /v1/messages body. Only the pieces the proxy touches
// are decoded; everything else stays as raw JSON and is forwarded verbatim.
type request struct {
	top      map[string]json.RawMessage
	messages []message
}

type message struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
	raw     json.RawMessage
}

type block struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func parseRequest(body []byte) (*request, error) {
	r := &request{}
	if err := json.Unmarshal(body, &r.top); err != nil {
		return nil, err
	}
	var raws []json.RawMessage
	if err := json.Unmarshal(r.top["messages"], &raws); err != nil {
		return nil, err
	}
	for _, raw := range raws {
		var m message
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		m.raw = raw
		r.messages = append(r.messages, m)
	}
	return r, nil
}

// encode re-serialises the request. Messages that were not modified are
// emitted byte-for-byte as received.
func (r *request) encode() ([]byte, error) {
	msgs := make([]json.RawMessage, len(r.messages))
	for i, m := range r.messages {
		msgs[i] = m.raw
	}
	b, err := json.Marshal(msgs)
	if err != nil {
		return nil, err
	}
	r.top["messages"] = b
	return json.Marshal(r.top)
}

// hasTools reports whether the request carries a tool list (the agent's
// main loop always does; title generation and other helpers do not).
func (r *request) hasTools() bool {
	t, ok := r.top["tools"]
	if !ok {
		return false
	}
	var arr []json.RawMessage
	return json.Unmarshal(t, &arr) == nil && len(arr) > 0
}

// systemText returns the system prompt as text.
func (r *request) systemText() string {
	s, ok := r.top["system"]
	if !ok {
		return ""
	}
	var str string
	if json.Unmarshal(s, &str) == nil {
		return str
	}
	var blocks []block
	if json.Unmarshal(s, &blocks) == nil {
		var sb strings.Builder
		for _, b := range blocks {
			sb.WriteString(b.Text)
			sb.WriteString("\n")
		}
		return sb.String()
	}
	return ""
}

// sessionID extracts the session from metadata.user_id
// ("user_<hash>_account_<uuid>_session_<uuid>").
func (r *request) sessionID() string {
	md, ok := r.top["metadata"]
	if !ok {
		return ""
	}
	var m struct {
		UserID string `json:"user_id"`
	}
	if json.Unmarshal(md, &m) != nil {
		return ""
	}
	// Claude Code ≥ 2.1.300 sends a JSON object; older builds a
	// "user_<hash>_account_<uuid>_session_<uuid>" string.
	if strings.HasPrefix(m.UserID, "{") {
		var obj struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal([]byte(m.UserID), &obj) == nil && obj.SessionID != "" {
			return obj.SessionID
		}
	}
	if i := strings.LastIndex(m.UserID, "_session_"); i >= 0 {
		return m.UserID[i+len("_session_"):]
	}
	return m.UserID
}

// contextText returns the system prompt followed by the text of every
// message, for locating environment facts wherever Claude Code puts them.
func (r *request) contextText() string {
	var sb strings.Builder
	sb.WriteString(r.systemText())
	for _, m := range r.messages {
		for _, raw := range m.blocks() {
			var b block
			if json.Unmarshal(raw, &b) == nil && b.Type == "text" {
				sb.WriteString("\n")
				sb.WriteString(b.Text)
			}
		}
	}
	return sb.String()
}

// blocks returns the content as a block list; a string becomes one text block.
func (m message) blocks() []json.RawMessage {
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		b, _ := json.Marshal(block{Type: "text", Text: s})
		return []json.RawMessage{b}
	}
	var arr []json.RawMessage
	_ = json.Unmarshal(m.Content, &arr)
	return arr
}

var reminderRe = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)

// humanText returns what the person typed: the text blocks of a user
// message with system reminders removed. Empty for tool-result-only
// messages and for injected memory blocks.
func (m message) humanText() string {
	if m.Role != "user" {
		return ""
	}
	var parts []string
	for _, raw := range m.blocks() {
		var b block
		if json.Unmarshal(raw, &b) != nil || b.Type != "text" {
			continue
		}
		t := strings.TrimSpace(reminderRe.ReplaceAllString(b.Text, ""))
		if t == "" || strings.HasPrefix(t, "<long_term_memory") {
			continue
		}
		parts = append(parts, t)
	}
	return strings.Join(parts, "\n")
}

// assistantText returns the text blocks of an assistant message.
func (m message) assistantText() string {
	if m.Role != "assistant" {
		return ""
	}
	var parts []string
	for _, raw := range m.blocks() {
		var b block
		if json.Unmarshal(raw, &b) == nil && b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			parts = append(parts, strings.TrimSpace(b.Text))
		}
	}
	return strings.Join(parts, "\n")
}

// callsTool reports whether an assistant message carries a tool_use block,
// which means the model's turn went on past it. An assistant message with
// no tool_use ended its turn (end_turn, max_tokens).
func (m message) callsTool() bool {
	if m.Role != "assistant" {
		return false
	}
	for _, raw := range m.blocks() {
		var b block
		if json.Unmarshal(raw, &b) == nil && b.Type == "tool_use" {
			return true
		}
	}
	return false
}

// withAppendedText returns a copy of the message with a text block added
// at the end of its content.
func (m message) withAppendedText(text string) (message, error) {
	blocks := m.blocks()
	nb, err := json.Marshal(block{Type: "text", Text: text})
	if err != nil {
		return m, err
	}
	blocks = append(blocks, nb)
	content, err := json.Marshal(blocks)
	if err != nil {
		return m, err
	}
	out := message{Role: m.Role, Content: content}
	raw, err := json.Marshal(struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}{m.Role, content})
	if err != nil {
		return m, err
	}
	out.raw = raw
	return out, nil
}

var cwdRe = regexp.MustCompile(`(?m)Primary working directory:\s*(\S+)`)

// projectSlug derives project:<slug> from the working directory named in
// the system prompt: the last path element, lowercased.
func projectSlug(system string) string {
	m := cwdRe.FindStringSubmatch(system)
	if m == nil {
		return ""
	}
	p := strings.TrimRight(m[1], "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		p = p[i+1:]
	}
	p = strings.ToLower(strings.TrimSpace(p))
	if p == "" || p == "~" {
		return ""
	}
	return p
}
