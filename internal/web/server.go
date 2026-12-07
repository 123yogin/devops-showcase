// Package web serves the status page, JSON API, health probes and metrics.
package web

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"time"

	"github.com/123yogin/devops-showcase/internal/checker"
)

//go:embed page.html
var pageHTML string

var pageTmpl = template.Must(template.New("page").Funcs(template.FuncMap{
	"pct":     formatPct,
	"ts":      func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05 UTC") },
	"tsShort": func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") },
}).Parse(pageHTML))

func formatPct(f float64) string { return fmt.Sprintf("%.2f%%", f*100) }

// BuildInfo is stamped into the binary at build time via -ldflags.
type BuildInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildTime string `json:"build_time"`
}

// Links shown in the page footer.
type Links struct {
	Repo    string
	Grafana string
	SiteURL string // public base URL (canonical, sitemap, share tags); no trailing slash
}

// Server wires the checker and metrics to HTTP handlers.
type Server struct {
	checker  *checker.Checker
	metrics  *Metrics
	build    BuildInfo
	started  time.Time
	podName  string
	links    Links
	interval time.Duration
}

// NewServer creates the HTTP server state.
func NewServer(c *checker.Checker, m *Metrics, b BuildInfo, started time.Time, pod string, l Links, interval time.Duration) *Server {
	if l.SiteURL == "" {
		l.SiteURL = DefaultSiteURL
	}
	return &Server{checker: c, metrics: m, build: b, started: started, podName: pod, links: l, interval: interval}
}

type statusResponse struct {
	Build      BuildInfo              `json:"build"`
	DeployedAt time.Time              `json:"deployed_at"`
	Pod        string                 `json:"pod"`
	AllUp      bool                   `json:"all_up"`
	Targets    []checker.TargetStatus `json:"targets"`
}

func (s *Server) status() statusResponse {
	snap := s.checker.Snapshot(30)
	all := len(snap) > 0
	for _, t := range snap {
		if !t.Up {
			all = false
		}
	}
	return statusResponse{Build: s.build, DeployedAt: s.started.UTC(), Pod: s.podName, AllUp: all, Targets: snap}
}

// Handler returns the root handler with security headers and metrics middleware.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handlePage)
	mux.HandleFunc("GET /api/status", s.handleStatus)
	mux.HandleFunc("GET /version", s.handleVersion)
	mux.HandleFunc("GET /robots.txt", s.handleRobots)
	mux.HandleFunc("GET /sitemap.xml", s.handleSitemap)
	mux.HandleFunc("GET /llms.txt", s.handleLLMs)
	mux.HandleFunc("GET /og.png", handleOG)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !s.checker.Ready() {
			http.Error(w, "warming up", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ready\n"))
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		s.metrics.Write(w, s.checker.Snapshot(0))
	})
	return s.instrument(s.httpsRedirect(securityHeaders(mux)))
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; script-src https://static.cloudflareinsights.com; connect-src 'self' https://cloudflareinsights.com; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

type recorder struct {
	http.ResponseWriter
	code int
}

func (r *recorder) WriteHeader(c int) { r.code = c; r.ResponseWriter.WriteHeader(c) }

// knownRoutes keeps the metrics label set bounded (no per-URL cardinality blowup).
var knownRoutes = map[string]bool{"/": true, "/api/status": true, "/version": true, "/healthz": true, "/readyz": true, "/metrics": true,
	"/robots.txt": true, "/sitemap.xml": true, "/llms.txt": true, "/og.png": true}

func (s *Server) instrument(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &recorder{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(rec, r)
		route := r.URL.Path
		if !knownRoutes[route] {
			route = "other"
		}
		s.metrics.ObserveRequest(route, rec.code, time.Since(start))
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) { writeJSON(w, s.status()) }

func (s *Server) handleVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, struct {
		BuildInfo
		DeployedAt time.Time `json:"deployed_at"`
	}{s.build, s.started.UTC()})
}

func (s *Server) handlePage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	data := struct {
		statusResponse
		Links           Links
		SiteURL         string
		IntervalSeconds int
		Now             time.Time
	}{s.status(), s.links, s.links.SiteURL, int(s.interval.Seconds()), time.Now()}
	if err := pageTmpl.Execute(w, data); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
	}
}
