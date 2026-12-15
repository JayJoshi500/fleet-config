package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/example/fleet-config/internal/store"
)

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	s := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "")
	ts := httptest.NewServer(s.Handler())
	// Cleanups run last-in-first-out: release long-pollers, stop server, close DB.
	t.Cleanup(func() { st.Close() })
	t.Cleanup(ts.Close)
	t.Cleanup(s.Close)
	return ts
}

func do(t *testing.T, method, url string, body any, hdr map[string]string) (int, http.Header, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		req.Header.Set("X-User", "tester")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, b
}

func cfg(interval int) map[string]any {
	return map[string]any{
		"capture_interval_s":    interval,
		"light_mode":            "auto",
		"upload_bandwidth_kbps": 512,
		"night_mode":            map[string]any{"enabled": true, "start": "22:00", "end": "05:00"},
	}
}

type idResp struct {
	ID int64 `json:"id"`
}

func setup(t *testing.T, ts *httptest.Server) (deviceURL string) {
	t.Helper()
	code, _, b := do(t, "POST", ts.URL+"/api/sites", map[string]any{"name": "Rig 1", "timezone": "Europe/Oslo"}, nil)
	if code != 201 {
		t.Fatalf("create site: %d %s", code, b)
	}
	var site idResp
	json.Unmarshal(b, &site)
	code, _, b = do(t, "POST", ts.URL+"/api/sites/"+strconv.FormatInt(site.ID, 10)+"/devices",
		map[string]any{"name": "cam-01", "type": "camera", "config": cfg(30)}, nil)
	if code != 201 {
		t.Fatalf("create device: %d %s", code, b)
	}
	var dev idResp
	json.Unmarshal(b, &dev)
	return ts.URL + "/api/devices/" + strconv.FormatInt(dev.ID, 10)
}

func TestCRUDValidationAndStatusCodes(t *testing.T) {
	ts := newTestServer(t)

	if code, _, _ := do(t, "POST", ts.URL+"/api/sites", map[string]any{"name": "x", "timezone": "Europe/Oslo"}, map[string]string{"X-User": ""}); code != 400 {
		t.Errorf("missing author: want 400, got %d", code)
	}
	if code, _, b := do(t, "POST", ts.URL+"/api/sites", map[string]any{"name": "", "timezone": "Mars/Base"}, nil); code != 422 {
		t.Errorf("bad site: want 422, got %d %s", code, b)
	}
	if code, _, _ := do(t, "GET", ts.URL+"/api/sites/999", nil, nil); code != 404 {
		t.Errorf("missing site: want 404, got %d", code)
	}
	if code, _, _ := do(t, "GET", ts.URL+"/api/sites/abc", nil, nil); code != 400 {
		t.Errorf("bad id: want 400, got %d", code)
	}
	devURL := setup(t, ts)

	code, _, _ := do(t, "POST", ts.URL+"/api/sites", map[string]any{"name": "Rig 1", "timezone": "Europe/Oslo"}, nil)
	if code != 409 {
		t.Errorf("duplicate site: want 409, got %d", code)
	}
	if code, _, b := do(t, "DELETE", ts.URL+"/api/sites/1", nil, nil); code != 409 {
		t.Errorf("delete site with devices: want 409, got %d %s", code, b)
	}
	if code, _, _ := do(t, "DELETE", devURL, nil, nil); code != 204 {
		t.Errorf("delete device: want 204, got %d", code)
	}
	if code, _, _ := do(t, "DELETE", ts.URL+"/api/sites/1", nil, nil); code != 204 {
		t.Errorf("delete empty site: want 204, got %d", code)
	}
}

