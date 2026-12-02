// Package stats records what the proxy did: turns with what was injected,
// retain outcomes, counters and the runtime settings. The web UI reads it.
// Everything lives in a SQLite file, so the record survives restarts.
package stats

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Turn is one human prompt that went through the main loop.
type Turn struct {
	ID             int64     `json:"id"`
	Time           time.Time `json:"time"`
	Project        string    `json:"project"`
	Session        string    `json:"session"`
	Msg            int       `json:"msg"`
	Intent         string    `json:"intent"`
	Via            string    `json:"via"`
	Query          string    `json:"query"`
	Remember       string    `json:"remember,omitempty"`
	Recent         bool      `json:"recent"`
	Recalled       int       `json:"recalled"`
	Kept           int       `json:"kept"`
	BelowScore     int       `json:"belowScore"`
	InjectedTokens int       `json:"injectedTokens"`
	Reinserted     int       `json:"reinserted"`
	Bootstrap      bool      `json:"bootstrap"`
	GateMS         int64     `json:"gateMs"`
	TotalMS        int64     `json:"totalMs"`
	Prompt         string    `json:"prompt"`
	Block          string    `json:"block"`
	StopReason     string    `json:"stopReason,omitempty"`
	AnswerChars    int       `json:"answerChars"`
	Retained       string    `json:"retained,omitempty"` // "", "queued", "skipped"
}

// Retain is one write to Hindsight.
type Retain struct {
	ID      int64     `json:"id"`
	Time    time.Time `json:"time"`
	Kind    string    `json:"kind"` // turn or fact
	Project string    `json:"project"`
	Session string    `json:"session"`
	Turn    int       `json:"turn"`
	Chars   int       `json:"chars"`
	OK      bool      `json:"ok"`
	Err     string    `json:"err,omitempty"`
	Text    string    `json:"text"`
}

// Counters are totals over the life of the database.
type Counters struct {
	Requests       int64 `json:"requests"`
	MainTurns      int64 `json:"mainTurns"`
	ToolLoop       int64 `json:"toolLoop"`
	Passthrough    int64 `json:"passthrough"`
	GateLLM        int64 `json:"gateLlm"`
	GateRegex      int64 `json:"gateRegex"`
	GateFallback   int64 `json:"gateFallback"`
	Recalls        int64 `json:"recalls"`
	RecallErrors   int64 `json:"recallErrors"`
	InjectedTokens int64 `json:"injectedTokens"`
	RetainQueued   int64 `json:"retainQueued"`
	RetainOK       int64 `json:"retainOk"`
	RetainFailed   int64 `json:"retainFailed"`
	RetainDropped  int64 `json:"retainDropped"`
	RetainSkipped  int64 `json:"retainSkipped"`
}

const schema = `
CREATE TABLE IF NOT EXISTS turns (
	id              INTEGER PRIMARY KEY AUTOINCREMENT,
	time            INTEGER NOT NULL, -- unix ms
	project         TEXT NOT NULL,
	session         TEXT NOT NULL,
	msg             INTEGER NOT NULL,
	intent          TEXT NOT NULL,
	via             TEXT NOT NULL,
	query           TEXT NOT NULL,
	remember        TEXT NOT NULL,
	recent          INTEGER NOT NULL,
	recalled        INTEGER NOT NULL,
	kept            INTEGER NOT NULL,
	below_score     INTEGER NOT NULL,
	injected_tokens INTEGER NOT NULL,
	reinserted      INTEGER NOT NULL,
	bootstrap       INTEGER NOT NULL,
	gate_ms         INTEGER NOT NULL,
	total_ms        INTEGER NOT NULL,
	prompt          TEXT NOT NULL,
	block           TEXT NOT NULL,
	stop_reason     TEXT NOT NULL,
	answer_chars    INTEGER NOT NULL,
	retained        TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS turns_project ON turns(project, id);
CREATE INDEX IF NOT EXISTS turns_session ON turns(session, id);
CREATE TABLE IF NOT EXISTS retains (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	time    INTEGER NOT NULL,
	kind    TEXT NOT NULL,
	project TEXT NOT NULL,
	session TEXT NOT NULL,
	turn    INTEGER NOT NULL,
	chars   INTEGER NOT NULL,
	ok      INTEGER NOT NULL,
	err     TEXT NOT NULL,
	text    TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS kv (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
`

