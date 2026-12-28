package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cucumber/godog"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gjoris/evdb-mcp/internal/evdb"
)

func fixture(name string) string {
	b, err := os.ReadFile("internal/evdb/testdata/" + name)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// world holds one scenario's state: a fake site, a client, an MCP session.
type world struct {
	srv      *httptest.Server
	blocked  bool
	archived bool
	cacheDir string
	session  *mcp.ClientSession
	tools    []*mcp.Tool
	result   *mcp.CallToolResult
}

func (w *world) handler(rw http.ResponseWriter, r *http.Request) {
	pages := map[string]string{
		"/car/1718/Hyundai-IONIQ-6-Long-Range-2WD": "car_1718.html",
		"/car/1106/Nissan-LEAF-40-kWh":             "car_1106.html",
	}
	if strings.HasPrefix(r.URL.Path, "/web/") {
		if !w.archived {
			http.NotFound(rw, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, "ev-database.org/") {
			_, _ = rw.Write([]byte(fixture("index_sample.html")))
			return
		}
		i := strings.Index(r.URL.Path, "/car/")
		if f, ok := pages[r.URL.Path[i:]]; ok && i >= 0 {
			_, _ = rw.Write([]byte(fixture(f)))
			return
		}
		http.NotFound(rw, r)
		return
	}
	if w.blocked {
		rw.WriteHeader(http.StatusTooManyRequests)
		_, _ = rw.Write([]byte("Request blocked BLOCK-1"))
		return
	}
	if r.URL.Path == "/" {
		_, _ = rw.Write([]byte(fixture("index_sample.html")))
		return
	}
	if f, ok := pages[r.URL.Path]; ok {
		_, _ = rw.Write([]byte(fixture(f)))
		return
	}
	http.NotFound(rw, r)
}

func (w *world) connect(ctx context.Context) error {
	if w.session != nil {
		return nil
	}
	c, err := evdb.NewClient(evdb.Config{
		CacheDir: w.cacheDir, HTTP: w.srv.Client(),
		BaseURL: w.srv.URL, WaybackURL: w.srv.URL,
		MinInterval: time.Nanosecond, WaybackInterval: time.Nanosecond, BackoffBase: time.Nanosecond,
	})
	if err != nil {
		return err
	}
	st, ct := mcp.NewInMemoryTransports()
	if _, err := newServer(c).Connect(ctx, st, nil); err != nil {
		return err
	}
	w.session, err = mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	return err
}

func (w *world) serverVersion(want string) error {
	if got := w.session.InitializeResult().ServerInfo.Version; got != want {
		return fmt.Errorf("server version = %q, want %q", got, want)
	}
	return nil
}

func (w *world) siteServes() error { return nil }
func (w *world) siteBlocks() error { w.blocked = true; return nil }
func (w *world) archiveHas() error { w.archived = true; return nil }

func (w *world) listTools(ctx context.Context) error {
	if err := w.connect(ctx); err != nil {
		return err
	}
	res, err := w.session.ListTools(ctx, nil)
	if err != nil {
		return err
	}
	w.tools = res.Tools
	return nil
}

func (w *world) toolsAre(list string) error {
	var names []string
	for _, t := range w.tools {
		names = append(names, t.Name)
	}
	sort.Strings(names)
	if got := strings.Join(names, ", "); got != list {
		return fmt.Errorf("tools = %q, want %q", got, list)
	}
	return nil
}

func (w *world) allReadOnly() error {
	for _, t := range w.tools {
		if t.Annotations == nil || !t.Annotations.ReadOnlyHint {
			return fmt.Errorf("tool %s is not marked read-only", t.Name)
		}
	}
	return nil
}

func (w *world) call(ctx context.Context, name, args string) error {
	if err := w.connect(ctx); err != nil {
		return err
	}
	var a map[string]any
	if err := json.Unmarshal([]byte(args), &a); err != nil {
		return fmt.Errorf("bad step arguments: %w", err)
	}
	res, err := w.session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: a})
	if err != nil {
		return err
	}
	w.result = res
	return nil
}

func (w *world) text() string {
	var b strings.Builder
	for _, c := range w.result.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

func (w *world) field(path, want string) error {
	if w.result.IsError {
		return fmt.Errorf("tool returned an error: %s", w.text())
	}
	b, _ := json.Marshal(w.result.StructuredContent)
	var cur any
	_ = json.Unmarshal(b, &cur)
	for _, p := range strings.Split(path, ".") {
		switch v := cur.(type) {
		case map[string]any:
			cur = v[p]
		case []any:
			i, err := strconv.Atoi(p)
			if err != nil || i >= len(v) {
				return fmt.Errorf("%s: no element %q", path, p)
			}
			cur = v[i]
		default:
			return fmt.Errorf("%s: cannot descend into %v", path, cur)
		}
	}
	var exp any
	if err := json.Unmarshal([]byte(want), &exp); err != nil {
		return fmt.Errorf("bad expected value %s: %w", want, err)
	}
	if !reflect.DeepEqual(cur, exp) {
		return fmt.Errorf("%s = %v, want %v", path, cur, exp)
	}
	return nil
}

func (w *world) isError(sub string) error {
	if !w.result.IsError || !strings.Contains(w.text(), sub) {
		return fmt.Errorf("want error containing %q, got error=%v %q", sub, w.result.IsError, w.text())
	}
	return nil
}

func (w *world) textContains(sub string) error {
	if !strings.Contains(w.text(), sub) {
		return fmt.Errorf("text output does not contain %q:\n%s", sub, w.text())
	}
	return nil
}

func initScenario(sc *godog.ScenarioContext) {
	w := &world{}
	sc.Before(func(ctx context.Context, _ *godog.Scenario) (context.Context, error) {
		w.srv = httptest.NewServer(http.HandlerFunc(w.handler))
		dir, err := os.MkdirTemp("", "evdb-bdd-")
		w.cacheDir = dir
		return ctx, err
	})
	sc.After(func(ctx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		if w.session != nil {
			_ = w.session.Close()
		}
		w.srv.Close()
		_ = os.RemoveAll(w.cacheDir)
		return ctx, err
	})
	sc.Step(`^the EV Database site serves its pages$`, w.siteServes)
	sc.Step(`^the EV Database site blocks every request$`, w.siteBlocks)
	sc.Step(`^the Wayback Machine has archived copies$`, w.archiveHas)
	sc.Step(`^I list the tools$`, w.listTools)
	sc.Step(`^I connect to the server$`, w.connect)
	sc.Step(`^the server reports version "([^"]*)"$`, w.serverVersion)
	sc.Step(`^the tools are "([^"]*)"$`, w.toolsAre)
	sc.Step(`^every tool is marked read-only$`, w.allReadOnly)
	sc.Step(`^I call "([^"]*)" with (\{.*\})$`, w.call)
	sc.Step(`^the result field "([^"]*)" is (.+)$`, w.field)
	sc.Step(`^the result is an error containing "([^"]*)"$`, w.isError)
	sc.Step(`^the text output contains "(.*)"$`, w.textContains)
}

func TestFeatures(t *testing.T) {
	suite := godog.TestSuite{
		ScenarioInitializer: initScenario,
		Options: &godog.Options{
			Format: "pretty", Paths: []string{"features"}, TestingT: t, Strict: true,
		},
	}
	if suite.Run() != 0 {
		t.Fatal("feature scenarios failed")
	}
}
