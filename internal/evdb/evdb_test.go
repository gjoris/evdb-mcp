package evdb

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func eqInt(t *testing.T, field string, got *int, want int) {
	t.Helper()
	if got == nil || *got != want {
		t.Errorf("%s = %v, want %d", field, deref(got), want)
	}
}

func deref(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestParseSpecsIoniq6(t *testing.T) {
	s, err := ParseSpecs(read(t, "car_1718.html"), 1718, "Hyundai-IONIQ-6-Long-Range-2WD")
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "Hyundai IONIQ 6 Long Range 2WD" || s.ModelYear != "MY23-25" || s.Period != "2022-2026" {
		t.Errorf("title parts = %q %q %q", s.Name, s.ModelYear, s.Period)
	}
	eqInt(t, "wltp", s.WLTPRangeKm, 614)
	eqInt(t, "combined cold", s.RealRangeCombinedColdKm, 410)
	eqInt(t, "highway cold", s.RealRangeHighwayColdKm, 355)
	eqInt(t, "city mild", s.RealRangeCityMildKm, 715)
	eqInt(t, "braked", s.TowingBrakedKg, 1500)
	eqInt(t, "unbraked", s.TowingUnbrakedKg, 750)
	eqInt(t, "cargo", s.CargoVolumeL, 401)
	if s.CargoVolumeMaxL != nil {
		t.Errorf("cargo max should be null for No Data, got %d", *s.CargoVolumeMaxL)
	}
	if s.BatteryUseableKWh == nil || *s.BatteryUseableKWh != 74.0 {
		t.Errorf("useable = %v", s.BatteryUseableKWh)
	}
	if s.HeatPump == nil || !*s.HeatPump || s.HeatPumpStandard != "Varies by country" {
		t.Errorf("heat pump = %v %q", s.HeatPump, s.HeatPumpStandard)
	}
	if s.TowHitchPossible == nil || !*s.TowHitchPossible {
		t.Error("tow hitch should be possible")
	}
	if s.DCChargePort != "CCS" || s.DCChargePowerMaxKW == nil || *s.DCChargePowerMaxKW != 233 || s.DCChargeTime != "17 min" {
		t.Errorf("dc = %q %v %q", s.DCChargePort, s.DCChargePowerMaxKW, s.DCChargeTime)
	}
	if s.ACChargePowerKW == nil || *s.ACChargePowerKW != 11 {
		t.Errorf("ac = %v", s.ACChargePowerKW)
	}
	if s.CarBody != "Sedan" || s.Segment != "D - Large" || !strings.HasPrefix(s.WLTPLabel, "WLTP Ratings") {
		t.Errorf("body/segment/wltp label = %q %q %q", s.CarBody, s.Segment, s.WLTPLabel)
	}
	if !s.NoLongerForSale || s.Successor == nil || s.Successor.ID != 3439 {
		t.Errorf("no longer for sale = %v, successor = %+v", s.NoLongerForSale, s.Successor)
	}
}

func TestParseSpecsLeaf(t *testing.T) {
	s, err := ParseSpecs(read(t, "car_1106.html"), 1106, "Nissan-LEAF-40-kWh")
	if err != nil {
		t.Fatal(err)
	}
	eqInt(t, "combined cold", s.RealRangeCombinedColdKm, 200)
	eqInt(t, "wltp", s.WLTPRangeKm, 270)
	eqInt(t, "braked", s.TowingBrakedKg, 0)
	if s.TowHitchPossible == nil || *s.TowHitchPossible {
		t.Error("Leaf has no tow hitch")
	}
	if s.ACChargePowerKW == nil || *s.ACChargePowerKW != 3.6 || s.DCChargePort != "CHAdeMO" {
		t.Errorf("charging = %v %q", s.ACChargePowerKW, s.DCChargePort)
	}
	if s.ModelYear != "MY18-22" || s.Period != "2018-2022" {
		t.Errorf("my/period = %q %q", s.ModelYear, s.Period)
	}
}

func TestParseSpecsRejectsBlockPage(t *testing.T) {
	page := `<title>EV Database: Error</title> Request blocked, please quote BLOCK-1234567890`
	if _, err := ParseSpecs(page, 1, "x"); !errors.Is(err, ErrNotACarPage) {
		t.Fatalf("err = %v", err)
	}
	if BlockCode(page) != "BLOCK-1234567890" {
		t.Fatal("block code not found")
	}
}

func TestIndexAndSearch(t *testing.T) {
	idx := ParseIndex(read(t, "index_sample.html"))
	if len(idx) < 5 {
		t.Fatalf("only %d entries", len(idx))
	}
	var leaf IndexEntry
	for _, e := range idx {
		if e.ID == 1106 {
			leaf = e
		}
	}
	if leaf.Slug != "Nissan-LEAF-40-kWh" || leaf.ModelYear != "MY18-22" || leaf.Period != "2018-2022" || leaf.Status != "archive" {
		t.Errorf("leaf entry = %+v", leaf)
	}
	hits := Search(idx, "EX30 extended range", 5)
	if len(hits) == 0 || hits[0].ID != 1910 {
		t.Fatalf("EX30 ER hits = %+v", hits)
	}
	if h := Search(idx, "ioniq 6 long range 2wd", 3); len(h) == 0 || h[0].ID != 1718 {
		t.Errorf("ioniq hits = %+v", h)
	}
	if h := Search(idx, "nissan leaf 40 MY18", 3); len(h) == 0 || h[0].ID != 1106 {
		t.Errorf("leaf hits = %+v", h)
	}
	if h := Search(idx, "", 3); h != nil {
		t.Error("empty query should give nil")
	}
}

func TestParseRef(t *testing.T) {
	for in, want := range map[string]int{
		"1718": 1718, "1718/Hyundai-IONIQ-6-Long-Range-2WD": 1718,
		"https://ev-database.org/car/1718/Hyundai-IONIQ-6-Long-Range-2WD": 1718,
		"/car/1106/Nissan-LEAF-40-kWh":                                    1106,
	} {
		if id, _, err := ParseRef(in); err != nil || id != want {
			t.Errorf("ParseRef(%q) = %d, %v", in, id, err)
		}
	}
	if _, _, err := ParseRef("https://evil.example/car/1"); err == nil {
		t.Error("foreign host should be rejected")
	}
}

// newTestClient points the client at an httptest server and records sleeps.
func newTestClient(t *testing.T, h http.HandlerFunc) (*Client, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := NewClient(Config{CacheDir: t.TempDir(), HTTP: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	var sleeps []time.Duration
	c.sleep = func(_ context.Context, d time.Duration) error { sleeps = append(sleeps, d); return nil }
	c.base = srv.URL
	c.wayback = srv.URL
	return c, &sleeps
}

func TestBackoffThenBlockedThenStale(t *testing.T) {
	page := read(t, "car_1718.html")
	var calls atomic.Int32
	block := false
	c, sleeps := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if block {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte("Request blocked BLOCK-42"))
			return
		}
		_, _ = w.Write([]byte(page))
	})
	ctx := context.Background()
	ref := "1718/Hyundai-IONIQ-6-Long-Range-2WD"
	if _, err := c.Specs(ctx, ref, false); err != nil {
		t.Fatal(err)
	}
	// Cached: no extra request.
	if _, err := c.Specs(ctx, "1718", false); err != nil || calls.Load() != 1 {
		t.Fatalf("cache miss: calls=%d err=%v", calls.Load(), err)
	}

	// Expire cache and start blocking.
	c.cfg.CarTTL = time.Nanosecond
	block = true
	s, err := c.Specs(ctx, ref, false)
	if err != nil || !s.Stale || !strings.Contains(s.StaleNote, "BLOCK-42") {
		t.Fatalf("want stale result, got %+v, %v", s, err)
	}
	if calls.Load() != 4 { // 1 ok + 1 try + 2 retries
		t.Errorf("calls = %d, want 4", calls.Load())
	}
	var backoffs []time.Duration
	for _, d := range *sleeps {
		if d >= 5*time.Second {
			backoffs = append(backoffs, d)
		}
	}
	if len(backoffs) != 2 || backoffs[0] != 5*time.Second || backoffs[1] != 10*time.Second {
		t.Errorf("backoffs = %v", backoffs)
	}

	// During cooldown no request is made at all; unknown page fails fast.
	c.cfg.NoWayback = true
	before := calls.Load()
	_, err = c.Specs(ctx, "9999/Some-Car", false)
	var be *BlockedError
	if !errors.As(err, &be) || be.Code != "BLOCK-42" || calls.Load() != before {
		t.Fatalf("want immediate BlockedError, got %v (calls %d->%d)", err, before, calls.Load())
	}
}

