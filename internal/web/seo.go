package web

import (
	_ "embed"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// DefaultSiteURL is the public address used for canonical, sitemap and share
// tags when SITE_URL is not set.
const DefaultSiteURL = "https://showcase.dailybudget.dpdns.org"

//go:embed og.png
var ogPNG []byte

// robots.txt: everyone may crawl, including AI search and answer engines.
// The JSON/metrics endpoints are not useful search results.
const robotsTxt = `User-agent: *
Allow: /
Disallow: /api/
Disallow: /metrics

User-agent: GPTBot
User-agent: OAI-SearchBot
User-agent: ChatGPT-User
User-agent: ClaudeBot
User-agent: Claude-SearchBot
User-agent: PerplexityBot
User-agent: Google-Extended
User-agent: Applebot-Extended
User-agent: Bingbot
Allow: /
Disallow: /api/
Disallow: /metrics

Sitemap: %s/sitemap.xml
`

const llmsTxt = `# DevOps Showcase

> A small, real system that shows how Yogin Parmar, a DevOps engineer in Gujarat, India, builds and runs infrastructure: a Go status page shipped with GitOps to a k3s Kubernetes cluster, with public monitoring.

Key facts:
- What it does: every 30 seconds it checks a few public websites and shows whether each is up, its response time and uptime, plus its own version, Git commit and deploy time.
- How it ships: push to GitHub -> GitHub Actions runs lint, tests and a vulnerability scan, builds a signed image for amd64 and arm64 (SBOM + provenance) -> commits the new tag -> Argo CD deploys it to k3s.
- Where it runs: a single Oracle Cloud ARM VM (Ubuntu 24.04) behind an outbound-only Cloudflare Tunnel; no open inbound ports.
- Monitoring: Prometheus scrapes the app and Argo CD; Grafana dashboards are public and read-only.
- Built by: Yogin Parmar. Portfolio: https://yoginparmar.pages.dev/ . GitHub: https://github.com/123yogin

## Pages
- [Live status page](%[1]s/): the running app
- [Source code, pipeline and architecture](https://github.com/123yogin/devops-showcase): README with diagrams
- [Live metrics (Grafana, read-only)](https://grafana-showcase.dailybudget.dpdns.org)
- [JSON status API](%[1]s/api/status) and [version](%[1]s/version)
`

func (s *Server) handleRobots(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = fmt.Fprintf(w, robotsTxt, s.links.SiteURL)
}

func (s *Server) handleLLMs(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = fmt.Fprintf(w, llmsTxt, s.links.SiteURL)
}

func (s *Server) handleSitemap(w http.ResponseWriter, _ *http.Request) {
	lastmod := s.started.UTC()
	if t, err := time.Parse(time.RFC3339, s.build.BuildTime); err == nil {
		lastmod = t.UTC()
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
  <url><loc>%s/</loc><lastmod>%s</lastmod></url>
</urlset>
`, s.links.SiteURL, lastmod.Format("2006-01-02"))
}

func handleOG(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(ogPNG)
}

// httpsRedirect sends plain-http visitors (Cloudflare sets X-Forwarded-Proto)
// to https, so search engines see one canonical address. Probes inside the
// cluster carry no such header and are not affected. The target is always the
// configured site address (never the request's Host header: no open redirect).
// Only the one HTML page needs a canonical address; API paths are left alone.
func (s *Server) httpsRedirect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "http") && strings.HasPrefix(s.links.SiteURL, "https://") {
			http.Redirect(w, r, s.links.SiteURL+"/", http.StatusMovedPermanently)
			return
		}
		next.ServeHTTP(w, r)
	})
}
