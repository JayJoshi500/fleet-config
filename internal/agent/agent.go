// Package agent implements the device simulator: it polls the Config API with
// conditional requests, applies only valid configs, persists the last applied
// config to disk, and survives API outages with jittered exponential backoff.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/example/fleet-config/internal/validate"
)

type Config struct {
	APIURL       string
	DeviceID     int64
	StateDir     string
	Token        string
	PollInterval time.Duration // delay between polls when nothing is happening
	Wait         time.Duration // long-poll hold time; 0 disables long polling
	BackoffMin   time.Duration
	BackoffMax   time.Duration
	MinGap       time.Duration // floor between requests after a success (anti hot-loop)
	HTTPTimeout  time.Duration // on top of Wait
}

// State is what the "device" has applied; it is the file on disk.
type State struct {
	DeviceID   int64           `json:"device_id"`
	DeviceName string          `json:"device_name"`
	Version    int             `json:"version"`
	Config     json.RawMessage `json:"config"`
	AppliedAt  string          `json:"applied_at"`
}

type outcome int

const (
	notModified outcome = iota
	applied
	rejected
)

type Agent struct {
	cfg    Config
	log    *slog.Logger
	client *http.Client

	mu       sync.RWMutex
	state    *State
	seenETag string // last etag we have looked at (applied OR rejected)

	lastTick atomic.Int64 // unix nanos of the last loop iteration, for liveness
}

func New(cfg Config, log *slog.Logger) *Agent {
	if cfg.MinGap <= 0 {
		cfg.MinGap = time.Second
	}
	if cfg.HTTPTimeout <= 0 {
		cfg.HTTPTimeout = 15 * time.Second
	}
	if cfg.BackoffMin <= 0 {
		cfg.BackoffMin = time.Second
	}
	if cfg.BackoffMax < cfg.BackoffMin {
		cfg.BackoffMax = 60 * time.Second
	}
	a := &Agent{cfg: cfg, log: log, client: &http.Client{Timeout: cfg.Wait + cfg.HTTPTimeout}}
	a.lastTick.Store(time.Now().UnixNano())
	return a
}

// DeviceIDFromHostname maps a StatefulSet pod name (agent-0, agent-1, ...) to a
// device id (1, 2, ...), so identical replicas each simulate a different device.
func DeviceIDFromHostname(host string) (int64, error) {
	i := strings.LastIndex(host, "-")
	if i < 0 {
		return 0, fmt.Errorf("hostname %q has no -<ordinal> suffix", host)
	}
	ord, err := strconv.Atoi(host[i+1:])
	if err != nil || ord < 0 {
		return 0, fmt.Errorf("hostname %q has no numeric ordinal suffix", host)
	}
	return int64(ord) + 1, nil
}

func etagFor(version int) string { return `"` + strconv.Itoa(version) + `"` }

func (a *Agent) statePath() string { return filepath.Join(a.cfg.StateDir, "applied.json") }

// LoadState restores the last applied config from disk. It works with the API
// down. A corrupt or invalid file is ignored (with a log line), never applied.
func (a *Agent) LoadState() error {
	b, err := os.ReadFile(a.statePath())
	if errors.Is(err, os.ErrNotExist) {
		a.log.Info("no local config yet", "device_id", a.cfg.DeviceID)
		return nil
	}
	if err != nil {
		return err
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		a.log.Warn("ignoring unreadable local state", "err", err)
		return nil
	}
	if st.DeviceID != a.cfg.DeviceID {
		a.log.Warn("ignoring local state for a different device", "state_device_id", st.DeviceID, "device_id", a.cfg.DeviceID)
		return nil
	}
	if _, errs := validate.Validate(st.Config); len(errs) > 0 || st.Version < 1 {
		a.log.Warn("ignoring invalid local config", "errors", errs)
		return nil
	}
	a.mu.Lock()
	a.state = &st
	a.seenETag = etagFor(st.Version)
	a.mu.Unlock()
	a.log.Info("loaded local config", "device", a.label(), "version", st.Version)
	return nil
}

// Applied returns a copy of the current applied state (nil if none).
func (a *Agent) Applied() *State {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.state == nil {
		return nil
	}
	c := *a.state
	return &c
}

func (a *Agent) label() string {
	if s := a.Applied(); s != nil && s.DeviceName != "" {
		return s.DeviceName
	}
	return "device-" + strconv.FormatInt(a.cfg.DeviceID, 10)
}

// Ready: has a config to run with. Alive: the loop is still turning.
func (a *Agent) Ready() bool { return a.Applied() != nil }

func (a *Agent) Alive() bool {
	limit := 2*(a.cfg.Wait+a.cfg.HTTPTimeout+maxDur(a.cfg.PollInterval, a.cfg.BackoffMax)) + 30*time.Second
	return time.Since(time.Unix(0, a.lastTick.Load())) < limit
}

