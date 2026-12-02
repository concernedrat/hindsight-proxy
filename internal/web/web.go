// Package web serves the embedded React UI and its JSON API under /_/ on
// the proxy's own port. Claude Code only ever calls /v1/... and /api/hello,
// so the prefix cannot collide with API traffic.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/concernedrat/hindsight-proxy/internal/config"
	"github.com/concernedrat/hindsight-proxy/internal/hindsight"
	"github.com/concernedrat/hindsight-proxy/internal/proxy"
	"github.com/concernedrat/hindsight-proxy/internal/retain"
	"github.com/concernedrat/hindsight-proxy/internal/stats"
)

//go:embed all:dist
var dist embed.FS

// Prefix is where the UI lives.
const Prefix = "/_/"

// Deps are what the API reads.
type Deps struct {
	Version string
	Config  config.Config
	Proxy   *proxy.Proxy
	Worker  *retain.Worker
	Stats   *stats.Store
	HS      *hindsight.Client
}

// Handler returns the handler for everything under Prefix.
func Handler(d Deps) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_/api/overview", d.overview)
	mux.HandleFunc("GET /_/api/turns", d.turns)
	mux.HandleFunc("GET /_/api/turns/{id}", d.turn)
	mux.HandleFunc("GET /_/api/retains", d.retains)
	mux.HandleFunc("GET /_/api/sessions", d.sessions)
	mux.HandleFunc("GET /_/api/settings", d.getSettings)
	mux.HandleFunc("PUT /_/api/settings", d.putSettings)

	static, _ := fs.Sub(dist, "dist")
	files := http.FileServer(http.FS(static))
	mux.HandleFunc("/_/", func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(path.Clean(r.URL.Path), Prefix)
		if rel != "" {
			if st, err := fs.Stat(static, rel); err == nil && !st.IsDir() {
				if strings.HasPrefix(rel, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				r.URL.Path = "/" + rel
				files.ServeHTTP(w, r)
				return
			}
			if strings.HasPrefix(rel, "assets/") {
				http.NotFound(w, r)
				return
			}
		}
		r.URL.Path = "/"
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
	cop := http.NewCrossOriginProtection()
	guarded := cop.Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		guarded.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

type overview struct {
	Version   string          `json:"version"`
	Started   time.Time       `json:"started"`
	Now       time.Time       `json:"now"`
	Listen    string          `json:"listen"`
	Upstream  string          `json:"upstream"`
	Hindsight hindsightStatus `json:"hindsight"`
	Gate      gateStatus      `json:"gate"`
	Queue     queueStatus     `json:"queue"`
	Settings  proxy.Settings  `json:"settings"`
	Counters  stats.Counters  `json:"counters"`
	Recent    []stats.Turn    `json:"recent"`
	Sessions  []stats.Session `json:"sessions"`
	Config    map[string]any  `json:"config"`
}

type hindsightStatus struct {
	URL   string         `json:"url"`
	Bank  string         `json:"bank"`
	OK    bool           `json:"ok"`
	Err   string         `json:"err,omitempty"`
	Stats map[string]any `json:"stats,omitempty"`
}

type gateStatus struct {
	Model   string `json:"model"`
	LLM     bool   `json:"llm"`
	Timeout int    `json:"timeoutSeconds"`
}

type queueStatus struct {
	Depth int `json:"depth"`
	Cap   int `json:"cap"`
}

func (d Deps) overview(w http.ResponseWriter, r *http.Request) {
	hs := hindsightStatus{URL: d.Config.Hindsight.URL, Bank: d.Config.Hindsight.Bank}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if st, err := d.HS.Stats(ctx); err != nil {
		hs.Err = err.Error()
	} else {
		hs.OK = true
		hs.Stats = st
	}
	depth, capacity := d.Worker.Depth()
	writeJSON(w, overview{
		Version:   d.Version,
		Started:   d.Stats.Started(),
		Now:       time.Now(),
		Listen:    d.Config.Listen,
		Upstream:  d.Config.Upstream,
		Hindsight: hs,
		Gate:      gateStatus{Model: d.Config.Gate.Model, LLM: d.Proxy.Gate().Enabled(), Timeout: d.Config.Gate.TimeoutSeconds},
		Queue:     queueStatus{Depth: depth, Cap: capacity},
		Settings:  d.Proxy.Settings().Get(),
		Counters:  d.Stats.Counters(),
		Recent:    d.Stats.Turns(10, "", false),
		Sessions:  d.Stats.Sessions(),
		Config: map[string]any{
			"path":    config.DefaultPath(),
			"keyFile": d.Config.Gate.KeyFile,
			"retain":  d.Config.Retain,
		},
	})
}

func (d Deps) turns(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 100
	}
	writeJSON(w, d.Stats.Turns(limit, r.URL.Query().Get("project"), false))
}

func (d Deps) turn(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	t, ok := d.Stats.Turn(id)
	if !ok {
		http.Error(w, "no such turn", http.StatusNotFound)
		return
	}
	writeJSON(w, t)
}

func (d Deps) retains(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 100
	}
	writeJSON(w, d.Stats.Retains(limit))
}

func (d Deps) sessions(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, d.Stats.Sessions())
}

func (d Deps) getSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, d.Proxy.Settings().Get())
}

func (d Deps) putSettings(w http.ResponseWriter, r *http.Request) {
	var s proxy.Settings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&s); err != nil {
		http.Error(w, "bad json: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := d.Proxy.Settings().Set(s); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, d.Proxy.Settings().Get())
}
