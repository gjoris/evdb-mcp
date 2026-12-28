// Command evdb-mcp is a read-only MCP server (stdio) for ev-database.org.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gjoris/evdb-mcp/internal/evdb"
)

// version is set by release builds: -ldflags "-X main.version=1.2.3".
var version = "dev"

// fatal is log.Fatal, replaceable in tests.
var fatal = log.Fatal

func main() {
	log.SetOutput(os.Stderr)
	log.SetPrefix("evdb-mcp: ")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Getenv, &mcp.StdioTransport{}); err != nil {
		fatal(err)
	}
}

// run serves MCP on t until the client disconnects or ctx is cancelled.
func run(ctx context.Context, getenv func(string) string, t mcp.Transport) error {
	client, err := evdb.NewClient(config(getenv))
	if err != nil {
		return err
	}
	if err := newServer(client).Run(ctx, t); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}

// config reads the EVDB_* environment variables.
func config(getenv func(string) string) evdb.Config {
	cfg := evdb.Config{
		CacheDir:      getenv("EVDB_CACHE_DIR"),
		MinInterval:   envDuration(getenv, "EVDB_MIN_INTERVAL", 3*time.Second),
		BlockCooldown: envDuration(getenv, "EVDB_BLOCK_COOLDOWN", 30*time.Minute),
		Offline:       getenv("EVDB_OFFLINE") == "1",
		NoWayback:     getenv("EVDB_NO_WAYBACK") == "1",
	}
	if cfg.MinInterval < 3*time.Second {
		cfg.MinInterval = 3 * time.Second // hard floor, the site blocks fast
	}
	return cfg
}

func envDuration(getenv func(string) string, name string, def time.Duration) time.Duration {
	if v := getenv(name); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
		log.Printf("ignoring invalid %s=%q", name, v)
	}
	return def
}

var readOnly = &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: boolPtr(true)}

func boolPtr(b bool) *bool { return &b }

type findIn struct {
	Query string `json:"query" jsonschema:"free text, e.g. 'EX30 extended range' or 'ioniq 6 long range 2wd'"`
	Limit int    `json:"limit,omitempty" jsonschema:"max results (default 10, max 50)"`
}
type findOut struct {
	Results       []evdb.Hit `json:"results"`
	IndexSource   string     `json:"index_source"`
	IndexSnapshot string     `json:"index_wayback_snapshot,omitempty"`
}

type specsIn struct {
	Car        string `json:"car" jsonschema:"EV Database id (e.g. 1718), 'id/slug', or full https://ev-database.org/car/<id>/<slug> URL"`
	IncludeRaw bool   `json:"include_raw,omitempty" jsonschema:"also return every label/value row of the page"`
}

type compareIn struct {
	Cars []string `json:"cars" jsonschema:"2-10 EV Database ids or car URLs"`
}
type compareRow struct {
	ID                      int    `json:"id"`
	Name                    string `json:"name"`
	ModelYear               string `json:"model_year,omitempty"`
	WLTPRangeKm             *int   `json:"wltp_range_km"`
	RealRangeCombinedColdKm *int   `json:"real_range_combined_cold_km"`
	RealRangeHighwayColdKm  *int   `json:"real_range_highway_cold_km"`
	TowingBrakedKg          *int   `json:"towing_weight_braked_kg"`
	HeatPump                *bool  `json:"heat_pump"`
	HeatPumpStandard        string `json:"heat_pump_standard_equipment,omitempty"`
	NoLongerForSale         bool   `json:"no_longer_for_sale"`
	Error                   string `json:"error,omitempty"`
}
type compareOut struct {
	Rows []compareRow `json:"rows"`
}