func maxDur(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

// Run loops until ctx is cancelled. It never returns an error for network
// problems; those are logged and retried with backoff.
func (a *Agent) Run(ctx context.Context) {
	failures := 0
	for ctx.Err() == nil {
		a.lastTick.Store(time.Now().UnixNano())
		start := time.Now()
		out, err := a.fetchOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		var delay time.Duration
		if err != nil {
			failures++
			delay = a.Backoff(failures)
			a.log.Warn("fetch failed; keeping last good config",
				"device", a.label(), "version", a.appliedVersion(), "err", err, "failures", failures, "retry_in", delay.Round(time.Millisecond))
		} else {
			if failures > 0 {
				a.log.Info("api reachable again", "device", a.label(), "after_failures", failures)
			}
			failures = 0
			longPollWorked := a.cfg.Wait > 0 && (out == applied || (out == notModified && time.Since(start) >= time.Second))
			if longPollWorked {
				delay = a.cfg.MinGap
			} else {
				delay = a.cfg.PollInterval
			}
			delay = jitter(delay, 0.1)
		}
		if !sleep(ctx, delay) {
			return
		}
	}
}

func (a *Agent) appliedVersion() int {
	if s := a.Applied(); s != nil {
		return s.Version
	}
	return 0
}

// Backoff returns the delay before retry number n (1-based): exponential from
// BackoffMin up to BackoffMax, with "equal jitter" (half fixed, half random) so
// a fleet of agents does not stampede a recovering API.
func (a *Agent) Backoff(n int) time.Duration {
	d := a.cfg.BackoffMin
	for i := 1; i < n && d < a.cfg.BackoffMax; i++ {
		d *= 2
	}
	if d > a.cfg.BackoffMax {
		d = a.cfg.BackoffMax
	}
	half := d / 2
	if half <= 0 {
		return d
	}
	return half + time.Duration(rand.Int64N(int64(half)+1))
}

func jitter(d time.Duration, frac float64) time.Duration {
	if d <= 0 {
		return d
	}
	spread := float64(d) * frac
	return d + time.Duration((rand.Float64()*2-1)*spread)
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (a *Agent) fetchOnce(ctx context.Context) (outcome, error) {
	u := fmt.Sprintf("%s/api/devices/%d/config", strings.TrimRight(a.cfg.APIURL, "/"), a.cfg.DeviceID)
	a.mu.RLock()
	seen := a.seenETag
	a.mu.RUnlock()
	if seen != "" && a.cfg.Wait > 0 {
		u += "?wait=" + strconv.Itoa(int(a.cfg.Wait.Seconds()))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, err
	}
	if seen != "" {
		req.Header.Set("If-None-Match", seen)
	}
	if a.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+a.cfg.Token)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusNotModified:
		_, _ = io.Copy(io.Discard, resp.Body)
		return notModified, nil
	case http.StatusOK:
	default:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return 0, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, err
	}
	tag := resp.Header.Get("ETag")
	version, err := strconv.Atoi(strings.Trim(strings.TrimPrefix(tag, "W/"), `"`))
	if err != nil || version < 1 {
		return 0, fmt.Errorf("response has no usable ETag (%q)", tag)
	}
	name := "device-" + strconv.FormatInt(a.cfg.DeviceID, 10)
	if h := resp.Header.Get("X-Device-Name"); h != "" {
		if n, err := url.PathUnescape(h); err == nil {
			name = n
		}
	}

	// Never apply a config that fails validation, whatever the server says.
	canon, errs := validate.Validate(body)
	if len(errs) > 0 {
		a.log.Error("rejected invalid config; keeping last good config",
			"device", name, "version", version, "kept_version", a.appliedVersion(), "errors", errs)
		a.mu.Lock()
		a.seenETag = tag // don't re-download the same bad version on every poll
		a.mu.Unlock()
		return rejected, nil
	}

	st := State{DeviceID: a.cfg.DeviceID, DeviceName: name, Version: version, Config: canon,
		AppliedAt: time.Now().UTC().Format(time.RFC3339)}
	if err := a.persist(st); err != nil {
		return 0, fmt.Errorf("write local config: %w", err) // retried; etag not updated
	}
	a.mu.Lock()
	a.state = &st
	a.seenETag = tag
	a.mu.Unlock()
	a.log.Info("applied", "device", name, "version", version)
	return applied, nil
}

// persist writes the state atomically (temp file + fsync + rename) so a crash
// mid-write can never leave a half-written config behind.
func (a *Agent) persist(st State) error {
	if err := os.MkdirAll(a.cfg.StateDir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(a.cfg.StateDir, ".applied-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), a.statePath())
}

// HealthHandler serves /healthz (liveness) and /readyz (has a config).
func (a *Agent) HealthHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if !a.Alive() {
			http.Error(w, "loop stalled", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "ok\n")
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		if !a.Ready() {
			http.Error(w, "no config applied yet", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "ok\n")
	})
	return mux
}
