// Package evdb fetches, caches and parses ev-database.org pages.
//
// Downloaded HTML is untrusted input: it is only matched with regular
// expressions and never executed or interpreted otherwise.
package evdb

import (
	"errors"
	"html"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// IndexEntry is one model from the ev-database.org overview page.
type IndexEntry struct {
	ID           int    `json:"id"`
	Slug         string `json:"slug"`
	Title        string `json:"title"`
	ModelYear    string `json:"model_year,omitempty"`
	Period       string `json:"period,omitempty"`
	Availability string `json:"availability,omitempty"`
	Status       string `json:"status,omitempty"`
	URL          string `json:"url"`
}

var (
	reListItem    = regexp.MustCompile(`<div class="list-item" data-jplist-item>`)
	reItemHref    = regexp.MustCompile(`href="?/car/(\d+)/([A-Za-z0-9_\-.%]+)`)
	reItemHidden  = regexp.MustCompile(`<span class="hidden">([^<]*)</span>`)
	reItemMY      = regexp.MustCompile(`\((MY[^)]*)\)`)
	reItemAvail   = regexp.MustCompile(`(?s)<div class="availability\s*([a-z\- ]*)"[^>]*>(.*?)</div>`)
	reYear        = regexp.MustCompile(`\b(19|20)\d{2}\b`)
	reTag         = regexp.MustCompile(`(?s)<[^>]*>`)
	reSpace       = regexp.MustCompile(`\s+`)
	reTitle       = regexp.MustCompile(`(?s)<title>(.*?)</title>`)
	reTitleParts  = regexp.MustCompile(`^(.*?)\s*(?:\((MY[^)]*)\))?\s*(?:\(([^)]*\d{4}[^)]*)\))?\s*price and specifications`)
	reMainData    = regexp.MustCompile(`(?s)id="main-data"(.*?)(?:id="main-legend"|$)`)
	reBlock       = regexp.MustCompile(`(?s)<h([23])[^>]*>(.*?)</h[23]>|(?:<tr[^>]*>\s*)?<td[^>]*>(.*?)</td>\s*<td[^>]*>(.*?)</td>`)
	reOutdated    = regexp.MustCompile(`(?s)<div class="outdated-notification">(.*?)</div>\s*</div>`)
	reSuccessor   = regexp.MustCompile(`(?s)<a href="/car/(\d+)/([^"]+)">.*?alt="([^"]*)"`)
	reNumber      = regexp.MustCompile(`-?\d[\d,]*(?:\.\d+)?`)
	reBlockCode   = regexp.MustCompile(`BLOCK-\d+`)
	reSectionHead = regexp.MustCompile(`^(.*?)\s+between\b.*$|^(.*?)\s+\d+\s*/\s*\d+$`)
)

func clean(s string) string {
	s = reTag.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.TrimSpace(reSpace.ReplaceAllString(s, " "))
}

// ParseIndex extracts all model entries from the overview page.
func ParseIndex(page string) []IndexEntry {
	locs := reListItem.FindAllStringIndex(page, -1)
	out := make([]IndexEntry, 0, len(locs))
	seen := map[int]bool{}
	for i, loc := range locs {
		end := len(page)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		block := page[loc[1]:end]
		m := reItemHref.FindStringSubmatch(block)
		if m == nil {
			continue
		}
		id, err := strconv.Atoi(m[1])
		if err != nil || seen[id] {
			continue
		}
		seen[id] = true
		e := IndexEntry{ID: id, Slug: m[2], URL: carURL(id, m[2])}
		if h := reItemHidden.FindStringSubmatch(block); h != nil {
			e.Title = clean(h[1])
		} else {
			e.Title = strings.ReplaceAll(m[2], "-", " ")
		}
		if my := reItemMY.FindStringSubmatch(block); my != nil {
			e.ModelYear = my[1]
		}
		if av := reItemAvail.FindStringSubmatch(block); av != nil {
			e.Status = strings.TrimSpace(av[1])
			e.Availability = clean(av[2])
			e.Period = periodFrom(e.Availability)
		}
		out = append(out, e)
	}
	return out
}

// periodFrom turns "Discontinued (June 2023 - May 2026)" into "2023-2026"
// and "Available to order since April 2026" into "2026-".
func periodFrom(s string) string {
	years := reYear.FindAllString(s, -1)
	switch {
	case len(years) >= 2:
		return years[0] + "-" + years[len(years)-1]
	case len(years) == 1:
		return years[0] + "-"
	}
	return ""
}

// Row is one label/value pair of a spec table, with its section headings.
type Row struct {
	Section    string `json:"section"`
	Subsection string `json:"subsection,omitempty"`
	Label      string `json:"label"`
	Value      string `json:"value"`
}

// ErrNotACarPage means the HTML lacks the expected spec tables.
var ErrNotACarPage = errors.New("page does not look like an EV Database car page (layout changed or error page)")

// Specs is the structured result of get_specs. Numbers that the site shows
// as whole numbers are ints; capacities and charge powers keep decimals.
// Fields are null when the site shows "No Data" or the label is missing.
type Specs struct {
	ID              int        `json:"id"`
	Slug            string     `json:"slug"`
	URL             string     `json:"url"`
	Name            string     `json:"name"`
	ModelYear       string     `json:"model_year,omitempty"`
	Period          string     `json:"period,omitempty"`
	NoLongerForSale bool       `json:"no_longer_for_sale"`
	Successor       *Successor `json:"successor,omitempty"`

	RealRangeCityColdKm     *int   `json:"real_range_city_cold_km"`
	RealRangeHighwayColdKm  *int   `json:"real_range_highway_cold_km"`
	RealRangeCombinedColdKm *int   `json:"real_range_combined_cold_km"`
	RealRangeCityMildKm     *int   `json:"real_range_city_mild_km"`
	RealRangeHighwayMildKm  *int   `json:"real_range_highway_mild_km"`
	RealRangeCombinedMildKm *int   `json:"real_range_combined_mild_km"`
	EVDBRangeKm             *int   `json:"evdb_range_km"`
	WLTPRangeKm             *int   `json:"wltp_range_km"`
	WLTPLabel               string `json:"wltp_label,omitempty"`
	EfficiencyWhPerKm       *int   `json:"efficiency_wh_per_km"`

	BatteryUseableKWh *float64 `json:"battery_useable_kwh"`
	BatteryNominalKWh *float64 `json:"battery_nominal_kwh"`

	ACChargePort        string   `json:"ac_charge_port,omitempty"`
	ACChargePowerKW     *float64 `json:"ac_charge_power_kw"`
	ACChargeTime        string   `json:"ac_charge_time,omitempty"`
	ACChargeSpeedKmh    *int     `json:"ac_charge_speed_kmh"`
	DCChargePort        string   `json:"dc_charge_port,omitempty"`
	DCChargePowerMaxKW  *float64 `json:"dc_charge_power_max_kw"`
	DCChargePower1080KW *float64 `json:"dc_charge_power_10_80_kw"`
	DCChargeTime        string   `json:"dc_charge_time,omitempty"`
	DCChargeSpeedKmh    *int     `json:"dc_charge_speed_kmh"`
	Preconditioning     *bool    `json:"battery_preconditioning"`

	TowHitchPossible  *bool  `json:"tow_hitch_possible"`
	TowingUnbrakedKg  *int   `json:"towing_weight_unbraked_kg"`
	TowingBrakedKg    *int   `json:"towing_weight_braked_kg"`
	VerticalLoadMaxKg *int   `json:"vertical_load_max_kg"`
	RoofLoadKg        *int   `json:"roof_load_kg"`
	WeightUnladenKg   *int   `json:"weight_unladen_kg"`
	CargoVolumeL      *int   `json:"cargo_volume_l"`
	CargoVolumeMaxL   *int   `json:"cargo_volume_max_l"`
	CargoVolumeFrunkL *int   `json:"cargo_volume_frunk_l"`
	HeatPump          *bool  `json:"heat_pump"`
	HeatPumpStandard  string `json:"heat_pump_standard_equipment,omitempty"`
	CarBody           string `json:"car_body,omitempty"`
	Segment           string `json:"segment,omitempty"`
	Seats             *int   `json:"seats"`
	Drive             string `json:"drive,omitempty"`

	AvailableToOrder map[string]string `json:"available_to_order,omitempty"`
	Price            map[string]string `json:"price,omitempty"`

	Raw []Row `json:"raw,omitempty"`

	// Cache metadata, filled in by the client.
	Source          string `json:"source,omitempty"`           // ev-database.org or wayback
	WaybackSnapshot string `json:"wayback_snapshot,omitempty"` // YYYYMMDDhhmmss of the archived copy
	SourceNote      string `json:"source_note,omitempty"`
	FetchedAt       string `json:"fetched_at,omitempty"`
	Stale           bool   `json:"stale,omitempty"`
	StaleNote       string `json:"stale_note,omitempty"`
}

// Successor is the "a new model is available" link on outdated pages.
type Successor struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// ParseRows returns all spec-table rows of a car page in page order.
func ParseRows(page string) []Row {
	m := reMainData.FindStringSubmatch(page)
	if m == nil {
		return nil
	}
	var rows []Row
	var sec, sub string
	for _, b := range reBlock.FindAllStringSubmatch(m[1], -1) {
		if b[1] != "" {
			head := clean(b[2])
			if b[1] == "2" {
				if hm := reSectionHead.FindStringSubmatch(head); hm != nil {
					head = hm[1] + hm[2]
				}
				sec, sub = head, ""
			} else {
				sub = head
			}
			continue
		}
		label := strings.TrimSuffix(clean(b[3]), "*")
		rows = append(rows, Row{Section: sec, Subsection: sub, Label: strings.TrimSpace(label), Value: clean(b[4])})
	}
	return rows
}

// ParseSpecs parses a car detail page.
func ParseSpecs(page string, id int, slug string) (*Specs, error) {
	rows := ParseRows(page)
	if len(rows) == 0 {
		return nil, ErrNotACarPage
	}
	s := &Specs{ID: id, Slug: slug, URL: carURL(id, slug), Raw: rows}
	if t := reTitle.FindStringSubmatch(page); t != nil {
		title := clean(t[1])
		if tp := reTitleParts.FindStringSubmatch(title); tp != nil {
			s.Name, s.ModelYear = strings.TrimSpace(tp[1]), tp[2]
			if yrs := reYear.FindAllString(tp[3], -1); len(yrs) > 0 {
				s.Period = periodFrom(tp[3])
			}
		} else {
			s.Name = strings.TrimSuffix(title, " - EV Database")
		}
	}
	if o := reOutdated.FindStringSubmatch(page); o != nil {
		s.NoLongerForSale = true
		if sm := reSuccessor.FindStringSubmatch(o[1]); sm != nil {
			if sid, err := strconv.Atoi(sm[1]); err == nil {
				s.Successor = &Successor{ID: sid, Title: clean(sm[3]), URL: carURL(sid, sm[2])}
			}
		}
	}

	get := func(sec, sub, label string) string {
		for _, r := range rows {
			if strings.HasPrefix(r.Section, sec) && (sub == "" || strings.HasPrefix(r.Subsection, sub)) && r.Label == label {
				return r.Value
			}
		}
		return ""
	}
	getPrefix := func(sec, sub, labelPrefix string) string {
		for _, r := range rows {
			if strings.HasPrefix(r.Section, sec) && strings.HasPrefix(r.Subsection, sub) && strings.HasPrefix(r.Label, labelPrefix) {
				return r.Value
			}
		}
		return ""
	}

	s.RealRangeCityColdKm = intVal(get("Real Range", "", "City - Cold Weather"))
	s.RealRangeHighwayColdKm = intVal(get("Real Range", "", "Highway - Cold Weather"))
	s.RealRangeCombinedColdKm = intVal(get("Real Range", "", "Combined - Cold Weather"))
	s.RealRangeCityMildKm = intVal(get("Real Range", "", "City - Mild Weather"))
	s.RealRangeHighwayMildKm = intVal(get("Real Range", "", "Highway - Mild Weather"))
	s.RealRangeCombinedMildKm = intVal(get("Real Range", "", "Combined - Mild Weather"))
	s.EVDBRangeKm = intVal(get("Energy Consumption", "EVDB Real Range", "Range"))
	s.EfficiencyWhPerKm = intVal(get("Energy Consumption", "EVDB Real Range", "Vehicle Consumption"))
	for _, r := range rows {
		if strings.HasPrefix(r.Section, "Energy Consumption") && strings.HasPrefix(r.Subsection, "WLTP Ratings") && r.Label == "Range" {
			s.WLTPRangeKm, s.WLTPLabel = intVal(r.Value), r.Subsection
			break
		}
	}

	s.BatteryUseableKWh = floatVal(get("Battery", "", "Useable Capacity"))
	s.BatteryNominalKWh = floatVal(get("Battery", "", "Nominal Capacity"))

	s.ACChargePort = textVal(get("Charging", "Home", "Charge Port"))
	s.ACChargePowerKW = floatVal(get("Charging", "Home", "Charge Power"))
	s.ACChargeTime = textVal(getPrefix("Charging", "Home", "Charge Time"))
	s.ACChargeSpeedKmh = intVal(get("Charging", "Home", "Charge Speed"))
	s.DCChargePort = textVal(get("Charging", "Fast Charging", "Charge Port"))
	s.DCChargePowerMaxKW = floatVal(get("Charging", "Fast Charging", "Charge Power (max)"))
	s.DCChargePower1080KW = floatVal(get("Charging", "Fast Charging", "Charge Power (10-80%)"))
	s.DCChargeTime = textVal(getPrefix("Charging", "Fast Charging", "Charge Time"))
	s.DCChargeSpeedKmh = intVal(get("Charging", "Fast Charging", "Charge Speed"))
	s.Preconditioning = boolVal(get("Charging", "Battery Preconditioning", "Preconditioning Possible"))

	s.TowHitchPossible = boolVal(get("Dimensions", "", "Tow Hitch Possible"))
	s.TowingUnbrakedKg = intVal(get("Dimensions", "", "Towing Weight Unbraked"))
	s.TowingBrakedKg = intVal(get("Dimensions", "", "Towing Weight Braked"))
	s.VerticalLoadMaxKg = intVal(get("Dimensions", "", "Vertical Load Max"))
	s.RoofLoadKg = intVal(get("Dimensions", "", "Roof Load"))
	s.WeightUnladenKg = intVal(get("Dimensions", "", "Weight Unladen (EU)"))
	s.CargoVolumeL = intVal(get("Dimensions", "", "Cargo Volume"))
	s.CargoVolumeMaxL = intVal(get("Dimensions", "", "Cargo Volume Max"))
	s.CargoVolumeFrunkL = intVal(get("Dimensions", "", "Cargo Volume Frunk"))

	s.HeatPump = boolVal(get("Miscellaneous", "", "Heat pump (HP)"))
	s.HeatPumpStandard = textVal(get("Miscellaneous", "", "HP Standard Equipment"))
	s.CarBody = textVal(get("Miscellaneous", "", "Car Body"))
	s.Segment = textVal(get("Miscellaneous", "", "Segment"))
	s.Seats = intVal(get("Miscellaneous", "", "Seats"))
	s.Drive = textVal(get("Performance", "", "Drive"))

	for _, r := range rows {
		switch {
		case r.Section == "Available to Order":
			if s.AvailableToOrder == nil {
				s.AvailableToOrder = map[string]string{}
			}
			s.AvailableToOrder[r.Label] = r.Value
		case r.Section == "Price":
			if s.Price == nil {
				s.Price = map[string]string{}
			}
			s.Price[r.Label] = r.Value
		}
	}
	if s.RealRangeCombinedColdKm == nil && s.WLTPRangeKm == nil && s.BatteryUseableKWh == nil {
		return nil, ErrNotACarPage
	}
	return s, nil
}

func missing(v string) bool {
	v = strings.TrimSpace(v)
	return v == "" || v == "-" || strings.EqualFold(v, "No Data") || strings.EqualFold(v, "n/a")
}

func textVal(v string) string {
	if missing(v) {
		return ""
	}
	return v
}

func floatVal(v string) *float64 {
	if missing(v) {
		return nil
	}
	n := reNumber.FindString(v)
	if n == "" {
		return nil
	}
	// reNumber only matches digits, commas and one decimal part, so this
	// cannot fail once the commas are gone.
	f, _ := strconv.ParseFloat(strings.ReplaceAll(n, ",", ""), 64)
	return &f
}

func intVal(v string) *int {
	f := floatVal(v)
	if f == nil {
		return nil
	}
	i := int(math.Round(*f))
	return &i
}

func boolVal(v string) *bool {
	v = strings.ToLower(strings.TrimSpace(v))
	var b bool
	switch {
	case strings.HasPrefix(v, "yes"):
		b = true
	case strings.HasPrefix(v, "no") && v != "no data":
		b = false
	default:
		return nil
	}
	return &b
}

// BlockCode extracts the "BLOCK-123" reference from a block page, if any.
func BlockCode(page string) string {
	return reBlockCode.FindString(page)
}

func carURL(id int, slug string) string {
	return BaseURL + "/car/" + strconv.Itoa(id) + "/" + slug
}