func TestConfigLifecycle(t *testing.T) {
	ts := newTestServer(t)
	dev := setup(t, ts)

	// Agent read path: 200 with ETag, then 304 when unchanged.
	code, hdr, body := do(t, "GET", dev+"/config", nil, nil)
	if code != 200 || hdr.Get("ETag") != `"1"` {
		t.Fatalf("get config: %d etag=%q", code, hdr.Get("ETag"))
	}
	if code, _, _ := do(t, "GET", dev+"/config", nil, map[string]string{"If-None-Match": `"1"`}); code != 304 {
		t.Fatalf("conditional get: want 304, got %d", code)
	}
	_ = body

	// Update based on v1 -> v2.
	code, _, b := do(t, "PUT", dev+"/config", map[string]any{"base_version": 1, "config": cfg(60), "message": "slower"}, nil)
	if code != 200 {
		t.Fatalf("update: %d %s", code, b)
	}
	// Old ETag now yields the new config.
	if code, hdr, _ := do(t, "GET", dev+"/config", nil, map[string]string{"If-None-Match": `"1"`}); code != 200 || hdr.Get("ETag") != `"2"` {
		t.Fatalf("after update: %d etag=%q", code, hdr.Get("ETag"))
	}

	// Stale write (still based on v1) -> 409 carrying the current version.
	code, _, b = do(t, "PUT", dev+"/config", map[string]any{"config": cfg(90)}, map[string]string{"If-Match": `"1"`})
	if code != 409 {
		t.Fatalf("stale write: want 409, got %d %s", code, b)
	}
	var conflict struct {
		Error   struct{ Code string }
		Current struct{ Version int }
	}
	json.Unmarshal(b, &conflict)
	if conflict.Error.Code != "version_conflict" || conflict.Current.Version != 2 {
		t.Fatalf("conflict body: %s", b)
	}

	// Missing base version -> 428.
	if code, _, _ := do(t, "PUT", dev+"/config", map[string]any{"config": cfg(90)}, nil); code != 428 {
		t.Fatalf("no base version: want 428, got %d", code)
	}

	// Validation: error names the field; nothing is stored.
	code, _, b = do(t, "PUT", dev+"/config", map[string]any{"base_version": 2, "config": cfg(2)}, nil)
	if code != 422 || !bytes.Contains(b, []byte(`"field":"capture_interval_s"`)) {
		t.Fatalf("invalid config: %d %s", code, b)
	}
	if code, hdr, _ := do(t, "GET", dev+"/config", nil, nil); code != 200 || hdr.Get("ETag") != `"2"` {
		t.Fatalf("invalid write must not create a version: %d %q", code, hdr.Get("ETag"))
	}

	// Rollback to v1 creates v3 with v1's content; history stays append-only.
	code, _, b = do(t, "POST", dev+"/rollback", map[string]any{"to_version": 1, "base_version": 2}, nil)
	if code != 200 {
		t.Fatalf("rollback: %d %s", code, b)
	}
	var rb struct {
		Version    int
		RollbackOf *int `json:"rollback_of"`
		Config     map[string]any
	}
	json.Unmarshal(b, &rb)
	if rb.Version != 3 || rb.RollbackOf == nil || *rb.RollbackOf != 1 || rb.Config["capture_interval_s"].(float64) != 30 {
		t.Fatalf("rollback result: %s", b)
	}

	// History newest first, paginated.
	code, _, b = do(t, "GET", dev+"/versions?limit=2", nil, nil)
	var page struct {
		Items      []struct{ Version int }
		NextBefore *int `json:"next_before"`
	}
	json.Unmarshal(b, &page)
	if code != 200 || len(page.Items) != 2 || page.Items[0].Version != 3 || page.Items[1].Version != 2 || page.NextBefore == nil || *page.NextBefore != 2 {
		t.Fatalf("page 1: %d %s", code, b)
	}
	_, _, b = do(t, "GET", dev+"/versions?limit=2&before=2", nil, nil)
	page.Items, page.NextBefore = nil, nil
	json.Unmarshal(b, &page)
	if len(page.Items) != 1 || page.Items[0].Version != 1 || page.NextBefore != nil {
		t.Fatalf("page 2: %s", b)
	}
	if code, _, _ := do(t, "GET", dev+"/versions/99", nil, nil); code != 404 {
		t.Fatalf("missing version: want 404, got %d", code)
	}
}

func TestNoLostUpdatesUnderConcurrency(t *testing.T) {
	ts := newTestServer(t)
	dev := setup(t, ts)

	const n = 10
	var wg sync.WaitGroup
	codes := make(chan int, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			code, _, _ := do(t, "PUT", dev+"/config", map[string]any{"base_version": 1, "config": cfg(10 + i)}, nil)
			codes <- code
		}(i)
	}
	wg.Wait()
	close(codes)
	ok, conflict := 0, 0
	for c := range codes {
		switch c {
		case 200:
			ok++
		case 409:
			conflict++
		default:
			t.Errorf("unexpected status %d", c)
		}
	}
	if ok != 1 || conflict != n-1 {
		t.Fatalf("want exactly 1 success and %d conflicts, got %d and %d", n-1, ok, conflict)
	}
}

func TestLongPollWakesOnChange(t *testing.T) {
	ts := newTestServer(t)
	dev := setup(t, ts)

	type result struct {
		code int
		etag string
		took time.Duration
	}
	res := make(chan result, 1)
	go func() {
		start := time.Now()
		code, hdr, _ := do(t, "GET", dev+"/config?wait=10", nil, map[string]string{"If-None-Match": `"1"`})
		res <- result{code, hdr.Get("ETag"), time.Since(start)}
	}()
	time.Sleep(200 * time.Millisecond)
	if code, _, b := do(t, "PUT", dev+"/config", map[string]any{"base_version": 1, "config": cfg(45)}, nil); code != 200 {
		t.Fatalf("update: %d %s", code, b)
	}
	select {
	case r := <-res:
		if r.code != 200 || r.etag != `"2"` || r.took > 3*time.Second {
			t.Fatalf("long poll: %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("long poll did not wake up")
	}
}

func TestHealthAndReady(t *testing.T) {
	ts := newTestServer(t)
	for _, p := range []string{"/healthz", "/readyz"} {
		if code, _, _ := do(t, "GET", ts.URL+p, nil, nil); code != 200 {
			t.Errorf("%s: want 200, got %d", p, code)
		}
	}
}
