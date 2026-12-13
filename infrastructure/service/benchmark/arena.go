package benchmark

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// DefaultArenaURL is the Hugging Face Datasets Server root; the fetcher
// appends /filter for the official lmarena-ai/leaderboard-dataset.
const DefaultArenaURL = "https://datasets-server.huggingface.co"

const (
	arenaPageSize = 100
	// arenaPageCap bounds pagination: the overall split is hundreds of
	// rows; ten times the observed size is already absurd.
	arenaPageCap = 50
	arenaBodyCap = 8 << 20
)

// Arena fetches the official LMArena leaderboard dataset through the
// Hugging Face Datasets Server filter API — Text config, latest split,
// overall category — paging until the rows are exhausted. baseURL is the
// server root so tests point it at an httptest server.
type Arena struct {
	baseURL string
	client  *http.Client
}

func NewArena(baseURL string, client *http.Client) *Arena {
	if baseURL == "" {
		baseURL = DefaultArenaURL
	}
	return &Arena{baseURL: strings.TrimRight(baseURL, "/"), client: client}
}

type arenaPage struct {
	Rows []struct {
		Row struct {
			ModelName          string  `json:"model_name"`
			Rating             float64 `json:"rating"`
			LeaderboardPublish string  `json:"leaderboard_publish_date"`
		} `json:"row"`
	} `json:"rows"`
	NumRowsTotal int  `json:"num_rows_total"`
	Partial      bool `json:"partial"`
}

// Fetch pages the filter endpoint and emits one BenchmarkEntry per row.
// partial=true means the server answered a truncated page — that is a
// failed fetch, never a short leaderboard. An empty result set with
// partial=false is a valid fetch of zero entries.
func (a *Arena) Fetch(ctx context.Context) (valueobject.FetchedBenchmark, error) {
	entries := make([]valueobject.BenchmarkEntry, 0)
	upstream := ""
	for offset, page := 0, 0; page < arenaPageCap; page++ {
		body, err := get(ctx, a.client, a.pageURL(offset), arenaBodyCap)
		if err != nil {
			return valueobject.FetchedBenchmark{}, err
		}
		var p arenaPage
		if err := json.Unmarshal(body, &p); err != nil {
			return valueobject.FetchedBenchmark{}, fmt.Errorf("arena: decode page at offset %d: %w", offset, err)
		}
		if p.Partial {
			return valueobject.FetchedBenchmark{}, fmt.Errorf("arena: partial page at offset %d", offset)
		}
		for _, r := range p.Rows {
			if r.Row.LeaderboardPublish > upstream {
				upstream = r.Row.LeaderboardPublish
			}
			entries = append(entries, valueobject.BenchmarkEntry{
				Source:       valueobject.SourceArena,
				ModelDisplay: r.Row.ModelName,
				Key:          valueobject.NameKey(r.Row.ModelName),
				Score:        r.Row.Rating,
			})
		}
		offset += len(p.Rows)
		if len(p.Rows) < arenaPageSize || (p.NumRowsTotal > 0 && offset >= p.NumRowsTotal) {
			return valueobject.FetchedBenchmark{Entries: entries, UpstreamDate: upstream}, nil
		}
	}
	return valueobject.FetchedBenchmark{}, fmt.Errorf("arena: filter did not exhaust within %d pages", arenaPageCap)
}

func (a *Arena) pageURL(offset int) string {
	q := url.Values{}
	q.Set("dataset", "lmarena-ai/leaderboard-dataset")
	q.Set("config", "text")
	q.Set("split", "latest")
	q.Set("where", `"category"='overall'`)
	q.Set("offset", strconv.Itoa(offset))
	q.Set("length", strconv.Itoa(arenaPageSize))
	return a.baseURL + "/filter?" + q.Encode()
}
