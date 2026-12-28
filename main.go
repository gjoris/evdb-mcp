// Command evdb-mcp is a read-only MCP server (stdio) for ev-database.org.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"evdb-mcp/internal/evdb"
)

const version = "0.1.0"

func envDuration(name string, def time.Duration) time.Duration {
	if v := os.Getenv(name); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
		log.Printf("ignoring invalid %s=%q", name, v)
	}
	return def
}

func main() {
	log.SetOutput(os.Stderr)
	log.SetPrefix("evdb-mcp: ")
	cfg := evdb.Config{
		CacheDir:      os.Getenv("EVDB_CACHE_DIR"),
		MinInterval:   envDuration("EVDB_MIN_INTERVAL", 3*time.Second),
		BlockCooldown: envDuration("EVDB_BLOCK_COOLDOWN", 30*time.Minute),
		Offline:       os.Getenv("EVDB_OFFLINE") == "1",
		NoWayback:     os.Getenv("EVDB_NO_WAYBACK") == "1",
	}
	if cfg.MinInterval < 3*time.Second {
		cfg.MinInterval = 3 * time.Second // hard floor, the site blocks fast
	}
	client, err := evdb.NewClient(cfg)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(os.Args) > 1 && os.Args[1] == "prefill" {
		os.Exit(prefill(ctx, client, os.Args[2:]))
	}
	if err := newServer(client).Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}

var readOnly = &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: boolPtr(true)}

func boolPtr(b bool) *bool { return &b }

type findIn struct {
	Query string `json:"query" jsonschema:"free text, e.g. 'EX30 extended range' or 'ioniq 6 long range 2wd'"`
	Limit int    `json:"limit,omitempty" jsonschema:"max results (default 10, max 50)"`
}
type findOut struct {
	Results []evdb.Hit `json:"results"`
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
		return nil, &findOut{Results: hits}, nil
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

// prefill fills the cache from the Wayback Machine (for use while the live
// site blocks us). Progress goes to stderr.
func prefill(ctx context.Context, c *evdb.Client, args []string) int {
	fs := flag.NewFlagSet("prefill", flag.ContinueOnError)
	from := fs.String("from", "2025", "only use Wayback captures from this year on")
	limit := fs.Int("limit", 0, "stop after this many models (0 = all)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	start := time.Now()
	res, err := c.Prefill(ctx, *from, *limit, func(i, n int, e evdb.IndexEntry, status string) {
		if status != "cached" {
			log.Printf("[%d/%d] %d %s: %s", i, n, e.ID, e.Title, status)
		}
	})
	log.Printf("done in %s: total %d, already cached %d, fetched %d, no snapshot %d, failed %d",
		time.Since(start).Round(time.Second), res.Total, res.Cached, res.Fetched, res.NoSnapshot, res.Failed)
	if err != nil {
		log.Print(err)
		return 1
	}
	return 0
}
