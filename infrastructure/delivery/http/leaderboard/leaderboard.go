// Package leaderboard is the transport for the owner's Leaderboard page:
// the cached benchmark snapshot over GET /api/leaderboard and the refresh
// trigger over POST /api/leaderboard/refresh. It parses, calls the
// application, and renders camelCase JSON — the domain verdict is mapped
// to the wire shape here, never on domain types.
package leaderboard

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	appleaderboard "github.com/jahrulnr/nusashell/application/leaderboard"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Service is the leaderboard use case the transport calls.
// *appleaderboard.Service satisfies it.
type Service interface {
	Page(ctx context.Context, q appleaderboard.Query) (appleaderboard.Page, error)
	Start() bool
	Refreshing() bool
}

// Register mounts the leaderboard routes under /api. A nil service
// registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	api.GET("/leaderboard", func(c *gin.Context) {
		tab := c.Query("tab")
		if tab != "" && tab != "mine" && tab != "arena" {
			transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "tab must be mine or arena")
			return
		}
		mapped := c.Query("mapped")
		if tab == "arena" {
			if mapped != "" && mapped != "all" {
				transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "mapped applies to the mine tab only")
				return
			}
		} else if mapped != "" && mapped != "all" && mapped != "mapped" && mapped != "unmapped" {
			transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "mapped must be all, mapped, or unmapped")
			return
		}
		// sort is arena-only; absent or empty means cache order, one
		// occurrence at most.
		sorts, hasSort := c.GetQueryArray("sort")
		sort := ""
		if hasSort && (len(sorts) > 1 || sorts[0] != "") && tab != "arena" {
			transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "sort applies to the arena tab only")
			return
		}
		if hasSort {
			if len(sorts) != 1 || (sorts[0] != "" && sorts[0] != "cache" && sorts[0] != "rating" && sorts[0] != "rating-asc") {
				transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "sort must be cache, rating, or rating-asc")
				return
			}
			sort = sorts[0]
		}
		// tier repeats on the mine tab (the default); every value parses
		// through the domain's tier set — "unknown" included — and an
		// empty value or a comma list is invalid.
		var tiers []valueobject.Tier
		if raw, hasTier := c.GetQueryArray("tier"); hasTier {
			if tab == "arena" {
				transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "tier applies to the mine tab only")
				return
			}
			tiers = make([]valueobject.Tier, 0, len(raw))
			for _, v := range raw {
				tier, ok := valueobject.ParseTier(v)
				if !ok {
					transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "tier must be frontier, mid, small, or unknown")
					return
				}
				tiers = append(tiers, tier)
			}
		}
		offset, limit, ok := transport.ParsePageParams(c, 50, 200)
		if !ok {
			return
		}
		page, err := svc.Page(c.Request.Context(), appleaderboard.Query{
			Tab: tab, Q: c.Query("q"), Mapped: mapped, Sort: sort, Tiers: tiers, Offset: offset, Limit: limit,
		})
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(http.StatusOK, pageJSON(page, offset, limit, svc.Refreshing()))
	})
	api.POST("/leaderboard/refresh", func(c *gin.Context) {
		joined := svc.Start()
		c.JSON(http.StatusAccepted, gin.H{
			"joined":     joined,
			"refreshing": svc.Refreshing(),
		})
	})
}

// pageDTO is the GET wire shape: the cache status and counts beside one
// tab's page. models and arena are always arrays — the active tab's page
// rows, [] on the other.
type pageDTO struct {
	Refreshing bool                         `json:"refreshing"`
	Sources    []sourceDTO                  `json:"sources"`
	Tab        string                       `json:"tab"`
	Page       pageMetaDTO                  `json:"page"`
	Counts     countsDTO                    `json:"counts"`
	Models     []modelDTO                   `json:"models"`
	Arena      []valueobject.BenchmarkEntry `json:"arena"`
}

type pageMetaDTO struct {
	Offset  int  `json:"offset"`
	Limit   int  `json:"limit"`
	Total   int  `json:"total"`
	HasMore bool `json:"hasMore"`
}

type countsDTO struct {
	Mine     int `json:"mine"`
	Mapped   int `json:"mapped"`
	Unmapped int `json:"unmapped"`
	Arena    int `json:"arena"`
}

type sourceDTO struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	SourceURL    string  `json:"sourceUrl"`
	FetchedAt    *string `json:"fetchedAt"`
	UpstreamDate string  `json:"upstreamDate"`
	LastError    string  `json:"lastError"`
	LastErrorAt  *string `json:"lastErrorAt"`
}

