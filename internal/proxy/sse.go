package proxy

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
)

// result is what a tee collected from a response.
type result struct {
	Text       string
	StopReason string
}

// tee wraps a response body, passing bytes through untouched while
// collecting the assistant text and stop reason. done is called once, when
// the upstream body is exhausted or closed.
type tee struct {
	rc        io.ReadCloser
	streaming bool
	buf       bytes.Buffer // pending partial line (SSE) or whole body (JSON)
	text      strings.Builder
	stop      string
	done      func(result)
	finished  bool
}

func newTee(rc io.ReadCloser, streaming bool, done func(result)) *tee {
	return &tee{rc: rc, streaming: streaming, done: done}
}

func (t *tee) Read(p []byte) (int, error) {
	n, err := t.rc.Read(p)
	if n > 0 {
		if t.streaming {
			t.feed(p[:n])
		} else {
			t.buf.Write(p[:n])
		}
	}
	if err != nil {
		t.finish()
	}
	return n, err
}

func (t *tee) Close() error {
	t.finish()
	return t.rc.Close()
}

func (t *tee) finish() {
	if t.finished {
		return
	}
	t.finished = true
	if t.streaming {
		if t.buf.Len() > 0 {
			t.handleLine(t.buf.Bytes())
		}
	} else {
		t.parseJSON(t.buf.Bytes())
	}
	t.done(result{Text: t.text.String(), StopReason: t.stop})
}

// feed splits the chunk into lines, keeping a partial last line.
func (t *tee) feed(chunk []byte) {
	t.buf.Write(chunk)
	for {
		b := t.buf.Bytes()
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			return
		}
		line := make([]byte, i)
		copy(line, b[:i])
		t.buf.Next(i + 1)
		t.handleLine(line)
	}
}

func (t *tee) handleLine(line []byte) {
	line = bytes.TrimRight(line, "\r")
	if !bytes.HasPrefix(line, []byte("data:")) {
		return
	}
	data := bytes.TrimSpace(line[len("data:"):])
	var ev struct {
		Type  string `json:"type"`
		Delta struct {
			Type       string `json:"type"`
			Text       string `json:"text"`
			StopReason string `json:"stop_reason"`
		} `json:"delta"`
	}
	if json.Unmarshal(data, &ev) != nil {
		return
	}
	switch ev.Type {
	case "content_block_delta":
		if ev.Delta.Type == "text_delta" {
			t.text.WriteString(ev.Delta.Text)
		}
	case "content_block_stop":
		t.text.WriteString("\n")
	case "message_delta":
		if ev.Delta.StopReason != "" {
			t.stop = ev.Delta.StopReason
		}
	}
}

func (t *tee) parseJSON(body []byte) {
	var msg struct {
		StopReason string  `json:"stop_reason"`
		Content    []block `json:"content"`
	}
	if json.Unmarshal(body, &msg) != nil {
		return
	}
	t.stop = msg.StopReason
	for _, b := range msg.Content {
		if b.Type == "text" {
			t.text.WriteString(b.Text)
			t.text.WriteString("\n")
		}
	}
}
