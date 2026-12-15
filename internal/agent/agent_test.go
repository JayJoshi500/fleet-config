package agent

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"
)

const goodCfg = `{"capture_interval_s":30,"light_mode":"auto","upload_bandwidth_kbps":512,"night_mode":{"enabled":false}}`
const badCfg = `{"capture_interval_s":1,"light_mode":"auto","upload_bandwidth_kbps":512,"night_mode":{"enabled":false}}`

// fakeAPI is a controllable stand-in for the Config API.
type fakeAPI struct {
	mu      sync.Mutex
	version int
	body    string
	down    bool
	sawINM  string
}

func (f *fakeAPI) set(v int, body string) { f.mu.Lock(); f.version, f.body = v, body; f.mu.Unlock() }

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		http.Error(w, "boom", http.StatusServiceUnavailable)
		return
	}
	f.sawINM = r.Header.Get("If-None-Match")
	tag := `"` + strconv.Itoa(f.version) + `"`
	w.Header().Set("ETag", tag)
	w.Header().Set("X-Device-Name", "cam-01")
	if f.sawINM == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = io.WriteString(w, f.body)
}

func newAgent(t *testing.T, url, dir string) *Agent {
	t.Helper()
	return New(Config{APIURL: url, DeviceID: 1, StateDir: dir, PollInterval: 20 * time.Millisecond,
		BackoffMin: 5 * time.Millisecond, BackoffMax: 40 * time.Millisecond, MinGap: time.Millisecond},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestAppliesPersistsAndUsesConditionalRequests(t *testing.T) {
	api := &fakeAPI{}
	api.set(3, goodCfg)
	ts := httptest.NewServer(api)
	defer ts.Close()
	dir := t.TempDir()

	a := newAgent(t, ts.URL, dir)
	if out, err := a.fetchOnce(context.Background()); err != nil || out != applied {
		t.Fatalf("first fetch: %v %v", out, err)
	}
	if s := a.Applied(); s == nil || s.Version != 3 || s.DeviceName != "cam-01" {
		t.Fatalf("state: %+v", s)
	}
	if out, err := a.fetchOnce(context.Background()); err != nil || out != notModified {
		t.Fatalf("second fetch should be 304: %v %v", out, err)
	}
	api.mu.Lock()
	inm := api.sawINM
	api.mu.Unlock()
	if inm != `"3"` {
		t.Fatalf("expected If-None-Match \"3\", got %q", inm)
	}

	// A fresh process picks up the persisted config without any network.
	b := newAgent(t, "http://127.0.0.1:1", dir)
	if err := b.LoadState(); err != nil {
		t.Fatal(err)
	}
	if s := b.Applied(); s == nil || s.Version != 3 || !b.Ready() {
		t.Fatalf("offline start did not restore config: %+v", s)
	}
}

func TestNeverAppliesInvalidConfig(t *testing.T) {
	api := &fakeAPI{}
	api.set(1, goodCfg)
	ts := httptest.NewServer(api)
	defer ts.Close()
	a := newAgent(t, ts.URL, t.TempDir())
	if _, err := a.fetchOnce(context.Background()); err != nil {
		t.Fatal(err)
	}

	api.set(2, badCfg)
	out, err := a.fetchOnce(context.Background())
	if err != nil || out != rejected {
		t.Fatalf("want rejected, got %v %v", out, err)
	}
	if s := a.Applied(); s.Version != 1 {
		t.Fatalf("invalid config must not replace the last good one, have v%d", s.Version)
	}
	// The rejected version is remembered, so the next poll is a cheap 304.
	if out, _ := a.fetchOnce(context.Background()); out != notModified {
		t.Fatalf("want 304 for already-rejected version, got %v", out)
	}
}

func TestKeepsConfigWhenAPIFailsAndRecovers(t *testing.T) {
	api := &fakeAPI{}
	api.set(1, goodCfg)
	ts := httptest.NewServer(api)
	defer ts.Close()
	a := newAgent(t, ts.URL, t.TempDir())
	if _, err := a.fetchOnce(context.Background()); err != nil {
		t.Fatal(err)
	}

	api.mu.Lock()
	api.down = true
	api.mu.Unlock()
	if _, err := a.fetchOnce(context.Background()); err == nil {
		t.Fatal("expected an error while the API is down")
	}
	if a.Applied() == nil || a.Applied().Version != 1 {
		t.Fatal("agent forgot its config during an outage")
	}

	api.mu.Lock()
	api.down = false
	api.mu.Unlock()
	api.set(2, goodCfg)
	if out, err := a.fetchOnce(context.Background()); err != nil || out != applied {
		t.Fatalf("recovery: %v %v", out, err)
	}
}

func TestBackoffIsBoundedAndGrows(t *testing.T) {
	a := newAgent(t, "http://x", t.TempDir())
	for i := 0; i < 200; i++ {
		for n := 1; n <= 12; n++ {
			d := a.Backoff(n)
			if d <= 0 || d > a.cfg.BackoffMax {
				t.Fatalf("backoff(%d)=%v outside (0, %v]", n, d, a.cfg.BackoffMax)
			}
		}
		if d := a.Backoff(1); d > a.cfg.BackoffMin {
			t.Fatalf("first retry should not exceed BackoffMin, got %v", d)
		}
		if d := a.Backoff(12); d < a.cfg.BackoffMax/2 {
			t.Fatalf("late retry should be near the cap, got %v", d)
		}
	}
}

func TestRunStopsOnCancelAndDoesNotSpinWhenDown(t *testing.T) {
	var mu sync.Mutex
	hits := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer ts.Close()
	a := New(Config{APIURL: ts.URL, DeviceID: 1, StateDir: t.TempDir(), PollInterval: time.Second,
		BackoffMin: 50 * time.Millisecond, BackoffMax: 200 * time.Millisecond},
		slog.New(slog.NewTextHandler(io.Discard, nil)))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	time.Sleep(500 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}
	mu.Lock()
	defer mu.Unlock()
	if hits > 15 { // 500ms at >=25ms per attempt would be 20+ if it were spinning
		t.Fatalf("agent is hammering a failing API: %d requests in 500ms", hits)
	}
}

func TestDeviceIDFromHostname(t *testing.T) {
	for host, want := range map[string]int64{"agent-0": 1, "agent-2": 3, "fleet-agent-10": 11} {
		if got, err := DeviceIDFromHostname(host); err != nil || got != want {
			t.Errorf("%s: got %d, %v; want %d", host, got, err, want)
		}
	}
	for _, bad := range []string{"agent", "agent-x", ""} {
		if _, err := DeviceIDFromHostname(bad); err == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
}
