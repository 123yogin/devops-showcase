package checker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestProbeUpAndDown(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer ok.Close()
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer broken.Close()
	notFound := httptest.NewServer(http.NotFoundHandler())
	defer notFound.Close()

	c := New(nil, 2*time.Second, 10, nil)
	tests := []struct {
		name string
		url  string
		up   bool
		code int
	}{
		{"200 is up", ok.URL, true, 200},
		{"502 is down", broken.URL, false, 502},
		{"404 still answers, counts as up", notFound.URL, true, 404},
		{"connection refused is down", "http://127.0.0.1:1", false, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := c.Probe(context.Background(), tc.url)
			if r.Up != tc.up || r.StatusCode != tc.code {
				t.Fatalf("got up=%v code=%d err=%q, want up=%v code=%d", r.Up, r.StatusCode, r.Error, tc.up, tc.code)
			}
		})
	}
}

func TestProbeTimeout(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
	}))
	defer slow.Close()
	c := New(nil, 50*time.Millisecond, 10, nil)
	if r := c.Probe(context.Background(), slow.URL); r.Up || r.Error == "" {
		t.Fatalf("expected timeout error, got %+v", r)
	}
}

func TestHistoryUptimeAndReady(t *testing.T) {
	var calls atomic.Int32
	// Up on odd calls, down on even calls.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1)%2 == 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	var observed atomic.Int32
	c := New([]string{srv.URL}, time.Second, 4, func(string, Result) { observed.Add(1) })
	if c.Ready() {
		t.Fatal("should not be ready before first round")
	}
	for i := 0; i < 6; i++ {
		c.RunOnce(context.Background())
	}
	if !c.Ready() {
		t.Fatal("should be ready after a round")
	}
	if observed.Load() != 6 {
		t.Fatalf("observer called %d times, want 6", observed.Load())
	}
	s := c.Snapshot(3)
	if len(s) != 1 {
		t.Fatalf("want 1 target, got %d", len(s))
	}
	got := s[0]
	if got.Checks != 4 { // history is capped at 4
		t.Fatalf("history not capped: %d", got.Checks)
	}
	if got.UptimeRatio != 0.5 {
		t.Fatalf("uptime = %v, want 0.5", got.UptimeRatio)
	}
	if len(got.Recent) != 3 {
		t.Fatalf("recent = %d, want 3", len(got.Recent))
	}
	if got.Up { // 6th call is even -> down
		t.Fatal("last check should be down")
	}
}
