package web

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/123yogin/devops-showcase/internal/checker"
)

// Metrics is a tiny, dependency-free Prometheus text-format registry.
// It only tracks what this app needs, with bounded label values.
type Metrics struct {
	mu        sync.Mutex
	requests  map[[2]string]float64 // {route, code} -> count
	durSum    map[string]float64    // route -> seconds
	durCount  map[string]float64
	targetUp  map[string]float64
	targetLat map[string]float64
	checks    map[[2]string]float64 // {target, result} -> count
	build     BuildInfo
	startTime time.Time
}

// NewMetrics creates an empty registry.
func NewMetrics(b BuildInfo, start time.Time) *Metrics {
	return &Metrics{
		requests:  map[[2]string]float64{},
		durSum:    map[string]float64{},
		durCount:  map[string]float64{},
		targetUp:  map[string]float64{},
		targetLat: map[string]float64{},
		checks:    map[[2]string]float64{},
		build:     b,
		startTime: start,
	}
}

// ObserveRequest records one HTTP request.
func (m *Metrics) ObserveRequest(route string, code int, d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests[[2]string{route, fmt.Sprint(code)}]++
	m.durSum[route] += d.Seconds()
	m.durCount[route]++
}

// ObserveCheck records one probe result (wired as the checker's Observer).
func (m *Metrics) ObserveCheck(target string, r checker.Result) {
	m.mu.Lock()
	defer m.mu.Unlock()
	up, res := 0.0, "fail"
	if r.Up {
		up, res = 1, "ok"
	}
	m.targetUp[target] = up
	m.targetLat[target] = r.Latency.Seconds()
	m.checks[[2]string{target, res}]++
}

func esc(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s)
}

// Write renders all metrics in Prometheus text exposition format.
func (m *Metrics) Write(w io.Writer, snap []checker.TargetStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()

	_, _ = fmt.Fprintln(w, "# HELP showcase_build_info Build metadata of the running version.")
	_, _ = fmt.Fprintln(w, "# TYPE showcase_build_info gauge")
	_, _ = fmt.Fprintf(w, "showcase_build_info{version=\"%s\",commit=\"%s\",build_time=\"%s\"} 1\n",
		esc(m.build.Version), esc(m.build.Commit), esc(m.build.BuildTime))

	_, _ = fmt.Fprintln(w, "# HELP showcase_start_time_seconds Unix time the process started (deploy time).")
	_, _ = fmt.Fprintln(w, "# TYPE showcase_start_time_seconds gauge")
	_, _ = fmt.Fprintf(w, "showcase_start_time_seconds %d\n", m.startTime.Unix())

	_, _ = fmt.Fprintln(w, "# HELP showcase_http_requests_total HTTP requests served, by route and status code.")
	_, _ = fmt.Fprintln(w, "# TYPE showcase_http_requests_total counter")
	keys := make([][2]string, 0, len(m.requests))
	for k := range m.requests {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i][0]+keys[i][1] < keys[j][0]+keys[j][1] })
	for _, k := range keys {
		_, _ = fmt.Fprintf(w, "showcase_http_requests_total{route=\"%s\",code=\"%s\"} %g\n", esc(k[0]), k[1], m.requests[k])
	}

	_, _ = fmt.Fprintln(w, "# HELP showcase_http_request_duration_seconds Time spent serving HTTP requests.")
	_, _ = fmt.Fprintln(w, "# TYPE showcase_http_request_duration_seconds summary")
	routes := make([]string, 0, len(m.durCount))
	for r := range m.durCount {
		routes = append(routes, r)
	}
	sort.Strings(routes)
	for _, r := range routes {
		_, _ = fmt.Fprintf(w, "showcase_http_request_duration_seconds_sum{route=\"%s\"} %g\n", esc(r), m.durSum[r])
		_, _ = fmt.Fprintf(w, "showcase_http_request_duration_seconds_count{route=\"%s\"} %g\n", esc(r), m.durCount[r])
	}

	_, _ = fmt.Fprintln(w, "# HELP showcase_target_up 1 if the last check of the target succeeded.")
	_, _ = fmt.Fprintln(w, "# TYPE showcase_target_up gauge")
	for _, t := range snap {
		if v, ok := m.targetUp[t.URL]; ok {
			_, _ = fmt.Fprintf(w, "showcase_target_up{target=\"%s\"} %g\n", esc(t.URL), v)
		}
	}
	_, _ = fmt.Fprintln(w, "# HELP showcase_target_latency_seconds Latency of the last check.")
	_, _ = fmt.Fprintln(w, "# TYPE showcase_target_latency_seconds gauge")
	for _, t := range snap {
		if v, ok := m.targetLat[t.URL]; ok {
			_, _ = fmt.Fprintf(w, "showcase_target_latency_seconds{target=\"%s\"} %g\n", esc(t.URL), v)
		}
	}
	_, _ = fmt.Fprintln(w, "# HELP showcase_target_uptime_ratio Share of successful checks in the kept history.")
	_, _ = fmt.Fprintln(w, "# TYPE showcase_target_uptime_ratio gauge")
	for _, t := range snap {
		if t.Checks > 0 {
			_, _ = fmt.Fprintf(w, "showcase_target_uptime_ratio{target=\"%s\"} %g\n", esc(t.URL), t.UptimeRatio)
		}
	}
	_, _ = fmt.Fprintln(w, "# HELP showcase_target_checks_total Checks performed, by result.")
	_, _ = fmt.Fprintln(w, "# TYPE showcase_target_checks_total counter")
	ck := make([][2]string, 0, len(m.checks))
	for k := range m.checks {
		ck = append(ck, k)
	}
	sort.Slice(ck, func(i, j int) bool { return ck[i][0]+ck[i][1] < ck[j][0]+ck[j][1] })
	for _, k := range ck {
		_, _ = fmt.Fprintf(w, "showcase_target_checks_total{target=\"%s\",result=\"%s\"} %g\n", esc(k[0]), k[1], m.checks[k])
	}
}