// modelDTO is one provider row's leaderboard verdict. tier/reason/
// score/source/matchedDisplay describe the deciding match; arena carries
// the source's own matched entry for this row; candidates lists the rows
// an ambiguous match could have meant and is [] otherwise.
type modelDTO struct {
	ProviderID     string                       `json:"providerId"`
	ProviderName   string                       `json:"providerName"`
	ModelID        string                       `json:"modelId"`
	ModelName      string                       `json:"modelName"`
	Effort         string                       `json:"effort"`
	Tier           string                       `json:"tier"`
	Reason         string                       `json:"reason"`
	Source         *valueobject.BenchmarkSource `json:"source"`
	Score          *float64                     `json:"score"`
	MatchedDisplay *string                      `json:"matchedDisplay"`
	Arena          *arenaMatchDTO               `json:"arena"`
	Candidates     []valueobject.BenchmarkEntry `json:"candidates"`
}

// arenaMatchDTO is the effort row's Arena match. ratingLower,
// ratingUpper, and voteCount are display-only — they never feed the
// tier decision, which reads the point estimate alone.
type arenaMatchDTO struct {
	Rating      float64  `json:"rating"`
	Display     string   `json:"display"`
	RatingLower *float64 `json:"ratingLower"`
	RatingUpper *float64 `json:"ratingUpper"`
	VoteCount   *int     `json:"voteCount"`
}

func pageJSON(page appleaderboard.Page, offset, limit int, refreshing bool) pageDTO {
	sources := make([]sourceDTO, 0, len(page.Sources))
	for _, s := range page.Sources {
		sources = append(sources, sourceDTO{
			ID:           s.ID.String(),
			Name:         s.Name,
			SourceURL:    s.SourceURL,
			FetchedAt:    rfc3339(s.FetchedAt),
			UpstreamDate: s.UpstreamDate,
			LastError:    s.LastError,
			LastErrorAt:  rfc3339(s.LastErrorAt),
		})
	}
	arena := []valueobject.BenchmarkEntry{}
	models := []modelDTO{}
	rows := 0
	if page.Tab == "arena" {
		arena = nonNilEntries(page.Arena)
		rows = len(page.Arena)
	} else {
		models = modelsJSON(page.Models)
		rows = len(page.Models)
	}
	return pageDTO{
		Refreshing: refreshing,
		Sources:    sources,
		Tab:        page.Tab,
		Page: pageMetaDTO{
			Offset:  offset,
			Limit:   limit,
			Total:   page.Total,
			HasMore: offset+rows < page.Total,
		},
		Counts: countsDTO{
			Mine:     page.Counts.Mine,
			Mapped:   page.Counts.Mapped,
			Unmapped: page.Counts.Unmapped,
			Arena:    page.Counts.Arena,
		},
		Models: models,
		Arena:  arena,
	}
}

func modelsJSON(in []appleaderboard.ModelBenchmark) []modelDTO {
	models := make([]modelDTO, 0, len(in))
	for _, m := range in {
		effort := "default"
		if m.Effort != "" {
			effort = m.Effort.String()
		}
		models = append(models, modelDTO{
			ProviderID:     m.ProviderID,
			ProviderName:   m.ProviderName,
			ModelID:        m.ModelID,
			ModelName:      m.ModelName,
			Effort:         effort,
			Tier:           m.Verdict.Tier.String(),
			Reason:         m.Verdict.Reason.String(),
			Score:          m.Verdict.Score,
			Source:         m.Verdict.Source,
			MatchedDisplay: matchedDisplay(m.Verdict.Match),
			Arena:          arenaMatch(m.Arena),
			Candidates:     nonNilEntries(m.Verdict.Candidates),
		})
	}
	return models
}

// matchedDisplay is the upstream display the deciding match used;
// null when the verdict matched nothing single — none or ambiguous.
func matchedDisplay(e *valueobject.BenchmarkEntry) *string {
	if e == nil {
		return nil
	}
	display := e.ModelDisplay
	return &display
}

func arenaMatch(e *valueobject.BenchmarkEntry) *arenaMatchDTO {
	if e == nil {
		return nil
	}
	return &arenaMatchDTO{
		Rating:      e.Score,
		Display:     e.ModelDisplay,
		RatingLower: e.RatingLower,
		RatingUpper: e.RatingUpper,
		VoteCount:   e.VoteCount,
	}
}

func nonNilEntries(in []valueobject.BenchmarkEntry) []valueobject.BenchmarkEntry {
	if in == nil {
		return []valueobject.BenchmarkEntry{}
	}
	return in
}

// rfc3339 renders a cache timestamp; the zero time is null on the wire.
func rfc3339(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	s := t.Format(time.RFC3339)
	return &s
}
