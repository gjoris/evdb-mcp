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

var (
	reWaybackTS = regexp.MustCompile(`/web/(\d{14})id_/`)
)

func (c *Client) metaPath(id int) string {
	return filepath.Join(c.cfg.CacheDir, "car", strconv.Itoa(id)+".meta.json")
}

func (c *Client) readMeta(id int) Meta { return readMetaFile(c.metaPath(id)) }

func readMetaFile(path string) Meta {
	m := Meta{Source: "ev-database.org"}
	if b, err := os.ReadFile(path); err == nil {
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

// waybackCar fetches the newest archived copy of one car page (on demand,
// when the live site fails) and caches it.
func (c *Client) waybackCar(ctx context.Context, id int, slug string) ([]byte, Meta, error) {
	const ts = "2" // "nearest to year 2..." = newest capture, via redirect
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
	}
	path := filepath.Join(c.cfg.CacheDir, "car", strconv.Itoa(id)+".html")
	if err := writeAtomic(path, body); err != nil {
		return nil, Meta{}, err
	}
	_ = os.WriteFile(path+".slug", []byte(slug), 0o600)
	c.writeMeta(id, m)
	return body, m, nil
}

// waybackIndex fetches the newest archived copy of the home page (the model
// index) on demand and caches it at path.
func (c *Client) waybackIndex(ctx context.Context, path string) ([]byte, Meta, error) {
	body, final, err := c.waybackGet(ctx, c.wayback+"/web/2id_/"+BaseURL+"/")
	if err != nil {
		return nil, Meta{}, err
	}
	if len(ParseIndex(string(body))) == 0 {
		return nil, Meta{}, errors.New("wayback copy of the index contains no models")
	}
	m := Meta{Source: "wayback", URL: final}
	if mm := reWaybackTS.FindStringSubmatch(final); mm != nil {
		m.Snapshot = mm[1]
	}
	if err := writeAtomic(path, body); err != nil {
		return nil, Meta{}, err
	}
	b, _ := json.Marshal(m)
	_ = os.WriteFile(path+".meta.json", b, 0o600)
	return body, m, nil
}

func writeAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
