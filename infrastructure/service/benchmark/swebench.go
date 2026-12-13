package benchmark

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// DefaultSwebenchURL is the official leaderboard data file, served from
// the swe-bench.github.io repository (default branch master).
const DefaultSwebenchURL = "https://raw.githubusercontent.com/SWE-bench/swe-bench.github.io/master/data/leaderboards.json"

// swebenchCap bounds the ~4 MB leaderboard document with headroom.
const swebenchCap = 16 << 20

// Swebench fetches the official SWE-bench leaderboards JSON and keeps
// only the Verified split. rawURL is the document's URL — a file, not a
// server root — so tests point it at an httptest handler directly.
type Swebench struct {
	rawURL string
	client *http.Client
}

func NewSwebench(rawURL string, client *http.Client) *Swebench {
	if rawURL == "" {
		rawURL = DefaultSwebenchURL
	}
	return &Swebench{rawURL: rawURL, client: client}
}

type swebenchDoc struct {
	Leaderboards []struct {
		Name    string          `json:"name"`
		Results []swebenchEntry `json:"results"`
	} `json:"leaderboards"`
}

type swebenchEntry struct {
	Agent        string   `json:"agent"`
	ModelDisplay string   `json:"model_display"`
	Resolved     float64  `json:"resolved"`
	Date         string   `json:"date"`
	Tags         []string `json:"tags"`
}

// Fetch downloads the document and emits one BenchmarkEntry per
// single-model Verified result. Entries that are not a score for one
// named model — an undisclosed model, a "Multiple" display, or several
// distinct Model: tags — are dropped here because only the wire shape
// (tags, display) can tell; key grouping is the domain's dedupe.
func (s *Swebench) Fetch(ctx context.Context) (valueobject.FetchedBenchmark, error) {
	body, err := getWithRetry(ctx, s.client, s.rawURL, swebenchCap)
	if err != nil {
		return valueobject.FetchedBenchmark{}, fmt.Errorf("swebench: %w", err)
	}
	var doc swebenchDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return valueobject.FetchedBenchmark{}, fmt.Errorf("swebench: decode document: %w", err)
	}
	entries := make([]valueobject.BenchmarkEntry, 0)
	upstream := ""
	for i := range doc.Leaderboards {
		lb := &doc.Leaderboards[i]
		if lb.Name != "Verified" {
			continue
		}
		for _, r := range lb.Results {
			if r.Date > upstream {
				upstream = r.Date
			}
			if !singleModelScore(r) {
				continue
			}
			entries = append(entries, valueobject.BenchmarkEntry{
				Source:       valueobject.SourceSwebench,
				ModelDisplay: r.ModelDisplay,
				Key:          valueobject.NameKey(r.ModelDisplay),
				Score:        r.Resolved,
				Agent:        r.Agent,
				Submitted:    r.Date,
			})
		}
	}
	return valueobject.FetchedBenchmark{Entries: entries, UpstreamDate: upstream}, nil
}

// singleModelScore reports whether a Verified result is attributable to
// one named model: a real display name (not "Multiple"/"Undisclosed") and
// at most one distinct Model: tag.
func singleModelScore(r swebenchEntry) bool {
	display := strings.TrimSpace(r.ModelDisplay)
	if display == "" || display == "Multiple" || display == "Undisclosed" {
		return false
	}
	models := make(map[string]bool)
	for _, tag := range r.Tags {
		if name, ok := strings.CutPrefix(tag, "Model:"); ok {
			models[strings.TrimSpace(name)] = true
		}
	}
	return len(models) <= 1
}