func TestThrottleWaitsBetweenRequests(t *testing.T) {
	page := read(t, "car_1106.html")
	c, sleeps := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(page)) })
	ctx := context.Background()
	for _, ref := range []string{"1106/A", "1107/B"} {
		if _, err := c.Specs(ctx, ref, false); err != nil {
			t.Fatal(err)
		}
	}
	waited := false
	for _, d := range *sleeps {
		if d > 2*time.Second && d <= 3*time.Second {
			waited = true
		}
	}
	if !waited {
		t.Errorf("second request did not wait ~3s: %v", *sleeps)
	}
}

func TestNotFoundAndErrorPageNotCached(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "404") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("<html>maintenance</html>"))
	})
	ctx := context.Background()
	if _, err := c.Specs(ctx, "404/X", false); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("err = %v", err)
	}
	if _, err := c.Specs(ctx, "5/Y", false); !errors.Is(err, ErrNotACarPage) {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(c.cfg.CacheDir + "/car/5.html"); !os.IsNotExist(err) {
		t.Error("error page was cached")
	}
}

func TestIndexViaClient(t *testing.T) {
	idx := read(t, "index_sample.html")
	car := read(t, "car_1718.html")
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			_, _ = w.Write([]byte(idx))
			return
		}
		if r.URL.Path != "/car/1718/Hyundai-IONIQ-6-Long-Range-2WD" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(car))
	})
	s, err := c.Specs(context.Background(), "1718", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Raw) < 50 || s.FetchedAt == "" {
		t.Errorf("raw rows = %d, fetched_at = %q", len(s.Raw), s.FetchedAt)
	}
}

