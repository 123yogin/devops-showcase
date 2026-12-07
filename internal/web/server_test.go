package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/123yogin/devops-showcase/internal/checker"
)

func newTestServer(t *testing.T) (*httptest.Server, *checker.Checker) {
	t.Helper()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	t.Cleanup(target.Close)
	b := BuildInfo{Version: "v1.2.3", Commit: "abc1234", BuildTime: "2026-01-01T00:00:00Z"}
	m := NewMetrics(b, time.Unix(1700000000, 0))
	c := checker.New([]string{target.URL}, time.Second, 10, m.ObserveCheck)
	s := NewServer(c, m, b, time.Unix(1700000000, 0), "pod-1", Links{Repo: "https://example.com/repo"}, 30*time.Second)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts, c
}

func get(t *testing.T, url string) (int, http.Header, string) {
	t.Helper()
	resp, err := http.Get(url) //nolint:gosec,noctx // test URL
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(b)
}

func TestReadinessFlipsAfterFirstCheck(t *testing.T) {
	ts, c := newTestServer(t)
	if code, _, _ := get(t, ts.URL+"/readyz"); code != 503 {
		t.Fatalf("readyz before checks = %d, want 503", code)
	}
	c.RunOnce(context.Background())
	if code, _, _ := get(t, ts.URL+"/readyz"); code != 200 {
		t.Fatalf("readyz after checks = %d, want 200", code)
	}
	if code, _, _ := get(t, ts.URL+"/healthz"); code != 200 {
		t.Fatalf("healthz = %d", code)
	}
}

func TestPageAndAPI(t *testing.T) {
	ts, c := newTestServer(t)
	c.RunOnce(context.Background())

	code, h, body := get(t, ts.URL+"/")
	if code != 200 || !strings.Contains(body, "v1.2.3") || !strings.Contains(body, "All systems operational") {
		t.Fatalf("page: code=%d body=%.200s", code, body)
	}
	if h.Get("Content-Security-Policy") == "" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("missing security headers")
	}

	_, _, body = get(t, ts.URL+"/api/status")
	var st statusResponse
	if err := json.Unmarshal([]byte(body), &st); err != nil {
		t.Fatal(err)
	}
	if !st.AllUp || st.Build.Commit != "abc1234" || len(st.Targets) != 1 {
		t.Fatalf("unexpected status: %+v", st)
	}

	if code, _, _ := get(t, ts.URL+"/does-not-exist"); code != 404 {
		t.Fatalf("unknown path = %d, want 404", code)
	}
}

func TestMetrics(t *testing.T) {
	ts, c := newTestServer(t)
	c.RunOnce(context.Background())
	get(t, ts.URL+"/")
	get(t, ts.URL+"/random-junk-path")
	_, _, body := get(t, ts.URL+"/metrics")
	for _, want := range []string{
		`showcase_build_info{version="v1.2.3",commit="abc1234"`,
		`showcase_http_requests_total{route="/",code="200"} 1`,
		`showcase_http_requests_total{route="other",code="404"} 1`,
		`showcase_target_up{target="http://127.0.0.1:`,
		`showcase_target_uptime_ratio{target=`,
		`showcase_start_time_seconds 1700000000`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %q", want)
		}
	}
}

func TestSEOEndpoints(t *testing.T) {
	ts, c := newTestServer(t)
	c.RunOnce(context.Background())

	_, _, page := get(t, ts.URL+"/")
	for _, want := range []string{
		`<link rel="canonical" href="https://showcase.dailybudget.dpdns.org/">`,
		`<meta name="description"`,
		`og:image" content="https://showcase.dailybudget.dpdns.org/og.png"`,
		`application/ld+json`,
		`Yogin Parmar`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page missing %q", want)
		}
	}
	// The JSON-LD block must stay valid JSON after template escaping.
	start := strings.Index(page, `<script type="application/ld+json">`)
	end := strings.Index(page[start:], "</script>")
	var ld map[string]any
	if err := json.Unmarshal([]byte(page[start+len(`<script type="application/ld+json">`):start+end]), &ld); err != nil {
		t.Fatalf("JSON-LD invalid: %v", err)
	}

	for path, want := range map[string]string{
		"/robots.txt":  "Sitemap: https://showcase.dailybudget.dpdns.org/sitemap.xml",
		"/sitemap.xml": "<lastmod>2026-01-01</lastmod>",
		"/llms.txt":    "# DevOps Showcase",
	} {
		code, _, body := get(t, ts.URL+path)
		if code != 200 || !strings.Contains(body, want) {
			t.Errorf("%s: code=%d, missing %q", path, code, want)
		}
	}
	if code, h, _ := get(t, ts.URL+"/og.png"); code != 200 || h.Get("Content-Type") != "image/png" {
		t.Errorf("og.png: code=%d type=%s", code, h.Get("Content-Type"))
	}
}

func TestHTTPSRedirect(t *testing.T) {
	ts, _ := newTestServer(t)
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/?x=1", nil) //nolint:noctx // test
	req.Header.Set("X-Forwarded-Proto", "http")
	req.Host = "showcase.example"
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 301 || resp.Header.Get("Location") != "https://showcase.dailybudget.dpdns.org/" {
		t.Fatalf("redirect: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
}