const turnCols = `id, time, project, session, msg, intent, via, query, remember, recent,
	recalled, kept, below_score, injected_tokens, reinserted, bootstrap, gate_ms, total_ms,
	prompt, block, stop_reason, answer_chars, retained`

// Store is the record.
type Store struct {
	db      *sql.DB
	log     *slog.Logger
	started time.Time
	keep    int

	mu       sync.Mutex // guards counters and serializes their writes
	counters Counters
}

// Open opens (creating if needed) the database at path, keeping the last
// keep turns and retains. ":memory:" gives a throwaway store for tests.
func Open(path string, keep int, log *slog.Logger) (*Store, error) {
	if keep <= 0 {
		keep = 20000
	}
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("store: %w", err)
		}
	}
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("store %s: %w", path, err)
	}
	// One connection: writes are serialized, and ":memory:" stays one database.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("store %s: %w", path, err)
	}
	s := &Store{db: db, log: log, started: time.Now(), keep: keep}
	if _, err := s.LoadJSON("counters", &s.counters); err != nil {
		log.Warn("store: counters unreadable, starting from zero", "err", err)
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Started is when the store was opened, i.e. when the proxy started.
func (s *Store) Started() time.Time { return s.started }

// LoadJSON decodes the value stored under key into v and reports whether
// there was one.
func (s *Store) LoadJSON(key string, v any) (bool, error) {
	var raw string
	err := s.db.QueryRow(`SELECT value FROM kv WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), v)
}

// SaveJSON stores v under key.
func (s *Store) SaveJSON(key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO kv(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, string(b))
	return err
}

// Count bumps counters under the lock and persists them.
func (s *Store) Count(fn func(c *Counters)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.counters)
	if err := s.SaveJSON("counters", s.counters); err != nil {
		s.log.Warn("store: save counters", "err", err)
	}
}

// Counters returns a copy.
func (s *Store) Counters() Counters {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counters
}

// AddTurn records a turn and returns its id (0 if the write failed).
func (s *Store) AddTurn(t Turn) int64 {
	if t.Time.IsZero() {
		t.Time = time.Now()
	}
	res, err := s.db.Exec(`INSERT INTO turns(time, project, session, msg, intent, via, query, remember, recent,
		recalled, kept, below_score, injected_tokens, reinserted, bootstrap, gate_ms, total_ms,
		prompt, block, stop_reason, answer_chars, retained)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, turnArgs(t)...)
	if err != nil {
		s.log.Warn("store: add turn", "err", err)
		return 0
	}
	id, _ := res.LastInsertId()
	s.prune("turns", id)
	return id
}

func turnArgs(t Turn) []any {
	return []any{t.Time.UnixMilli(), t.Project, t.Session, t.Msg, t.Intent, t.Via, t.Query, t.Remember, t.Recent,
		t.Recalled, t.Kept, t.BelowScore, t.InjectedTokens, t.Reinserted, t.Bootstrap, t.GateMS, t.TotalMS,
		t.Prompt, t.Block, t.StopReason, t.AnswerChars, t.Retained}
}

// UpdateTurn edits a recorded turn.
func (s *Store) UpdateTurn(id int64, fn func(t *Turn)) {
	if id == 0 {
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		s.log.Warn("store: update turn", "err", err)
		return
	}
	defer tx.Rollback()
	t, err := scanTurn(tx.QueryRow(`SELECT `+turnCols+` FROM turns WHERE id = ?`, id))
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			s.log.Warn("store: update turn", "id", id, "err", err)
		}
		return
	}
	fn(&t)
	_, err = tx.Exec(`UPDATE turns SET time=?, project=?, session=?, msg=?, intent=?, via=?, query=?, remember=?, recent=?,
		recalled=?, kept=?, below_score=?, injected_tokens=?, reinserted=?, bootstrap=?, gate_ms=?, total_ms=?,
		prompt=?, block=?, stop_reason=?, answer_chars=?, retained=? WHERE id=?`, append(turnArgs(t), id)...)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		s.log.Warn("store: update turn", "id", id, "err", err)
	}
}

type scanner interface{ Scan(dest ...any) error }

func scanTurn(r scanner) (Turn, error) {
	var t Turn
	var ms int64
	err := r.Scan(&t.ID, &ms, &t.Project, &t.Session, &t.Msg, &t.Intent, &t.Via, &t.Query, &t.Remember, &t.Recent,
		&t.Recalled, &t.Kept, &t.BelowScore, &t.InjectedTokens, &t.Reinserted, &t.Bootstrap, &t.GateMS, &t.TotalMS,
		&t.Prompt, &t.Block, &t.StopReason, &t.AnswerChars, &t.Retained)
	t.Time = time.UnixMilli(ms)
	return t, err
}

