package evdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// BaseURL is the EV Database origin.
const BaseURL = "https://ev-database.org"

// Plain desktop browser UA, no contact details.
const userAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// Config controls throttling and caching. Zero values get defaults.
type Config struct {
	CacheDir        string
	BaseURL         string        // default https://ev-database.org (tests use a fake)
	WaybackURL      string        // default https://web.archive.org
	MinInterval     time.Duration // between any two requests, across processes
	IndexTTL        time.Duration
	CarTTL          time.Duration
	MaxRetries      int           // extra attempts after a 429
	BackoffBase     time.Duration // first 429 backoff, doubled each retry
	BlockCooldown   time.Duration // no requests at all after repeated 429s
	Offline         bool          // never hit the network, cache only
	NoWayback       bool          // do not fall back to the Wayback Machine
	WaybackInterval time.Duration // between Wayback requests (default 4s)
	HTTP            *http.Client
}

// BlockedError is returned when the site rate-limits or blocks us.
type BlockedError struct {
	Until time.Time
	Code  string
}

func (e *BlockedError) Error() string {
	msg := "EV Database is rate-limiting/blocking requests (HTTP 429"
	if e.Code != "" {
		msg += ", " + e.Code
	}
	msg += "). No further requests until " + e.Until.Local().Format("15:04:05") +
		"; only cached pages can be served. Retry later, or reduce lookups."
	return msg
}

// Client fetches pages with a disk cache and a cross-process throttle.
type Client struct {
	cfg Config

	mu        sync.Mutex
	index     []IndexEntry
	indexTime time.Time
	indexMeta Meta
	base      string
	wayback   string
	sleep     func(context.Context, time.Duration) error
}

// NewClient applies defaults and ensures the cache directory exists.
func NewClient(cfg Config) (*Client, error) {
	if cfg.CacheDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		cfg.CacheDir = filepath.Join(home, ".cache", "evdb-mcp")
	}
	if cfg.MinInterval == 0 {
		cfg.MinInterval = 3 * time.Second
	}
	if cfg.IndexTTL == 0 {
		cfg.IndexTTL = 7 * 24 * time.Hour
	}
	if cfg.CarTTL == 0 {
		cfg.CarTTL = 30 * 24 * time.Hour
	}
	if cfg.MaxRetries == 0 {
		cfg.MaxRetries = 2
	}
	if cfg.BackoffBase == 0 {
		cfg.BackoffBase = 5 * time.Second
	}
	if cfg.BlockCooldown == 0 {
		cfg.BlockCooldown = 30 * time.Minute
	}
	if cfg.WaybackInterval == 0 {
		cfg.WaybackInterval = 4 * time.Second
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: 45 * time.Second}
	}
	if err := os.MkdirAll(filepath.Join(cfg.CacheDir, "car"), 0o700); err != nil {
		return nil, err
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = BaseURL
	}
	if cfg.WaybackURL == "" {
		cfg.WaybackURL = WaybackBase
	}
	return &Client{cfg: cfg, sleep: sleepCtx, base: cfg.BaseURL, wayback: cfg.WaybackURL}, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type state struct {
	LastRequest  time.Time `json:"last_request"`
	BlockedUntil time.Time `json:"blocked_until"`
	BlockCode    string    `json:"block_code,omitempty"`
	BlockLevel   int       `json:"block_level,omitempty"` // confirmed blocks in a row
}

// maxCooldown caps the escalating block cooldown.
const maxCooldown = 24 * time.Hour

// cooldown doubles per consecutive confirmed block, capped at maxCooldown.
func (c *Client) cooldown(level int) time.Duration {
	d := c.cfg.BlockCooldown
	for i := 0; i < level && d < maxCooldown; i++ {
		d *= 2
	}
	return min(d, maxCooldown)
}

func (c *Client) statePath() string { return filepath.Join(c.cfg.CacheDir, "state.json") }

func (c *Client) readState() state {
	var st state
	if b, err := os.ReadFile(c.statePath()); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

func (c *Client) writeState(st state) {
	b, _ := json.Marshal(st)
	tmp := c.statePath() + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, c.statePath())
	}
}

