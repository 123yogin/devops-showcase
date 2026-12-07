// Package checker probes a list of public URLs on an interval and keeps a
// rolling history so the status page can show current state and uptime.
package checker

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

// Result is the outcome of one probe of one target.
type Result struct {
	Up         bool          `json:"up"`
	StatusCode int           `json:"status_code"`
	Latency    time.Duration `json:"latency_ns"`
	Error      string        `json:"error,omitempty"`
	CheckedAt  time.Time     `json:"checked_at"`
}

// TargetStatus is the public view of one target.
type TargetStatus struct {
	URL         string    `json:"url"`
	Up          bool      `json:"up"`
	StatusCode  int       `json:"status_code"`
	LatencyMS   int64     `json:"latency_ms"`
	Error       string    `json:"error,omitempty"`
	CheckedAt   time.Time `json:"checked_at"`
	UptimeRatio float64   `json:"uptime_ratio"`
	Checks      int       `json:"checks"`
	ChecksOK    int       `json:"checks_ok"`
	Recent      []bool    `json:"recent"`
}

// Observer is notified after every probe (used for Prometheus metrics).
type Observer func(url string, r Result)

// Checker probes targets and stores up to historySize results per target.
type Checker struct {
	client      *http.Client
	targets     []string
	historySize int
	observer    Observer

	mu      sync.RWMutex
	history map[string][]Result
	rounds  int
}

// New builds a Checker. timeout bounds each probe.
func New(targets []string, timeout time.Duration, historySize int, obs Observer) *Checker {
	if historySize < 1 {
		historySize = 1
	}
	return &Checker{
		client: &http.Client{
			Timeout: timeout,
			// Do not follow redirects forever; 5 hops is plenty for a status check.
			CheckRedirect: func(_ *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return errors.New("too many redirects")
				}
				return nil
			},
		},
		targets:     targets,
		historySize: historySize,
		observer:    obs,
		history:     make(map[string][]Result, len(targets)),
	}
}

// Probe checks one URL once. A target is "up" when it answers with a status < 500.
func (c *Checker) Probe(ctx context.Context, url string) Result {
	start := time.Now()
	r := Result{CheckedAt: start.UTC()}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		r.Error = err.Error()
		return r
	}
	req.Header.Set("User-Agent", "devops-showcase-statuspage/1.0 (+https://github.com/123yogin/devops-showcase)")
	resp, err := c.client.Do(req)
	r.Latency = time.Since(start)
	if err != nil {
		r.Error = err.Error()
		return r
	}
	_ = resp.Body.Close()
	r.StatusCode = resp.StatusCode
	r.Up = resp.StatusCode < 500
	return r
}

// RunOnce probes every target concurrently and records the results.
func (c *Checker) RunOnce(ctx context.Context) {
	var wg sync.WaitGroup
	results := make([]Result, len(c.targets))
	for i, t := range c.targets {
		wg.Add(1)
		go func(i int, t string) {
			defer wg.Done()
			results[i] = c.Probe(ctx, t)
		}(i, t)
	}
	wg.Wait()

	c.mu.Lock()
	for i, t := range c.targets {
		h := append(c.history[t], results[i])
		if len(h) > c.historySize {
			h = h[len(h)-c.historySize:]
		}
		c.history[t] = h
	}
	c.rounds++
	c.mu.Unlock()

	if c.observer != nil {
		for i, t := range c.targets {
			c.observer(t, results[i])
		}
	}
}

// Run probes immediately and then on every interval until ctx is done.
func (c *Checker) Run(ctx context.Context, interval time.Duration) {
	c.RunOnce(ctx)
	tk := time.NewTicker(interval)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			c.RunOnce(ctx)
		}
	}
}

// Ready reports whether at least one full round of checks has finished.
func (c *Checker) Ready() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.rounds > 0
}

// Snapshot returns the current status of every target, in configured order.
func (c *Checker) Snapshot(recentN int) []TargetStatus {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]TargetStatus, 0, len(c.targets))
	for _, t := range c.targets {
		h := c.history[t]
		ts := TargetStatus{URL: t}
		for _, r := range h {
			ts.Checks++
			if r.Up {
				ts.ChecksOK++
			}
		}
		if ts.Checks > 0 {
			last := h[len(h)-1]
			ts.Up = last.Up
			ts.StatusCode = last.StatusCode
			ts.LatencyMS = last.Latency.Milliseconds()
			ts.Error = last.Error
			ts.CheckedAt = last.CheckedAt
			ts.UptimeRatio = float64(ts.ChecksOK) / float64(ts.Checks)
		}
		start := len(h) - recentN
		if start < 0 {
			start = 0
		}
		for _, r := range h[start:] {
			ts.Recent = append(ts.Recent, r.Up)
		}
		out = append(out, ts)
	}
	return out
}