// Turn returns one turn by id.
func (s *Store) Turn(id int64) (Turn, bool) {
	t, err := scanTurn(s.db.QueryRow(`SELECT `+turnCols+` FROM turns WHERE id = ?`, id))
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			s.log.Warn("store: turn", "id", id, "err", err)
		}
		return Turn{}, false
	}
	return t, true
}

// Turns returns the newest turns first, up to limit, without the large
// text fields unless full is set.
func (s *Store) Turns(limit int, project string, full bool) []Turn {
	if limit <= 0 {
		limit = -1
	}
	out := []Turn{}
	rows, err := s.db.Query(`SELECT `+turnCols+` FROM turns WHERE ? = '' OR project = ? ORDER BY id DESC LIMIT ?`,
		project, project, limit)
	if err != nil {
		s.log.Warn("store: turns", "err", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		t, err := scanTurn(rows)
		if err != nil {
			s.log.Warn("store: turns", "err", err)
			break
		}
		if !full {
			t.Block = ""
			t.Prompt = clip(t.Prompt, 200)
		}
		out = append(out, t)
	}
	return out
}

// AddRetain records a retain outcome.
func (s *Store) AddRetain(r Retain) {
	if r.Time.IsZero() {
		r.Time = time.Now()
	}
	res, err := s.db.Exec(`INSERT INTO retains(time, kind, project, session, turn, chars, ok, err, text) VALUES(?,?,?,?,?,?,?,?,?)`,
		r.Time.UnixMilli(), r.Kind, r.Project, r.Session, r.Turn, r.Chars, r.OK, r.Err, clip(r.Text, 2000))
	if err != nil {
		s.log.Warn("store: add retain", "err", err)
		return
	}
	id, _ := res.LastInsertId()
	s.prune("retains", id)
}

// Retains returns the newest retains first.
func (s *Store) Retains(limit int) []Retain {
	if limit <= 0 {
		limit = -1
	}
	out := []Retain{}
	rows, err := s.db.Query(`SELECT id, time, kind, project, session, turn, chars, ok, err, text FROM retains ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		s.log.Warn("store: retains", "err", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var r Retain
		var ms int64
		if err := rows.Scan(&r.ID, &ms, &r.Kind, &r.Project, &r.Session, &r.Turn, &r.Chars, &r.OK, &r.Err, &r.Text); err != nil {
			s.log.Warn("store: retains", "err", err)
			break
		}
		r.Time = time.UnixMilli(ms)
		out = append(out, r)
	}
	return out
}

// Session is an aggregate over the recorded turns.
type Session struct {
	ID             string    `json:"id"`
	Project        string    `json:"project"`
	First          time.Time `json:"first"`
	Last           time.Time `json:"last"`
	Turns          int       `json:"turns"`
	Recalls        int       `json:"recalls"`
	InjectedTokens int       `json:"injectedTokens"`
	Retained       int       `json:"retained"`
}

// Sessions aggregates the recorded turns per session, newest last-seen first.
func (s *Store) Sessions() []Session {
	out := []Session{}
	// The project is the one of the session's first turn.
	rows, err := s.db.Query(`SELECT session,
		(SELECT project FROM turns f WHERE f.session = turns.session ORDER BY id LIMIT 1),
		min(time), max(time), count(*), sum(kept > 0), sum(injected_tokens), sum(retained = 'queued')
		FROM turns GROUP BY session ORDER BY max(id) DESC LIMIT 500`)
	if err != nil {
		s.log.Warn("store: sessions", "err", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var se Session
		var first, last int64
		if err := rows.Scan(&se.ID, &se.Project, &first, &last, &se.Turns, &se.Recalls, &se.InjectedTokens, &se.Retained); err != nil {
			s.log.Warn("store: sessions", "err", err)
			break
		}
		se.First, se.Last = time.UnixMilli(first), time.UnixMilli(last)
		out = append(out, se)
	}
	return out
}

// prune drops rows of table older than the newest keep, checking every
// 100 inserts.
func (s *Store) prune(table string, id int64) {
	if id%100 != 0 {
		return
	}
	if _, err := s.db.Exec(`DELETE FROM `+table+` WHERE id <= ?`, id-int64(s.keep)); err != nil {
		s.log.Warn("store: prune", "table", table, "err", err)
	}
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
