package evdb

// Edge cases and error paths (@issue-9: 100% coverage).

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseIndexEdgeCases(t *testing.T) {
	page := `<div class="list-item" data-jplist-item>no link</div>` +
		`<div class="list-item" data-jplist-item><a href="/car/99999999999999999999/Too-Big">x</a></div>` +
		`<div class="list-item" data-jplist-item><a href="/car/5/Some-Car">x</a></div>` +
		`<div class="list-item" data-jplist-item><a href="/car/5/Some-Car">dup</a></div>`
	idx := ParseIndex(page)
	if len(idx) != 1 || idx[0].ID != 5 || idx[0].Title != "Some Car" || idx[0].Period != "" {
		t.Fatalf("index = %+v", idx)
	}
	if periodFrom("Coming soon") != "" {
		t.Error("periodFrom without years")
	}
}

func TestParseSpecsSparsePage(t *testing.T) {
	page := `<title>Weird title</title><section id="main-data">` +
		`<h2>Real Range</h2><table><tr><td>Combined - Cold Weather</td><td>300 km</td></tr></table>` +
		`<h2>Battery</h2><table><tr><td>Useable Capacity</td><td>unknown</td></tr></table>` +
		`<h2>Miscellaneous</h2><table><tr><td>Heat pump (HP)</td><td>Varies</td></tr>` +
		`<tr><td>Car Body</td><td>No Data</td></tr></table></section>`
	s, err := ParseSpecs(page, 7, "w")
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "Weird title" || s.ModelYear != "" || s.CarBody != "" || s.DCChargeTime != "" {
		t.Errorf("sparse = %+v", s)
	}
	if s.BatteryUseableKWh != nil || s.HeatPump != nil || s.WLTPRangeKm != nil {
		t.Errorf("want nil for unparsable values: %v %v %v", s.BatteryUseableKWh, s.HeatPump, s.WLTPRangeKm)
	}
	eqInt(t, "combined cold", s.RealRangeCombinedColdKm, 300)

	noCore := `<section id="main-data"><h2>Miscellaneous</h2><table><tr><td>Seats</td><td>5</td></tr></table></section>`
	if _, err := ParseSpecs(noCore, 1, "x"); !errors.Is(err, ErrNotACarPage) {
		t.Errorf("err = %v", err)
	}
}

func TestSearchMatchKinds(t *testing.T) {
	idx := ParseIndex(read(t, "index_sample.html"))
	for _, q := range []string{"ioni", "oniq", "hyundaj ioniq"} {
		if h := Search(idx, q, 0); len(h) == 0 || len(h) > 10 {
			t.Errorf("Search(%q) = %d hits", q, len(h))
		}
	}
}

func TestNewClientDefaultsAndErrors(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	c, err := NewClient(Config{})
	if err != nil {
		t.Fatal(err)
	}
	if c.cfg.CacheDir != filepath.Join(home, ".cache", "evdb-mcp") || c.cfg.HTTP == nil || c.base != BaseURL || c.wayback != WaybackBase {
		t.Errorf("defaults = %+v", c.cfg)
	}
	t.Setenv("HOME", "")
	if _, err := NewClient(Config{}); err == nil {
		t.Error("want error without a home directory")
	}
	file := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(file, nil, 0o600)
	if _, err := NewClient(Config{CacheDir: filepath.Join(file, "sub")}); err == nil {
		t.Error("want error for an unusable cache dir")
	}
}

func TestSleepCtxCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepCtx(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

func okHandler(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }

func TestFetchErrorPaths(t *testing.T) {
	ctx := context.Background()
	errSleep := errors.New("no sleep")

	c, _ := newTestClient(t, okHandler)
	c.cfg.Offline = true
	if _, err := c.fetch(ctx, c.base+"/"); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Errorf("offline: %v", err)
	}

	c, _ = newTestClient(t, okHandler)
	_ = os.RemoveAll(c.cfg.CacheDir)
	if _, err := c.fetch(ctx, c.base+"/"); err == nil {
		t.Error("want lock file error")
	}

	c, _ = newTestClient(t, okHandler)
	flock = func(int, int) error { return errors.New("flock failed") }
	_, err := c.fetch(ctx, c.base+"/")
	flock = defaultFlock
	if err == nil || !strings.Contains(err.Error(), "flock failed") {
		t.Errorf("flock: %v", err)
	}

	c, _ = newTestClient(t, okHandler)
	c.sleep = func(context.Context, time.Duration) error { return errSleep }
	if _, err := c.fetch(ctx, c.base+"/"); !errors.Is(err, errSleep) {
		t.Errorf("throttle sleep: %v", err)
	}

	c, _ = newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) })
	c.sleep = func(_ context.Context, d time.Duration) error {
		if d >= c.cfg.BackoffBase {
			return errSleep
		}
		return nil
	}
	if _, err := c.fetch(ctx, c.base+"/"); !errors.Is(err, errSleep) {
		t.Errorf("backoff sleep: %v", err)
	}

	c, _ = newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	if _, err := c.fetch(ctx, c.base+"/"); err == nil || !strings.Contains(err.Error(), "unexpected HTTP 500") {
		t.Errorf("500: %v", err)
	}

	c, _ = newTestClient(t, okHandler)
	c.base = "http://bad host"
	if _, err := c.fetch(ctx, c.base+"/"); err == nil {
		t.Error("want request error for a bad URL")
	}

	c, _ = newTestClient(t, okHandler)
	c.base = closedURL(t)
	if _, err := c.fetch(ctx, c.base+"/"); err == nil {
		t.Error("want transport error")
	}
}

// closedURL returns the URL of a server that is no longer listening.
func closedURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(okHandler))
	srv.Close()
	return srv.URL
}

var defaultFlock = flock

func TestIndexErrorPaths(t *testing.T) {
	ctx := context.Background()
	blocked := func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/web/") {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusTooManyRequests)
	}

	c, _ := newTestClient(t, blocked)
	if _, err := c.Index(ctx); err == nil || !strings.Contains(err.Error(), "Wayback fallback failed too") {
		t.Errorf("both fail: %v", err)
	}
	c.cfg.NoWayback = true
	if _, err := c.Index(ctx); err == nil || strings.Contains(err.Error(), "Wayback") {
		t.Errorf("no wayback: %v", err)
	}
	if _, err := c.Specs(ctx, "1718", false); err == nil || !strings.Contains(err.Error(), "need the model index") {
		t.Errorf("id-only specs: %v", err)
	}

	c, _ = newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html></html>")) })
	if _, err := c.Index(ctx); err == nil || !strings.Contains(err.Error(), "contains no models") {
		t.Errorf("empty index: %v", err)
	}

	// A cached Wayback index is used and reported.
	c, _ = newTestClient(t, blocked)
	path := filepath.Join(c.cfg.CacheDir, "index.html")
	_ = os.WriteFile(path, []byte(read(t, "index_sample.html")), 0o600)
	_ = os.WriteFile(path+".meta.json", []byte(`{"source":"wayback","snapshot":"20260101000000"}`), 0o600)
	if idx, err := c.Index(ctx); err != nil || len(idx) == 0 {
		t.Fatalf("cached wayback index: %v", err)
	}
	if m := c.IndexSource(); m.Source != "wayback" || m.Snapshot != "20260101000000" {
		t.Errorf("index source = %+v", m)
	}
}

func TestWaybackIndexPaths(t *testing.T) {
	ctx := context.Background()
	idx := read(t, "index_sample.html")
	handler := func(body string, redirect bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			switch {
			case !strings.HasPrefix(r.URL.Path, "/web/"):
				w.WriteHeader(http.StatusTooManyRequests)
			case redirect && strings.HasPrefix(r.URL.Path, "/web/2id_/"):
				http.Redirect(w, r, "/web/20260202020202id_/index", http.StatusFound)
			default:
				_, _ = w.Write([]byte(body))
			}
		}
	}
	c, _ := newTestClient(t, handler(idx, true))
	if _, err := c.Index(ctx); err != nil {
		t.Fatal(err)
	}
	if m := c.IndexSource(); m.Source != "wayback" || m.Snapshot != "20260202020202" {
		t.Errorf("source = %+v", m)
	}

	c, _ = newTestClient(t, handler("<html></html>", false))
	if _, err := c.Index(ctx); err == nil || !strings.Contains(err.Error(), "contains no models") {
		t.Errorf("empty wayback index: %v", err)
	}

	c, _ = newTestClient(t, handler(idx, false))
	_ = os.Mkdir(filepath.Join(c.cfg.CacheDir, "index.html.tmp"), 0o700)
	if _, err := c.Index(ctx); err == nil {
		t.Error("want write error")
	}
}

