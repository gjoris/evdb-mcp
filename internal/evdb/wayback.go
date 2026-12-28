package evdb

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"time"
)

// WaybackBase is the Internet Archive origin.
const WaybackBase = "https://web.archive.org"

// waybackTTL: archived copies count as fresh for a shorter time than live
// pages, so the live site replaces them soon after a block is lifted.
const waybackTTL = 7 * 24 * time.Hour

// Meta records where a cached car page came from.
type Meta struct {
	Source   string `json:"source"`             // "ev-database.org" or "wayback"
	Snapshot string `json:"snapshot,omitempty"` // Wayback timestamp YYYYMMDDhhmmss
	URL      string `json:"url,omitempty"`
}

// Snapshot is one archived capture of a car page.
type Snapshot struct {
	ID        int
	Original  string
	Timestamp string
}

var (
	reCarPath   = regexp.MustCompile(`/car/(\d+)/([A-Za-z0-9_\-.%]+)`)
	reWaybackTS = regexp.MustCompile(`/web/(\d{14})id_/`)
)

func (c *Client) metaPath(id int) string {
	return filepath.Join(c.cfg.CacheDir, "car", strconv.Itoa(id)+".meta.json")
}

func (c *Client) readMeta(id int) Meta {
	m := Meta{Source: "ev-database.org"}
	if b, err := os.ReadFile(c.metaPath(id)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func (c *Client) writeMeta(id int, m Meta) {
	b, _ := json.Marshal(m)
	_ = os.WriteFile(c.metaPath(id), b, 0o600)
}

// waybackGet does one throttled request to the Internet Archive. It uses its
// own lock and timestamp, independent of the ev-database.org throttle.
func (c *Client) waybackGet(ctx context.Context, url string) ([]byte, string, error) {
	unlock, err := c.lockFile("wayback.lock")
	if err != nil {
		return nil, "", err
	}
	defer unlock()
	tsPath := filepath.Join(c.cfg.CacheDir, "wayback_last")
	for attempt := 0; ; attempt++ {
		var last time.Time
		if b, err := os.ReadFile(tsPath); err == nil {
			_ = last.UnmarshalText(bytes.TrimSpace(b))
		}
		if err := c.sleep(ctx, time.Until(last.Add(c.cfg.WaybackInterval))); err != nil {
			return nil, "", err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, "", err
		}
		req.Header.Set("User-Agent", userAgent)
		resp, err := c.cfg.HTTP.Do(req)
		now, _ := time.Now().MarshalText()
		_ = os.WriteFile(tsPath, now, 0o600)
		if err != nil {
			if attempt < 2 {
				_ = c.sleep(ctx, c.cfg.BackoffBase<<attempt)
				continue
			}
			return nil, "", fmt.Errorf("wayback: %w", err)
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		final := resp.Request.URL.String()
		switch {
		case rerr != nil:
			return nil, "", rerr
		case resp.StatusCode == http.StatusOK:
			return gunzipMaybe(body), final, nil
		case resp.StatusCode == http.StatusNotFound:
			return nil, "", errNotFound
		case (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < 3:
			// IA asks clients to back off; wait considerably longer.
			if err := c.sleep(ctx, 6*c.cfg.BackoffBase<<attempt); err != nil {
				return nil, "", err
			}
		default:
			return nil, "", fmt.Errorf("wayback: HTTP %d for %s", resp.StatusCode, url)
		}
	}
}

// Archived raw (id_) captures are sometimes served still gzip-compressed.
func gunzipMaybe(b []byte) []byte {
	if len(b) < 2 || b[0] != 0x1f || b[1] != 0x8b {
		return b
	}
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return b
	}
	out, err := io.ReadAll(io.LimitReader(zr, 64<<20))
	if err != nil {
		return b
	}
	return out
}

// waybackCar fetches the newest archived copy of a car page and caches it.
// ts may be empty (newest capture via redirect) or an exact timestamp.
func (c *Client) waybackCar(ctx context.Context, id int, slug, ts string) ([]byte, Meta, error) {
	if ts == "" {
		ts = "2"
	}
	orig := BaseURL + "/car/" + strconv.Itoa(id) + "/" + slug
	body, final, err := c.waybackGet(ctx, c.wayback+"/web/"+ts+"id_/"+orig)
	if err != nil {
		return nil, Meta{}, err
	}
	if _, perr := ParseSpecs(string(body), id, slug); perr != nil {
		return nil, Meta{}, fmt.Errorf("wayback copy of car %d: %w", id, perr)
	}
	m := Meta{Source: "wayback", URL: final}
	if mm := reWaybackTS.FindStringSubmatch(final); mm != nil {
		m.Snapshot = mm[1]
	} else if len(ts) == 14 {
		m.Snapshot = ts
	}
	path := filepath.Join(c.cfg.CacheDir, "car", strconv.Itoa(id)+".html")
	if err := writeAtomic(path, body); err != nil {
		return nil, Meta{}, err
	}
	_ = os.WriteFile(path+".slug", []byte(slug), 0o600)
	c.writeMeta(id, m)
	return body, m, nil
}

func writeAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// WaybackSnapshots lists the newest HTTP-200 capture per car id since `from`
// (a year such as "2025"), using one CDX query.
func (c *Client) WaybackSnapshots(ctx context.Context, from string) (map[int]Snapshot, error) {
	url := c.wayback + "/cdx/search/cdx?url=ev-database.org/car/&matchType=prefix&output=json" +
		"&fl=original,timestamp&filter=statuscode:200&from=" + from
	body, _, err := c.waybackGet(ctx, url)
	if err != nil {
		return nil, err
	}
	var rows [][]string
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fmt.Errorf("wayback CDX: %w", err)
	}
	out := map[int]Snapshot{}
	for _, r := range rows {
		if len(r) < 2 || r[0] == "original" {
			continue
		}
		m := reCarPath.FindStringSubmatch(r[0])
		if m == nil {
			continue
		}
		id, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		if cur, ok := out[id]; !ok || r[1] > cur.Timestamp {
			out[id] = Snapshot{ID: id, Original: r[0], Timestamp: r[1]}
		}
	}
	return out, nil
}

// PrefillResult summarizes a prefill run.
type PrefillResult struct {
	Total, Cached, Fetched, NoSnapshot, Failed int
}

// Prefill fills the cache from the Wayback Machine for every index entry that
// has no fresh cached page. progress is called after each model.
func (c *Client) Prefill(ctx context.Context, from string, limit int, progress func(i, n int, e IndexEntry, status string)) (PrefillResult, error) {
	var res PrefillResult
	idx, err := c.Index(ctx)
	if err != nil {
		return res, err
	}
	snaps, err := c.WaybackSnapshots(ctx, from)
	if err != nil {
		return res, err
	}
	// Current models first, then discontinued, both in index order.
	todo := append([]IndexEntry(nil), idx...)
	sort.SliceStable(todo, func(i, j int) bool { return todo[i].Status == "current" && todo[j].Status != "current" })
	if limit > 0 && limit < len(todo) {
		todo = todo[:limit]
	}
	res.Total = len(todo)
	failStreak := 0
	for i, e := range todo {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		path := filepath.Join(c.cfg.CacheDir, "car", strconv.Itoa(e.ID)+".html")
		if fi, err := os.Stat(path); err == nil && time.Since(fi.ModTime()) < c.cfg.CarTTL {
			res.Cached++
			progress(i+1, len(todo), e, "cached")
			continue
		}
		s, ok := snaps[e.ID]
		if !ok {
			res.NoSnapshot++
			progress(i+1, len(todo), e, "no snapshot")
			continue
		}
		slug := e.Slug
		if m := reCarPath.FindStringSubmatch(s.Original); m != nil {
			slug = m[2] // the archived URL may use an older slug
		}
		if _, _, err := c.waybackCar(ctx, e.ID, slug, s.Timestamp); err != nil {
			res.Failed++
			failStreak++
			progress(i+1, len(todo), e, "failed: "+err.Error())
			if failStreak >= 10 {
				return res, errors.New("wayback: 10 failures in a row, stopping")
			}
			continue
		}
		// Keep the index slug for live requests later.
		_ = os.WriteFile(path+".slug", []byte(e.Slug), 0o600)
		failStreak = 0
		res.Fetched++
		progress(i+1, len(todo), e, "wayback "+s.Timestamp)
	}
	return res, nil
}
