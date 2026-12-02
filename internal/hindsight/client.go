// Package hindsight is a minimal REST client for the Hindsight memory server.
package hindsight

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client talks to one bank.
type Client struct {
	base string
	bank string
	http *http.Client
}

// New returns a client for bank at base (e.g. http://localhost:8888).
func New(base, bank string) *Client {
	return &Client{
		base: strings.TrimRight(base, "/"),
		bank: bank,
		http: &http.Client{Timeout: 60 * time.Second},
	}
}

func (c *Client) url(suffix string) string {
	return c.base + "/v1/default/banks/" + url.PathEscape(c.bank) + suffix
}

// Memory is one recall result.
type Memory struct {
	ID            string             `json:"id"`
	Text          string             `json:"text"`
	Type          string             `json:"type"`
	OccurredStart string             `json:"occurred_start"`
	MentionedAt   string             `json:"mentioned_at"`
	Tags          []string           `json:"tags"`
	Scores        map[string]float64 `json:"scores"`
}

// Final returns the final ranking score.
func (m Memory) Final() float64 { return m.Scores["final"] }

// Date returns the best available date, YYYY-MM-DD, or "".
func (m Memory) Date() string {
	for _, s := range []string{m.OccurredStart, m.MentionedAt} {
		if len(s) >= 10 {
			return s[:10]
		}
	}
	return ""
}

// Kind returns the kind:<x> tag, or "".
func (m Memory) Kind() string {
	for _, t := range m.Tags {
		if strings.HasPrefix(t, "kind:") {
			return t[5:]
		}
	}
	return ""
}

// RecallRequest mirrors the server's recall body.
type RecallRequest struct {
	Query              string   `json:"query"`
	Tags               []string `json:"tags,omitempty"`
	TagsMatch          string   `json:"tags_match,omitempty"`
	Budget             string   `json:"budget,omitempty"`
	MaxTokens          int      `json:"max_tokens,omitempty"`
	PreferObservations bool     `json:"prefer_observations"`
	QueryTimestamp     string   `json:"query_timestamp,omitempty"`
}

// Recent lists the newest raw memories carrying any of the tags, newest
// first, for "what did we do last" questions that semantic recall answers
// poorly.
func (c *Client) Recent(ctx context.Context, tags []string, since time.Time, limit int) ([]Memory, error) {
	q := url.Values{}
	for _, t := range tags {
		q.Add("tags", t)
	}
	q.Set("tags_match", "any")
	q.Set("type", "world")
	q.Set("time_field", "mentioned_at")
	q.Set("limit", fmt.Sprint(limit))
	if !since.IsZero() {
		q.Set("start_date", since.UTC().Format(time.RFC3339))
	}
	var out struct {
		Items []Memory `json:"items"`
	}
	if err := c.get(ctx, c.url("/memories/list")+"?"+q.Encode(), &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// Recall runs a search.
func (c *Client) Recall(ctx context.Context, req RecallRequest) ([]Memory, error) {
	var out struct {
		Results []Memory `json:"results"`
	}
	if err := c.post(ctx, c.url("/memories/recall"), req, &out); err != nil {
		return nil, err
	}
	return out.Results, nil
}

// Item is one memory to retain.
type Item struct {
	Content    string            `json:"content"`
	Timestamp  string            `json:"timestamp,omitempty"`
	Context    string            `json:"context,omitempty"`
	Tags       []string          `json:"tags,omitempty"`
	DocumentID string            `json:"document_id,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
}

// Retain stores items. With async the server queues the extraction and
// returns at once; operationID (a UUID) makes retries idempotent.
func (c *Client) Retain(ctx context.Context, items []Item, async bool, operationID string) error {
	body := map[string]any{"items": items, "async": async}
	if operationID != "" && async {
		body["operation_id"] = operationID
	}
	return c.post(ctx, c.url("/memories"), body, nil)
}

// Node is a knowledge-base tree entry.
type Node struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"` // folder or page
	Name     string `json:"name"`
	Children []Node `json:"children"`
}

// Tree returns the knowledge-base tree.
func (c *Client) Tree(ctx context.Context) ([]Node, error) {
	var out struct {
		Roots []Node `json:"roots"`
	}
	if err := c.get(ctx, c.url("/knowledge-base/tree"), &out); err != nil {
		return nil, err
	}
	return out.Roots, nil
}

// Page returns a knowledge page's markdown body.
func (c *Client) Page(ctx context.Context, id string) (string, error) {
	raw, err := c.getRaw(ctx, c.url("/knowledge-base/pages/"+url.PathEscape(id)))
	if err != nil {
		return "", err
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		for _, k := range []string{"body", "content", "text", "markdown"} {
			if s, ok := m[k].(string); ok && s != "" {
				return s, nil
			}
		}
		return "", nil
	}
	return string(raw), nil
}

// Ping checks the server is reachable.
func (c *Client) Ping(ctx context.Context) error {
	_, err := c.Stats(ctx)
	return err
}

// Stats returns the bank's stats document as the server sends it.
func (c *Client) Stats(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	if err := c.get(ctx, c.url("/stats"), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) post(ctx context.Context, u string, body any, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(req, out)
}

func (c *Client) get(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	return c.do(req, out)
}

func (c *Client) getRaw(ctx context.Context, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("hindsight %s: status %d: %s", req.URL.Path, resp.StatusCode, truncate(raw, 200))
	}
	return raw, nil
}

func (c *Client) do(req *http.Request, out any) error {
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("hindsight %s: status %d: %s", req.URL.Path, resp.StatusCode, truncate(raw, 200))
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func truncate(b []byte, n int) string {
	if len(b) > n {
		return string(b[:n]) + "…"
	}
	return string(b)
}