// lock takes an exclusive flock so several server processes share one throttle.
func (c *Client) lock() (func(), error) { return c.lockFile("lock") }

func (c *Client) lockFile(name string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(c.cfg.CacheDir, name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }, nil
}

// Status reports the throttle state, for diagnostics.
func (c *Client) Status() (blockedUntil time.Time, code string) {
	st := c.readState()
	return st.BlockedUntil, st.BlockCode
}

var errNotFound = errors.New("not found (HTTP 404)")

// fetch performs one throttled GET with 429 backoff.
func (c *Client) fetch(ctx context.Context, url string) ([]byte, error) {
	if c.cfg.Offline {
		return nil, errors.New("offline mode: page not in cache")
	}
	unlock, err := c.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()

	for attempt := 0; ; attempt++ {
		st := c.readState()
		if time.Now().Before(st.BlockedUntil) {
			return nil, &BlockedError{Until: st.BlockedUntil, Code: st.BlockCode}
		}
		if err := c.sleep(ctx, time.Until(st.LastRequest.Add(c.cfg.MinInterval))); err != nil {
			return nil, err
		}
		body, code, err := c.get(ctx, url)
		st.LastRequest = time.Now()
		c.writeState(st)
		if err != nil {
			return nil, err
		}
		switch {
		case code == http.StatusOK:
			if st.BlockLevel != 0 || !st.BlockedUntil.IsZero() {
				st.BlockLevel, st.BlockedUntil, st.BlockCode = 0, time.Time{}, ""
				c.writeState(st)
			}
			return body, nil
		case code == http.StatusNotFound:
			return nil, errNotFound
		case code == http.StatusTooManyRequests || code == http.StatusForbidden:
			if attempt >= c.cfg.MaxRetries {
				st.BlockedUntil = time.Now().Add(c.cooldown(st.BlockLevel))
				st.BlockLevel++
				st.BlockCode = BlockCode(string(body))
				c.writeState(st)
				return nil, &BlockedError{Until: st.BlockedUntil, Code: st.BlockCode}
			}
			if err := c.sleep(ctx, c.cfg.BackoffBase<<attempt); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unexpected HTTP %d from %s", code, url)
		}
	}
}

func (c *Client) get(ctx context.Context, url string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	resp, err := c.cfg.HTTP.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	return body, resp.StatusCode, err
}

// cached returns a cached file, its age and whether it is fresh, or fetches it.
// On a fetch failure a stale copy is returned with stale=true.
func (c *Client) cached(ctx context.Context, path, url string, ttl time.Duration) (body []byte, mtime time.Time, stale, live bool, err error) {
	fi, statErr := os.Stat(path)
	if statErr == nil && time.Since(fi.ModTime()) < ttl {
		b, err := os.ReadFile(path)
		return b, fi.ModTime(), false, false, err
	}
	body, err = c.fetch(ctx, url)
	if err == nil {
		tmp := path + ".tmp"
		if werr := os.WriteFile(tmp, body, 0o600); werr == nil {
			_ = os.Rename(tmp, path)
		}
		return body, time.Now(), false, true, nil
	}
	if statErr == nil && !errors.Is(err, errNotFound) {
		b, rerr := os.ReadFile(path)
		if rerr == nil {
			return b, fi.ModTime(), true, false, err
		}
	}
	return nil, time.Time{}, false, false, err
}

// Index returns all models, loading the cached overview page if possible.
func (c *Client) Index(ctx context.Context) ([]IndexEntry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.index != nil && time.Since(c.indexTime) < c.cfg.IndexTTL {
		return c.index, nil
	}
	path := filepath.Join(c.cfg.CacheDir, "index.html")
	meta := readMetaFile(path + ".meta.json")
	ttl := c.cfg.IndexTTL
	if meta.Source == "wayback" {
		ttl = min(ttl, waybackTTL)
	}
	body, mtime, _, live, err := c.cached(ctx, path, c.base+"/", ttl)
	if live {
		meta = Meta{Source: "ev-database.org"}
		_ = os.Remove(path + ".meta.json")
	}
	if body == nil && !errors.Is(err, errNotFound) && !c.cfg.NoWayback && !c.cfg.Offline {
		wb, wm, werr := c.waybackIndex(ctx, path)
		if werr != nil {
			return nil, fmt.Errorf("loading model index: %w; Wayback fallback failed too: %v", err, werr)
		}
		body, meta, mtime = wb, wm, time.Now()
	}
	if body == nil {
		return nil, fmt.Errorf("loading model index: %w", err)
	}
	idx := ParseIndex(string(body))
	if len(idx) == 0 {
		return nil, errors.New("model index page contains no models (layout changed or error page)")
	}
	c.index, c.indexTime, c.indexMeta = idx, mtime, meta
	return idx, nil
}

