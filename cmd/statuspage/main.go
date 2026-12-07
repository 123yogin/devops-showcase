// Command statuspage serves a small public status page that checks a few
// URLs on an interval and exposes Prometheus metrics.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/123yogin/devops-showcase/internal/checker"
	"github.com/123yogin/devops-showcase/internal/web"
)

// Set at build time with -ldflags "-X main.version=... -X main.commit=... -X main.buildTime=...".
var (
	version   = "dev"
	commit    = "none"
	buildTime = "unknown"
)

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func parseTargets(s string) []string {
	var out []string
	for _, t := range strings.Split(s, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	started := time.Now()

	interval, err := time.ParseDuration(env("CHECK_INTERVAL", "30s"))
	if err != nil || interval < 5*time.Second {
		interval = 30 * time.Second
	}
	history, err := strconv.Atoi(env("HISTORY_SIZE", "2880")) // 24h at 30s
	if err != nil {
		history = 2880
	}
	targets := parseTargets(env("TARGETS", "https://yoginparmar.gumroad.com,https://dailybudget.dpdns.org,https://github.com"))
	build := web.BuildInfo{Version: version, Commit: commit, BuildTime: buildTime}

	metrics := web.NewMetrics(build, started)
	chk := checker.New(targets, 10*time.Second, history, metrics.ObserveCheck)
	srv := web.NewServer(chk, metrics, build, started, env("POD_NAME", ""),
		web.Links{Repo: env("REPO_URL", "https://github.com/123yogin/devops-showcase"), Grafana: env("GRAFANA_URL", ""), SiteURL: env("SITE_URL", web.DefaultSiteURL)},
		interval)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go chk.Run(ctx, interval)

	hs := &http.Server{
		Addr:              ":" + env("PORT", "8080"),
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		log.Info("listening", "addr", hs.Addr, "version", version, "commit", commit, "targets", targets)
		if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server failed", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	log.Info("shutting down")
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = hs.Shutdown(shutCtx)
}
