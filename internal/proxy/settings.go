package proxy

import (
	"errors"
	"fmt"
	"sync"

	"github.com/concernedrat/hindsight-proxy/internal/config"
	"github.com/concernedrat/hindsight-proxy/internal/stats"
)

// Settings are the knobs that can change while the proxy runs. They start
// from config.toml and are edited from the web UI; edits are saved in the
// stats store, not config.toml, and win over the file on the next start.
type Settings struct {
	RecallEnabled      bool    `json:"recallEnabled"`
	RetainEnabled      bool    `json:"retainEnabled"`
	Bootstrap          bool    `json:"bootstrap"`
	MinScore           float64 `json:"minScore"`
	MaxTokens          int     `json:"maxTokens"`
	BootstrapMaxTokens int     `json:"bootstrapMaxTokens"`
}

// SettingsStore guards Settings.
type SettingsStore struct {
	mu sync.RWMutex
	s  Settings
	db *stats.Store
}

// NewSettings seeds the store from the config, then from the last edit
// saved in db.
func NewSettings(cfg config.Config, db *stats.Store) *SettingsStore {
	st := &SettingsStore{db: db, s: Settings{
		RecallEnabled:      cfg.Recall.Enabled,
		RetainEnabled:      cfg.Retain.Enabled,
		Bootstrap:          cfg.Recall.Bootstrap,
		MinScore:           cfg.Recall.MinScore,
		MaxTokens:          cfg.Recall.MaxTokens,
		BootstrapMaxTokens: cfg.Recall.BootstrapMaxTokens,
	}}
	saved := st.s
	if ok, err := db.LoadJSON("settings", &saved); err == nil && ok {
		st.s = saved
	}
	return st
}

// Get returns a copy.
func (st *SettingsStore) Get() Settings {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return st.s
}

// Set validates and replaces the settings.
func (st *SettingsStore) Set(s Settings) error {
	if s.MinScore < 0 || s.MinScore > 2 {
		return errors.New("minScore must be between 0 and 2")
	}
	if s.MaxTokens < 100 || s.MaxTokens > 20000 {
		return errors.New("maxTokens must be between 100 and 20000")
	}
	if s.BootstrapMaxTokens < 0 || s.BootstrapMaxTokens > 20000 {
		return errors.New("bootstrapMaxTokens must be between 0 and 20000")
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if err := st.db.SaveJSON("settings", s); err != nil {
		return fmt.Errorf("save settings: %w", err)
	}
	st.s = s
	return nil
}
