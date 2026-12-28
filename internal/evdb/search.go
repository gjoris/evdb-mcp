package evdb

import (
	"sort"
	"strings"
	"unicode"
)

// Hit is a search result.
type Hit struct {
	IndexEntry
	Score float64 `json:"score"`
}

// Abbreviations used in EV Database titles, expanded both ways.
var aliases = map[string][]string{
	"er":   {"extended", "range"},
	"lr":   {"long", "range"},
	"sr":   {"standard", "range"},
	"awd":  {"all", "wheel", "drive", "4wd", "dual", "motor"},
	"4wd":  {"awd"},
	"rwd":  {"rear", "wheel", "drive", "2wd"},
	"fwd":  {"front", "wheel", "drive", "2wd"},
	"2wd":  {"rwd", "fwd"},
	"vw":   {"volkswagen"},
	"merc": {"mercedes"},
}

func tokens(s string) []string {
	s = strings.ToLower(s)
	return strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func titleTokens(e IndexEntry) map[string]bool {
	set := map[string]bool{}
	for _, t := range tokens(e.Title + " " + e.ModelYear + " " + e.Period) {
		set[t] = true
		for _, a := range aliases[t] {
			set[a] = true
		}
	}
	// "volkswagen id 3" should match "id3" and vice versa.
	ts := tokens(e.Title)
	for i := 0; i+1 < len(ts); i++ {
		set[ts[i]+ts[i+1]] = true
	}
	return set
}

func tokenScore(q string, set map[string]bool) float64 {
	if set[q] {
		return 1
	}
	best := 0.0
	for t := range set {
		switch {
		case len(q) >= 2 && strings.HasPrefix(t, q):
			best = max(best, 0.8)
		case len(q) >= 3 && strings.Contains(t, q):
			best = max(best, 0.6)
		case len(q) >= 4 && len(t) >= 4 && editDistance(q, t) <= 1:
			best = max(best, 0.5)
		}
	}
	return best
}

// Search ranks index entries against a free-text query.
func Search(idx []IndexEntry, query string, limit int) []Hit {
	q := tokens(query)
	if len(q) == 0 {
		return nil
	}
	if limit <= 0 {
		limit = 10
	}
	var hits []Hit
	for _, e := range idx {
		set := titleTokens(e)
		total, matched := 0.0, 0
		for _, t := range q {
			s := tokenScore(t, set)
			total += s
			if s > 0 {
				matched++
			}
		}
		if matched == 0 {
			continue
		}
		score := total / float64(len(q))
		// Prefer titles without many extra words.
		score -= 0.01 * float64(max(0, len(tokens(e.Title))-len(q)))
		if score < 0.45 {
			continue
		}
		hits = append(hits, Hit{IndexEntry: e, Score: float64(int(score*1000)) / 1000})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Period > hits[j].Period // newer first
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

func editDistance(a, b string) int {
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(b)-len(a) > 1 {
		return 2
	}
	prev := make([]int, len(a)+1)
	cur := make([]int, len(a)+1)
	for i := range prev {
		prev[i] = i
	}
	for j := 1; j <= len(b); j++ {
		cur[0] = j
		for i := 1; i <= len(a); i++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[i] = min(prev[i]+1, cur[i-1]+1, prev[i-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(a)]
}