func TestWaybackCarPaths(t *testing.T) {
	ctx := context.Background()
	body := "<html>junk</html>"
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/web/") {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if strings.Contains(r.URL.Path, "/car/404/") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	})
	if _, err := c.Specs(ctx, "404/X", false); err == nil || !strings.Contains(err.Error(), "Wayback fallback failed too") {
		t.Errorf("wayback 404: %v", err)
	}
	if _, _, err := c.waybackCar(ctx, 3, "Y"); err == nil || !errors.Is(err, ErrNotACarPage) {
		t.Errorf("junk copy: %v", err)
	}
	body = read(t, "car_1106.html")
	_ = os.RemoveAll(filepath.Join(c.cfg.CacheDir, "car"))
	if _, _, err := c.waybackCar(ctx, 3, "Y"); err == nil {
		t.Error("want write error")
	}
}

func TestWaybackGetPaths(t *testing.T) {
	ctx := context.Background()
	errSleep := errors.New("no sleep")

	c, _ := newTestClient(t, okHandler)
	_ = os.RemoveAll(c.cfg.CacheDir)
	if _, _, err := c.waybackGet(ctx, c.wayback+"/x"); err == nil {
		t.Error("want lock error")
	}

	c, _ = newTestClient(t, okHandler)
	c.sleep = func(context.Context, time.Duration) error { return errSleep }
	if _, _, err := c.waybackGet(ctx, c.wayback+"/x"); !errors.Is(err, errSleep) {
		t.Errorf("throttle: %v", err)
	}

	c, _ = newTestClient(t, okHandler)
	if _, _, err := c.waybackGet(ctx, "http://bad host/x"); err == nil {
		t.Error("want request error")
	}

	c, sleeps := newTestClient(t, okHandler)
	if _, _, err := c.waybackGet(ctx, closedURL(t)+"/x"); err == nil || !strings.Contains(err.Error(), "wayback:") {
		t.Errorf("transport: %v", err)
	}
	if len(*sleeps) < 5 { // 3 throttle waits + 2 retry waits
		t.Errorf("sleeps = %v", *sleeps)
	}

	c, _ = newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("short"))
		w.(http.Flusher).Flush() // headers out, then cut the body short
		panic(http.ErrAbortHandler)
	})
	if _, _, err := c.waybackGet(ctx, c.wayback+"/x"); err == nil {
		t.Error("want read error")
	}

	c, _ = newTestClient(t, http.NotFound)
	if _, _, err := c.waybackGet(ctx, c.wayback+"/x"); !errors.Is(err, errNotFound) {
		t.Errorf("404: %v", err)
	}

	c, _ = newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) })
	if _, _, err := c.waybackGet(ctx, c.wayback+"/x"); err == nil || !strings.Contains(err.Error(), "HTTP 429") {
		t.Errorf("429 exhausted: %v", err)
	}
	c.sleep = func(_ context.Context, d time.Duration) error {
		if d >= c.cfg.BackoffBase {
			return errSleep
		}
		return nil
	}
	if _, _, err := c.waybackGet(ctx, c.wayback+"/x"); !errors.Is(err, errSleep) {
		t.Errorf("429 backoff sleep: %v", err)
	}
}

func TestGunzipTruncated(t *testing.T) {
	z := gz(t, strings.Repeat("evdb ", 200))
	cut := z[:len(z)-12]
	if b := gunzipMaybe(cut); len(b) != len(cut) {
		t.Error("truncated gzip should be returned as-is")
	}
}

func TestWriteAtomicError(t *testing.T) {
	dir := t.TempDir()
	_ = os.Mkdir(filepath.Join(dir, "f.tmp"), 0o700)
	if err := writeAtomic(filepath.Join(dir, "f"), []byte("x")); err == nil {
		t.Error("want error")
	}
}
