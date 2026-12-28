package main

// @issue-9: main, run and config.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestConfig(t *testing.T) {
	cfg := config(env(map[string]string{
		"EVDB_CACHE_DIR": "/tmp/x", "EVDB_MIN_INTERVAL": "10s", "EVDB_BLOCK_COOLDOWN": "1h",
		"EVDB_OFFLINE": "1", "EVDB_NO_WAYBACK": "1",
	}))
	if cfg.CacheDir != "/tmp/x" || cfg.MinInterval != 10*time.Second || cfg.BlockCooldown != time.Hour || !cfg.Offline || !cfg.NoWayback {
		t.Errorf("cfg = %+v", cfg)
	}
	cfg = config(env(map[string]string{"EVDB_MIN_INTERVAL": "1s", "EVDB_BLOCK_COOLDOWN": "soon"}))
	if cfg.MinInterval != 3*time.Second || cfg.BlockCooldown != 30*time.Minute || cfg.Offline {
		t.Errorf("floor/defaults = %+v", cfg)
	}
}

type failingTransport struct{}

func (failingTransport) Connect(context.Context) (mcp.Connection, error) {
	return nil, errors.New("no transport")
}

func unusableDir(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(file, nil, 0o600)
	return filepath.Join(file, "sub")
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	if err := run(ctx, env(map[string]string{"EVDB_CACHE_DIR": unusableDir(t)}), failingTransport{}); err == nil {
		t.Error("want cache dir error")
	}
	if err := run(ctx, env(map[string]string{"EVDB_CACHE_DIR": dir}), failingTransport{}); err == nil || !strings.Contains(err.Error(), "no transport") {
		t.Errorf("transport error = %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	st, _ := mcp.NewInMemoryTransports()
	if err := run(cancelled, env(map[string]string{"EVDB_CACHE_DIR": dir}), st); err != nil {
		t.Errorf("cancelled run = %v", err)
	}
}

func TestMainFunc(t *testing.T) {
	var fatals []any
	fatal = func(v ...any) { fatals = append(fatals, v...) }
	defer func() { fatal = nil }()
	stdin := os.Stdin
	defer func() { os.Stdin = stdin }()

	r, w, _ := os.Pipe()
	_ = w.Close() // client disconnects at once
	os.Stdin = r
	t.Setenv("EVDB_CACHE_DIR", unusableDir(t))
	main()
	if len(fatals) != 1 {
		t.Fatalf("fatals = %v", fatals)
	}
}

func TestMarkdownMissingValues(t *testing.T) {
	md := markdown([]compareRow{{ID: 1, Name: "X"}})
	if !strings.Contains(md, "| 1 | X |  | – | – | – | – | – |") {
		t.Errorf("markdown = %q", md)
	}
}