func newServer(c *evdb.Client) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "evdb", Version: version}, &mcp.ServerOptions{
		Instructions: "Read-only access to ev-database.org (EV specs, realistic range, towing, heat pump). " +
			"The site blocks clients after ~20 quick requests: requests are throttled (>=3 s) and cached " +
			"(car pages 30 days, index 7 days). Prefer find_model first, then get_specs/compare on a few ids.",
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "find_model",
		Description: "Fuzzy-search the EV Database model index (~1,500 models incl. discontinued ones). Returns id, slug, title, model year (MYxx-yy), sale period and availability.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in findIn) (*mcp.CallToolResult, *findOut, error) {
		idx, err := c.Index(ctx)
		if err != nil {
			return nil, nil, err
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 10
		}
		limit = min(limit, 50)
		hits := evdb.Search(idx, in.Query, limit)
		if hits == nil {
			hits = []evdb.Hit{}
		}
		src := c.IndexSource()
		return nil, &findOut{Results: hits, IndexSource: src.Source, IndexSnapshot: src.Snapshot}, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "get_specs",
		Description: "Structured specs of one EV: real range (city/highway/combined x cold -10°C with heating / mild 23°C), WLTP and EVDB range, " +
			"useable/nominal battery, AC/DC charging, towing (hitch possible, unbraked/braked kg), heat pump, cargo, body, segment, model year, period, " +
			"and a no_longer_for_sale flag. Units are in the field names; null means 'No Data' on the site.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in specsIn) (*mcp.CallToolResult, *evdb.Specs, error) {
		sp, err := c.Specs(ctx, in.Car, in.IncludeRaw)
		if err != nil {
			return nil, nil, err
		}
		return nil, sp, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "compare",
		Description: "Compact comparison table (markdown + structured rows): WLTP range, winter combined and winter highway real range, braked towing weight and heat pump, for 2-10 EV Database ids.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in compareIn) (*mcp.CallToolResult, *compareOut, error) {
		if len(in.Cars) == 0 || len(in.Cars) > 10 {
			return nil, nil, fmt.Errorf("give 1-10 cars, got %d", len(in.Cars))
		}
		out := &compareOut{}
		for _, ref := range in.Cars {
			sp, err := c.Specs(ctx, ref, false)
			if err != nil {
				id, _, _ := evdb.ParseRef(ref)
				out.Rows = append(out.Rows, compareRow{ID: id, Name: ref, Error: err.Error()})
				continue
			}
			out.Rows = append(out.Rows, compareRow{
				ID: sp.ID, Name: sp.Name, ModelYear: sp.ModelYear, WLTPRangeKm: sp.WLTPRangeKm,
				RealRangeCombinedColdKm: sp.RealRangeCombinedColdKm, RealRangeHighwayColdKm: sp.RealRangeHighwayColdKm,
				TowingBrakedKg: sp.TowingBrakedKg, HeatPump: sp.HeatPump, HeatPumpStandard: sp.HeatPumpStandard,
				NoLongerForSale: sp.NoLongerForSale,
			})
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: markdown(out.Rows)}}}, out, nil
	})
	return s
}

func fmtInt(p *int) string {
	if p == nil {
		return "–"
	}
	return strconv.Itoa(*p)
}

func markdown(rows []compareRow) string {
	var b strings.Builder
	b.WriteString("| id | model | MY | WLTP km | winter combined km | winter highway km | tow braked kg | heat pump |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|\n")
	for _, r := range rows {
		if r.Error != "" {
			fmt.Fprintf(&b, "| %d | %s | | | | | | error: %s |\n", r.ID, r.Name, r.Error)
			continue
		}
		hp := "–"
		if r.HeatPump != nil {
			hp = map[bool]string{true: "yes", false: "no"}[*r.HeatPump]
			if *r.HeatPump && r.HeatPumpStandard != "" {
				hp += " (" + r.HeatPumpStandard + ")"
			}
		}
		name := r.Name
		if r.NoLongerForSale {
			name += " †"
		}
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %s | %s | %s | %s |\n", r.ID, name, r.ModelYear,
			fmtInt(r.WLTPRangeKm), fmtInt(r.RealRangeCombinedColdKm), fmtInt(r.RealRangeHighwayColdKm), fmtInt(r.TowingBrakedKg), hp)
	}
	b.WriteString("\n† = no longer for sale. Winter = -10 °C with heating (EV Database estimate).\n")
	return b.String()
}
