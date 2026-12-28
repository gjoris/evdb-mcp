# evdb-mcp

[![ci](https://github.com/gjoris/evdb-mcp/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/gjoris/evdb-mcp/actions/workflows/ci.yml?query=branch%3Amain)
[![release workflow](https://github.com/gjoris/evdb-mcp/actions/workflows/release.yml/badge.svg)](https://github.com/gjoris/evdb-mcp/actions/workflows/release.yml)
[![latest release](https://img.shields.io/github/v/release/gjoris/evdb-mcp)](https://github.com/gjoris/evdb-mcp/releases/latest)
[![coverage](https://img.shields.io/badge/coverage-100%25-brightgreen)](https://github.com/gjoris/evdb-mcp/blob/main/scripts/coverage.sh)
[![Go version](https://img.shields.io/github/go-mod/go-version/gjoris/evdb-mcp)](https://github.com/gjoris/evdb-mcp/blob/main/go.mod)
[![license: MIT](https://img.shields.io/github/license/gjoris/evdb-mcp)](https://github.com/gjoris/evdb-mcp/blob/main/LICENSE)

Read-only MCP server (stdio) for [EV Database](https://ev-database.org): realistic
range (winter/summer, city/highway/combined), WLTP, battery, charging, towing and
heat pump per model, including discontinued model years.

## Tools

| Tool | Input | Output |
|---|---|---|
| `find_model` | `query`, `limit` (default 10, max 50) | id, slug, title, model year (`MY23-25`), period (`2022-2026`), availability, score |
| `get_specs` | `car`: id, `id/slug` or full URL; `include_raw` | structured specs, units in the field names (`_km`, `_kg`, `_kwh`, `_kw`, `_l`); `null` = "No Data"; `no_longer_for_sale` + `successor` |
| `compare` | `cars`: 1-10 ids/URLs | markdown table + rows: WLTP, winter combined, winter highway, braked towing, heat pump |

"Cold" = -10 °C with heating, "mild" = 23 °C (EV Database's own estimates).

## Install

```bash
go install github.com/gjoris/evdb-mcp@latest   # -> ~/go/bin/evdb-mcp
claude mcp add --scope user evdb -- ~/go/bin/evdb-mcp
```

From a checkout: `go install .`

Or download a binary for macOS/Linux from the
[releases](https://github.com/gjoris/evdb-mcp/releases) and check it against
`checksums.txt`.

## Rate limiting and cache

EV Database blocks clients quickly (HTTP 429 "Request blocked, anomalies detected"
after ~20 fast requests; the block can last a long time).

- At least 3 s between requests, enforced across all server processes through a
  `flock` on `~/.cache/evdb-mcp/lock` plus the last-request time in `state.json`.
- On 429/403: retry after 5 s and 10 s; then a cooldown during which no
  request is sent at all and tools fail immediately with the block code. The
  cooldown starts at 30 minutes and doubles for every block confirmed right
  after the previous one (1 h, 2 h, ... up to 24 h); the first successful
  request resets it.
- Raw HTML is cached on disk: car pages 30 days, index 7 days (~9 MB). If a
  refresh fails, the expired copy is returned with `stale: true`.
- Error pages are never cached.

## Wayback Machine fallback

If the live site fails (block, timeout, 5xx) and no cached copy exists,
`get_specs` fetches the newest archived copy from the Wayback Machine
(`web.archive.org/web/2id_/<car url>`), with its own throttle (4 s) and
backoff. Results then carry `source: "wayback"` and `wayback_snapshot`
(`YYYYMMDDhhmmss`). Archived copies count as fresh for 7 days instead of 30, so the
live site takes over again soon after a block is lifted; until then the copy is
served as `stale`.

The model index (home page) falls back the same way, so `find_model` keeps
working; its result reports `index_source` (and `index_wayback_snapshot`).

This happens only on demand, one page per uncached model that is actually
requested; there is no bulk download.

Environment: `EVDB_NO_WAYBACK=1` (disable fallback), `EVDB_CACHE_DIR`, `EVDB_MIN_INTERVAL` (Go duration, floor 3s),
`EVDB_BLOCK_COOLDOWN` (default `30m`), `EVDB_OFFLINE=1` (cache only).

To lift the cooldown early, delete `blocked_until` and `block_level` from `~/.cache/evdb-mcp/state.json`.

## Fragile parts

- Parsing relies on the page layout: the `id="main-data"` section, `h2`/`h3`
  headings and two-cell `<td>label</td><td>value</td>` rows with fixed English
  labels ("Combined - Cold Weather", "Towing Weight Braked", ...). If a label is
  renamed the field becomes `null`; `include_raw: true` shows what was parsed.
  The site's HTML is partly malformed (missing `<tr>`), so rows are matched
  without relying on `<tr>`.
- The index is parsed from the `list-item` blocks on the home page.
- Downloaded pages are untrusted: they are only matched with regexes, never executed.

## Tests

```bash
go test -cover ./...
```

Fixtures in `internal/evdb/testdata` are archived copies of real pages
(IONIQ 6 LR 2WD, LEAF 40 kWh) and a trimmed index.
