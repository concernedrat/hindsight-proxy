// Command hindsight-proxy sits between Claude Code and the Anthropic API,
// recalling Hindsight memories into each human prompt and retaining
// finished turns in the background.
//
//	ANTHROPIC_BASE_URL=http://127.0.0.1:8787 claude
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/concernedrat/hindsight-proxy/internal/config"
	"github.com/concernedrat/hindsight-proxy/internal/gate"
	"github.com/concernedrat/hindsight-proxy/internal/hindsight"
	"github.com/concernedrat/hindsight-proxy/internal/proxy"
	"github.com/concernedrat/hindsight-proxy/internal/retain"
	"github.com/concernedrat/hindsight-proxy/internal/stats"
	"github.com/concernedrat/hindsight-proxy/internal/web"
)

// Version is set at build time.
var Version = "dev"

func main() {
	cfgPath := flag.String("config", "", "config file (default ~/.config/hindsight-proxy/config.toml)")
	listen := flag.String("listen", "", "override listen address")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(Version)
		return
	}
	if err := run(*cfgPath, *listen); err != nil {
		fmt.Fprintln(os.Stderr, "hindsight-proxy:", err)
		os.Exit(1)
	}
}

func run(cfgPath, listen string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	if listen != "" {
		cfg.Listen = listen
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
		return fmt.Errorf("log_level: %w", err)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	// The proxy must never route its own gate calls through itself.
	if os.Getenv("ANTHROPIC_BASE_URL") != "" {
		log.Warn("ANTHROPIC_BASE_URL is set in the proxy's environment; ignoring it for gate calls")
	}

	hs := hindsight.New(cfg.Hindsight.URL, cfg.Hindsight.Bank)
	pingCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := hs.Ping(pingCtx); err != nil {
		log.Warn("hindsight unreachable at start; requests pass through until it is", "url", cfg.Hindsight.URL, "err", err)
	}
	cancel()

	key, err := cfg.GateKey()
	if err != nil {
		log.Warn("gate key unreadable; running heuristics-only gate", "file", cfg.Gate.KeyFile, "err", err)
	}
	g := gate.New(key, cfg.Gate.Model, cfg.Upstream, cfg.GateTimeout(), log)
	go func() {
		wctx, c := context.WithTimeout(context.Background(), 30*time.Second)
		defer c()
		g.Warm(wctx)
	}()

	dbPath, err := cfg.StorePath()
	if err != nil {
		return err
	}
	st, err := stats.Open(dbPath, cfg.Store.Keep, log)
	if err != nil {
		return err
	}
	defer st.Close()
	w := retain.New(hs, cfg.Retain.QueueSize, cfg.Retain.MaxChars, st, log)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	w.Start(ctx)

	p, err := proxy.New(cfg, hs, g, w, st, log)
	if err != nil {
		return err
	}
	ui := web.Handler(web.Deps{Version: Version, Config: cfg, Proxy: p, Worker: w, Stats: st, HS: hs})
	mux := http.NewServeMux()
	mux.Handle(web.Prefix, ui)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, web.Prefix, http.StatusFound)
	})
	mux.Handle("/", p)
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           mux,
		ReadHeaderTimeout: 30 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shCtx, c := context.WithTimeout(context.Background(), 10*time.Second)
		defer c()
		_ = srv.Shutdown(shCtx)
	}()
	log.Info("listening", "addr", cfg.Listen, "ui", "http://"+cfg.Listen+web.Prefix, "upstream", cfg.Upstream, "hindsight", cfg.Hindsight.URL,
		"bank", cfg.Hindsight.Bank, "store", dbPath, "gate", cfg.Gate.Model, "gate_llm", g.Enabled(), "version", Version)
	err = srv.ListenAndServe()
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	// Flush queued retains before exiting.
	dctx, c := context.WithTimeout(context.Background(), 20*time.Second)
	defer c()
	w.Drain(dctx)
	w.Wait()
	log.Info("stopped")
	return nil
}