// IndexSource tells where the last loaded index came from.
func (c *Client) IndexSource() Meta {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.indexMeta
}

var reRef = regexp.MustCompile(`^(?:https?://(?:www\.)?ev-database\.(?:org|uk|nl|de)(?:/[a-z]{2})?)?/?(?:car/)?(\d+)(?:/([A-Za-z0-9_\-.%]+))?/?$`)

// ParseRef accepts "1718", "1718/Slug", "/car/1718/Slug" or a full URL.
func ParseRef(ref string) (int, string, error) {
	m := reRef.FindStringSubmatch(strings.TrimSpace(ref))
	if m == nil {
		return 0, "", fmt.Errorf("not an EV Database id or car URL: %q", ref)
	}
	id, err := strconv.Atoi(m[1])
	return id, m[2], err
}

// Specs fetches and parses one car page.
func (c *Client) Specs(ctx context.Context, ref string, raw bool) (*Specs, error) {
	id, slug, err := ParseRef(ref)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(c.cfg.CacheDir, "car", strconv.Itoa(id)+".html")
	if slug == "" {
		// The slug is required by the site; take it from a cached page name
		// file or from the index.
		if b, err := os.ReadFile(path + ".slug"); err == nil {
			slug = strings.TrimSpace(string(b))
		} else {
			idx, err := c.Index(ctx)
			if err != nil {
				return nil, fmt.Errorf("need the model index to resolve id %d to a URL: %w", id, err)
			}
			for _, e := range idx {
				if e.ID == id {
					slug = e.Slug
					break
				}
			}
			if slug == "" {
				return nil, fmt.Errorf("id %d not found in the EV Database index", id)
			}
		}
	}
	meta := c.readMeta(id)
	ttl := c.cfg.CarTTL
	if meta.Source == "wayback" {
		ttl = min(ttl, waybackTTL)
	}
	body, mtime, stale, live, ferr := c.cached(ctx, path, c.base+"/car/"+strconv.Itoa(id)+"/"+slug, ttl)
	note := ""
	if live {
		meta = Meta{Source: "ev-database.org"}
		_ = os.Remove(c.metaPath(id))
	}
	if body == nil && ferr != nil && !errors.Is(ferr, errNotFound) && !c.cfg.NoWayback && !c.cfg.Offline {
		wb, wm, werr := c.waybackCar(ctx, id, slug)
		if werr != nil {
			return nil, fmt.Errorf("%w; Wayback fallback failed too: %v", ferr, werr)
		}
		body, meta, mtime = wb, wm, time.Now()
		note = "live site unavailable (" + ferr.Error() + "); served from Wayback Machine"
	}
	if body == nil {
		if errors.Is(ferr, errNotFound) {
			return nil, fmt.Errorf("car %d/%s not found on EV Database (HTTP 404)", id, slug)
		}
		return nil, ferr
	}
	if meta.Source != "wayback" {
		_ = os.WriteFile(path+".slug", []byte(slug), 0o600)
	}
	s, err := ParseSpecs(string(body), id, slug)
	if err != nil {
		if !stale {
			_ = os.Remove(path) // do not keep caching an error page
		}
		return nil, fmt.Errorf("car %d: %w", id, err)
	}
	if !raw {
		s.Raw = nil
	}
	s.FetchedAt = mtime.UTC().Format(time.RFC3339)
	s.Source, s.WaybackSnapshot, s.SourceNote = meta.Source, meta.Snapshot, note
	if stale {
		s.Stale = true
		s.StaleNote = "served from expired cache: " + ferr.Error()
	}
	return s, nil
}