func gz(t *testing.T, b string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, _ = w.Write([]byte(b))
	_ = w.Close()
	return buf.Bytes()
}

func TestWaybackFallbackWhenBlocked(t *testing.T) {
	page := read(t, "car_1718.html")
	var waybackPath string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/web/") {
			if !strings.Contains(r.URL.Path, "20261031024049") {
				http.Redirect(w, r, "/web/20261031024049id_/https://ev-database.org"+r.URL.Path[strings.Index(r.URL.Path, "/car/"):], http.StatusFound)
				return
			}
			waybackPath = r.URL.Path
			_, _ = w.Write(gz(t, page)) // raw captures can arrive still gzipped
			return
		}
		w.WriteHeader(http.StatusTooManyRequests)
	})
	s, err := c.Specs(context.Background(), "1718/Hyundai-IONIQ-6-Long-Range-2WD", false)
	if err != nil {
		t.Fatal(err)
	}
	if s.Source != "wayback" || s.WaybackSnapshot != "20261031024049" || !strings.Contains(s.SourceNote, "429") {
		t.Errorf("source = %q %q %q", s.Source, s.WaybackSnapshot, s.SourceNote)
	}
	if !strings.HasPrefix(waybackPath, "/web/20261031024049id_/https:") || !strings.Contains(waybackPath, "ev-database.org/car/1718/") {
		t.Errorf("wayback path = %q", waybackPath)
	}
	eqInt(t, "wltp", s.WLTPRangeKm, 614)
	// Second call comes from cache, still marked as wayback.
	s2, err := c.Specs(context.Background(), "1718", false)
	if err != nil || s2.Source != "wayback" || s2.SourceNote != "" {
		t.Errorf("cached wayback = %+v, %v", s2, err)
	}
}

func TestPrefill(t *testing.T) {
	idx := read(t, "index_sample.html")
	car1718, leaf := read(t, "car_1718.html"), read(t, "car_1106.html")
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/":
			_, _ = w.Write([]byte(idx))
		case r.URL.Path == "/cdx/search/cdx":
			_, _ = fmt.Fprint(w, `[["original","timestamp"],
				["https://ev-database.org/car/1718/Hyundai-IONIQ-6-Long-Range-2WD","20250101000000"],
				["https://ev-database.org/car/1718/Hyundai-IONIQ-6-Long-Range-2WD","20261031024049"],
				["https://ev-database.org/car/1106/Nissan-Leaf-old-slug","20260101000000"],
				["https://ev-database.org/car/1910/Volvo-EX30-Single-Motor-ER","20260601000000"]]`)
		case strings.HasPrefix(r.URL.Path, "/web/20261031024049id_/"):
			_, _ = w.Write([]byte(car1718))
		case strings.HasPrefix(r.URL.Path, "/web/20260101000000id_/") && strings.HasSuffix(r.URL.Path, "Nissan-Leaf-old-slug"):
			_, _ = w.Write([]byte(leaf))
		case strings.HasPrefix(r.URL.Path, "/web/"):
			_, _ = w.Write([]byte("<html>archived error page</html>"))
		default:
			http.NotFound(w, r)
		}
	})
	var lines []string
	res, err := c.Prefill(context.Background(), "2025", 0, func(i, n int, e IndexEntry, st string) {
		lines = append(lines, fmt.Sprintf("%d %s", e.ID, st))
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Fetched != 2 || res.Failed != 1 || res.Total != len(lines) || res.NoSnapshot != res.Total-3 {
		t.Errorf("result = %+v\n%s", res, strings.Join(lines, "\n"))
	}
	// Offline now: prefilled pages are served from cache with their source.
	c.cfg.Offline = true
	s, err := c.Specs(context.Background(), "1106", false)
	if err != nil || s.Source != "wayback" || s.WaybackSnapshot != "20260101000000" {
		t.Fatalf("prefilled leaf = %+v, %v", s, err)
	}
	if b, _ := os.ReadFile(c.cfg.CacheDir + "/car/1106.html.slug"); string(b) != "Nissan-LEAF-40-kWh" {
		t.Errorf("slug file = %q, want index slug", b)
	}
	// A second run skips what is cached.
	c.cfg.Offline = false
	res2, _ := c.Prefill(context.Background(), "2025", 0, func(int, int, IndexEntry, string) {})
	if res2.Cached != 2 || res2.Fetched != 0 {
		t.Errorf("second run = %+v", res2)
	}
}

func TestGunzipMaybe(t *testing.T) {
	if string(gunzipMaybe([]byte("plain"))) != "plain" || string(gunzipMaybe(gz(t, "zipped"))) != "zipped" {
		t.Error("gunzipMaybe")
	}
	if b := gunzipMaybe([]byte{0x1f, 0x8b, 1}); len(b) != 3 {
		t.Error("broken gzip should be returned as-is")
	}
}
