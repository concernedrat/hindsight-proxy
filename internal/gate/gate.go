// Package gate decides, per human prompt, whether memory should be read or
// written, and rewrites the prompt into an entity-rich search query. A regex
// pre-gate handles trivial prompts; everything else goes to a small Claude
// model with thinking off.
package gate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
)

// Intent is what the gate decided.
type Intent string

const (
	Recall    Intent = "recall"
	Retain    Intent = "retain"
	Both      Intent = "both"
	Transient Intent = "transient"
)

// Decision is the gate output.
type Decision struct {
	Intent   Intent `json:"intent"`
	Query    string `json:"query"`
	Remember string `json:"remember"`
	Kind     string `json:"kind"`
	Recent   bool   `json:"recent"` // asks about the latest work, status or what happened
	Source   string `json:"-"`      // "regex", "llm", or "fallback"
}

// WantsRecall reports whether memory should be read.
func (d Decision) WantsRecall() bool { return d.Intent == Recall || d.Intent == Both }

// WantsRetain reports whether the prompt states something to store now.
func (d Decision) WantsRetain() bool {
	return (d.Intent == Retain || d.Intent == Both) && strings.TrimSpace(d.Remember) != ""
}

// Turn is one prior exchange, used to resolve pronouns in the query.
type Turn struct {
	Role string // user or assistant
	Text string
}

// Input is everything the gate sees.
type Input struct {
	Project string
	Recent  []Turn
	Prompt  string
}

// Gate classifies prompts.
type Gate struct {
	client  *anthropic.Client
	model   string
	timeout time.Duration
	log     *slog.Logger
}

// New returns a gate. With an empty key the LLM step is skipped and every
// non-trivial prompt is treated as recall with the raw prompt as query.
func New(key, model, upstream string, timeout time.Duration, log *slog.Logger) *Gate {
	g := &Gate{model: model, timeout: timeout, log: log}
	if key != "" {
		c := anthropic.NewClient(option.WithAPIKey(key), option.WithBaseURL(upstream), option.WithMaxRetries(1))
		g.client = &c
	}
	return g
}

// Enabled reports whether the LLM step runs.
func (g *Gate) Enabled() bool { return g.client != nil }

// Warm makes one small call so the first real prompt does not pay for the
// TLS handshake and connection setup (seen as ~8 s cold vs ~1 s warm).
func (g *Gate) Warm(ctx context.Context) {
	if g.client == nil {
		return
	}
	started := time.Now()
	_, err := g.ask(ctx, Input{Project: "warmup", Prompt: "What did we decide about the database driver?"})
	g.log.Info("gate warmed", "ms", time.Since(started).Milliseconds(), "err", err)
}

var rememberRe = regexp.MustCompile(`(?is)^\s*remember(?: this)?\s*[:\-]\s*(.+)$`)

var recentRe = regexp.MustCompile(`(?i)\b(last|latest|recent(ly)?|yesterday|today|this (morning|week)|where (did|were) we|what (did|have|were) we (do|work|doing)|what('s| is| was) (the )?(status|state|progress)|pick(ing)? up|left off|continue where|catch me up|what happened)\b`)

var ackRe = regexp.MustCompile(`^(ok(ay)?|y(es|ep|eah)?|no?|nope|k|sure|continue|go( ahead)?|next|proceed|do it|done|thanks|thank you|ty|lgtm|good|great|nice|fine|yes please|please|carry on|keep going)[.!\s]*$`)

// Classify runs the pre-gate and, when needed, the model. It never returns
// an error for model failures: those fall back to a heuristic decision.
func (g *Gate) Classify(ctx context.Context, in Input) Decision {
	p := strings.ToLower(strings.TrimSpace(in.Prompt))
	if p == "" || ackRe.MatchString(p) || (len(p) < 12 && !strings.Contains(p, "?")) {
		return Decision{Intent: Transient, Source: "regex"}
	}
	if strings.HasPrefix(p, "/") && !strings.Contains(p, " ") { // slash command alone
		return Decision{Intent: Transient, Source: "regex"}
	}
	// An explicit "remember: ..." must never depend on the model being up.
	explicit := ""
	if m := rememberRe.FindStringSubmatch(in.Prompt); m != nil {
		explicit = strings.TrimSpace(m[1])
		if i := strings.Index(strings.ToLower(explicit), ". then "); i > 0 { // "remember: X. Then do Y"
			explicit = strings.TrimSpace(explicit[:i+1])
		}
	}
	recent := recentRe.MatchString(in.Prompt)
	fallback := Decision{Intent: Recall, Query: clip(in.Prompt, 400), Recent: recent, Source: "fallback"}
	if explicit != "" {
		fallback = Decision{Intent: Both, Query: clip(explicit, 400), Remember: explicit, Kind: "note", Source: "regex"}
	}
	if g.client == nil {
		return fallback
	}
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	d, err := g.ask(ctx, in)
	if err != nil {
		g.log.Warn("gate: model failed, falling back", "err", err)
		return fallback
	}
	d.Source = "llm"
	d.Recent = d.Recent || recent
	if explicit != "" && strings.TrimSpace(d.Remember) == "" { // the model missed an explicit remember
		d.Remember = explicit
		if d.Intent == Recall {
			d.Intent = Both
		} else if d.Intent == Transient {
			d.Intent = Retain
		}
	}
	return d
}

