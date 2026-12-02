# hindsight-proxy

A reverse proxy between Claude Code and the Anthropic API that gives the agent
long-term memory from [Hindsight](https://github.com/vectorize-io/hindsight)
without any MCP tools or prompt discipline:

```
Claude Code ──► hindsight-proxy :8787 ──► api.anthropic.com
                 │  before:  gate + query rewrite (Haiku) → Hindsight recall → inject
                 │  during:  the response streams through untouched
                 └─ after:   background retain of the finished turn
```

- **Recall.** On each human prompt of the agent's main loop, a small model
  classifies the prompt (recall / retain / both / transient) and rewrites it
  into an entity-rich query. Results above `min_score` are appended to the
  user message inside a `<long_term_memory>` block, capped at `max_tokens`.
  The first prompt of a session also gets the standing knowledge pages
  (`global / Hard rules for every agent`, `<project> / Overview`, …).
- **Prompt cache.** Every injected block is remembered per session and
  re-inserted at the same position on later requests, so the cached prefix
  Claude Code resends stays byte-identical.
- **Retain.** When a turn ends (`stop_reason: end_turn`), the prompt and the
  assistant's final prose (code fences stripped) are queued and sent to
  Hindsight asynchronously; its own extraction and consolidation pick the
  facts. A turn that uses tools ends on a later request than the one that
  carried the prompt, so the turn's state stays open, keyed by session plus
  prompt, until an `end_turn` arrives on a tool-loop continuation of that
  prompt. The key is per prompt and not per session because subagents and
  the status-line side call share the parent's session id and run in the
  middle of its turn. An open turn that never ends (interrupted) is evicted
  by a cap, oldest first. A restart loses the open turns, but not their
  retain: a continuation carries the whole conversation, so a turn the
  proxy does not know is rebuilt from it (the Turns page shows it as
  `rebuilt`) and still retained when it ends. A turn is only rebuilt when
  every assistant message since its prompt called a tool, so a later turn
  whose prompt has no text (an image) is never attached to an earlier
  prompt. A resend of a turn that already ended is not rebuilt while its
  key is remembered (the last 200 ended turns); past that, Hindsight's
  document id makes the repeat an idempotent write. A prompt that states a rule ("remember: …",
  "always …") is stored right away.
- **Fail-open.** If Hindsight or the gate model is down, requests pass
  through unchanged. Tool-loop continuations are only tapped on the way
  back, never rewritten beyond the cache re-insertion, and side calls
  (title generation, no `tools`) are never touched. The user's credentials
  are forwarded as-is; the gate uses its own key.

## Install

```sh
make install                      # → ~/go/bin/hindsight-proxy
cp config.example.toml ~/.config/hindsight-proxy/config.toml   # optional
make service                      # systemd --user unit, enabled + started
```

Then point Claude Code at it in `~/.claude/settings.json`:

```json
{ "env": { "ANTHROPIC_BASE_URL": "http://127.0.0.1:8787" } }
```

Rollback is removing that line. The proxy's own gate calls never go through
`ANTHROPIC_BASE_URL`; they use `upstream` from the config.

## Web UI

`http://127.0.0.1:8787/_/` (the root redirects there). A React + Fluent UI
app embedded in the binary:

- **Dashboard**: health of Hindsight and the gate, all-time counters,
  recent turns.
- **Turns**: every human turn with intent, rewritten query, recall counts,
  gate latency, stop reason; click a row to see the prompt and the exact
  `<long_term_memory>` block the model received. This is where `min_score`
  gets tuned.
- **Retain log**: what was sent to Hindsight and whether it was accepted.
- **Sessions**: per-session totals.
- **Settings**: recall/retain/bootstrap switches, score threshold and token
  caps, live. Edits are saved in the database and win over `config.toml`
  on later starts.

Turns, the retain log, counters and settings edits persist in SQLite at
`~/.local/share/hindsight-proxy/proxy.db` (`[store] path`; the last
`keep` = 20000 turns and retains are kept). `make web` rebuilds the UI into
`internal/web/dist`, which is committed so `go install` ships it.

## Config

See `config.example.toml`. The project tag (`project:<slug>`) is the last
element of the working directory Claude Code reports, lowercased; everything
is also searched under `project:global`.

## Tuning

Every human turn logs one line:

```
msg=turn project=bender session=dd0c0ca8 msg=0 intent=recall via=llm query="..." recalled=140 kept=2 below_score=138 injected_tokens=1939 bootstrap=true gate_ms=1017 total_ms=2707
```

`kept` vs `below_score` says whether `recall.min_score` is right; Hindsight's
final scores have a sharp cliff (relevant ≳0.7, rest ≲0.2), so 0.3 is a safe
start. `injected_tokens` is the context cost per prompt.

## Development

```sh
make test     # unit + httptest integration (fake upstream, fake Hindsight)
make vet
```
