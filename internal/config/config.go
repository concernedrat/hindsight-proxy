// Package config loads the proxy configuration from an optional TOML file
// (default ~/.config/hindsight-proxy/config.toml) over built-in defaults.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Config is the whole proxy configuration.
type Config struct {
	Listen   string `toml:"listen"`    // address the proxy listens on
	Upstream string `toml:"upstream"`  // the real Anthropic API
	LogLevel string `toml:"log_level"` // debug, info, warn, error

	Hindsight Hindsight `toml:"hindsight"`
	Gate      Gate      `toml:"gate"`
	Recall    Recall    `toml:"recall"`
	Retain    Retain    `toml:"retain"`
	Store     Store     `toml:"store"`
}

// Hindsight locates the memory server.
type Hindsight struct {
	URL  string `toml:"url"`
	Bank string `toml:"bank"`
}

// Gate configures the intent classifier / query rewriter.
type Gate struct {
	Model          string `toml:"model"`
	KeyFile        string `toml:"key_file"` // file holding the Anthropic API key; never the user's Claude Code credentials
	TimeoutSeconds int    `toml:"timeout_seconds"`
}

// Recall configures retrieval and injection.
type Recall struct {
	Enabled            bool    `toml:"enabled"`
	MinScore           float64 `toml:"min_score"`            // drop results whose scores.final is below this
	MaxTokens          int     `toml:"max_tokens"`           // hard cap on injected memory per prompt
	Bootstrap          bool    `toml:"bootstrap"`            // inject standing knowledge pages on the first prompt of a session
	BootstrapMaxTokens int     `toml:"bootstrap_max_tokens"` // cap for the bootstrap block
}

// Retain configures the write-back worker.
type Retain struct {
	Enabled   bool `toml:"enabled" json:"enabled"`
	QueueSize int  `toml:"queue_size" json:"queueSize"`
	MaxChars  int  `toml:"max_chars" json:"maxChars"` // cap per side (prompt / answer) of a retained turn
}

// Store locates the SQLite file holding turns, retains, counters and
// settings edited from the web UI.
type Store struct {
	Path string `toml:"path"` // "~/" is expanded
	Keep int    `toml:"keep"` // turns and retains kept, each
}

// Default returns the built-in configuration.
func Default() Config {
	return Config{
		Listen:    "127.0.0.1:8787",
		Upstream:  "https://api.anthropic.com",
		LogLevel:  "info",
		Hindsight: Hindsight{URL: "http://localhost:8888", Bank: "team"},
		Gate:      Gate{Model: "claude-haiku-5-5", KeyFile: "~/hindsight-key.txt", TimeoutSeconds: 8},
		Recall:    Recall{Enabled: true, MinScore: 0.3, MaxTokens: 1500, Bootstrap: true, BootstrapMaxTokens: 3000},
		Retain:    Retain{Enabled: true, QueueSize: 64, MaxChars: 4000},
		Store:     Store{Path: defaultStorePath(), Keep: 20000},
	}
}

// DefaultPath is where Load looks when no path is given.
func DefaultPath() string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "hindsight-proxy", "config.toml")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "hindsight-proxy", "config.toml")
}

func defaultStorePath() string {
	if x := os.Getenv("XDG_DATA_HOME"); x != "" {
		return filepath.Join(x, "hindsight-proxy", "proxy.db")
	}
	return "~/.local/share/hindsight-proxy/proxy.db"
}

// StorePath returns store.path with "~/" expanded.
func (c Config) StorePath() (string, error) {
	return expandHome(c.Store.Path)
}

func expandHome(p string) (string, error) {
	if !strings.HasPrefix(p, "~/") {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, p[2:]), nil
}

// Load reads path over the defaults. A missing file is not an error when
// path is the default location.
func Load(path string) (Config, error) {
	cfg := Default()
	explicit := path != ""
	if !explicit {
		path = DefaultPath()
	}
	md, err := toml.DecodeFile(path, &cfg)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !explicit {
			return cfg, cfg.validate()
		}
		return cfg, fmt.Errorf("config %s: %w", path, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		return cfg, fmt.Errorf("config %s: unknown keys: %v", path, undecoded)
	}
	return cfg, cfg.validate()
}

func (c Config) validate() error {
	if c.Listen == "" || c.Upstream == "" {
		return errors.New("listen and upstream must be set")
	}
	if c.Hindsight.URL == "" || c.Hindsight.Bank == "" {
		return errors.New("hindsight.url and hindsight.bank must be set")
	}
	if c.Store.Path == "" {
		return errors.New("store.path must be set")
	}
	if c.Recall.MaxTokens <= 0 || c.Retain.MaxChars <= 0 {
		return errors.New("recall.max_tokens and retain.max_chars must be positive")
	}
	return nil
}

// GateTimeout returns the gate call timeout as a duration.
func (c Config) GateTimeout() time.Duration {
	if c.Gate.TimeoutSeconds <= 0 {
		return 8 * time.Second
	}
	return time.Duration(c.Gate.TimeoutSeconds) * time.Second
}

// GateKey reads the API key for the gate model from gate.key_file. An
// empty key disables the LLM gate (heuristics only).
func (c Config) GateKey() (string, error) {
	p := c.Gate.KeyFile
	if p == "" {
		return "", nil
	}
	p, err := expandHome(p)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}