const system = `You are a routing layer in front of a coding agent (Claude Code) that has a long-term memory bank of project facts: decisions and their reasons, root causes, gotchas about the environment, conventions, ticket status, user preferences.

Given the project, the recent turns and the newest user prompt, answer with one JSON object and nothing else:
{"intent":"recall"|"retain"|"both"|"transient","query":"...","remember":"...","kind":"decision"|"gotcha"|"note"|"todo"|"","recent":true|false}

- recall: the agent would do better knowing past decisions, gotchas, root causes, conventions, status or preferences relevant to this prompt. Set "query" to a self-contained search query of 10-30 words naming the concrete entities: files, symbols, services, error text, ticket refs (owner/repo#N), people. Resolve "it", "that", "the driver" etc. using the recent turns. Prefer domain nouns over question words.
- retain: the user states a fact, preference, decision or rule to keep ("remember ...", "always ...", "never ...", "we decided ...", "from now on ..."). Set "remember" to that fact as one self-contained sentence that names its subject and says that the user decided it. Set "kind".
- both: the prompt does both.
- recent: true when the prompt asks about the latest work, what was done last or recently, current status, where things were left, or what happened; the newest memories are then shown in time order. Otherwise false.
- transient: short acknowledgements, mechanical edits whose context is fully in the conversation ("fix the typo on line 42"), questions the code alone answers, or chatter.

The first prompt of a session usually deserves recall. When unsure between recall and transient, choose recall.`

func (g *Gate) ask(ctx context.Context, in Input) (Decision, error) {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Project: %s\n\n", in.Project)
	if len(in.Recent) > 0 {
		sb.WriteString("Recent turns (oldest first):\n")
		for _, t := range in.Recent {
			fmt.Fprintf(&sb, "[%s] %s\n", t.Role, clip(t.Text, 600))
		}
		sb.WriteString("\n")
	}
	fmt.Fprintf(&sb, "Newest user prompt:\n%s", clip(in.Prompt, 3000))

	disabled := anthropic.ThinkingConfigDisabledParam{}
	msg, err := g.client.Messages.New(ctx, anthropic.MessageNewParams{
		Model:        anthropic.Model(g.model),
		MaxTokens:    400,
		System:       []anthropic.TextBlockParam{{Text: system, CacheControl: anthropic.NewCacheControlEphemeralParam()}},
		Messages:     []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(sb.String()))},
		Thinking:     anthropic.ThinkingConfigParamUnion{OfDisabled: &disabled},
		OutputConfig: anthropic.OutputConfigParam{Effort: anthropic.OutputConfigEffortLow},
	})
	if err != nil {
		return Decision{}, err
	}
	var text strings.Builder
	for _, b := range msg.Content {
		if tb, ok := b.AsAny().(anthropic.TextBlock); ok {
			text.WriteString(tb.Text)
		}
	}
	return Parse(text.String())
}

// Parse extracts the decision from model output, tolerating prose and code
// fences around the JSON object.
func Parse(s string) (Decision, error) {
	i := strings.Index(s, "{")
	j := strings.LastIndex(s, "}")
	if i < 0 || j <= i {
		return Decision{}, errors.New("no JSON object in gate output")
	}
	var d Decision
	if err := json.Unmarshal([]byte(s[i:j+1]), &d); err != nil {
		return Decision{}, fmt.Errorf("gate output: %w", err)
	}
	switch d.Intent {
	case Recall, Retain, Both, Transient:
	default:
		return Decision{}, fmt.Errorf("gate output: unknown intent %q", d.Intent)
	}
	if d.WantsRecall() && strings.TrimSpace(d.Query) == "" {
		return Decision{}, errors.New("gate output: recall without query")
	}
	return d, nil
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
