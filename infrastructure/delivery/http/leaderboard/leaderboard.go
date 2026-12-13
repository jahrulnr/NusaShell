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
	Snapshot(ctx context.Context) (appleaderboard.Snapshot, error)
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
		snap, err := svc.Snapshot(c.Request.Context())
		if err != nil {
			transport.RespondError(c, err)
			return
		}
		c.JSON(http.StatusOK, snapshotJSON(snap, svc.Refreshing()))
	})
	api.POST("/leaderboard/refresh", func(c *gin.Context) {
		joined := svc.Start()
		c.JSON(http.StatusAccepted, gin.H{
			"joined":     joined,
			"refreshing": svc.Refreshing(),
		})
	})
}

// snapshotDTO is the GET wire shape. swebench, arena, and models are
// always arrays — empty is [], never null.
type snapshotDTO struct {
	Refreshing bool                         `json:"refreshing"`
	Sources    []sourceDTO                  `json:"sources"`
	Swebench   []valueobject.BenchmarkEntry `json:"swebench"`
	Arena      []valueobject.BenchmarkEntry `json:"arena"`
	Models     []modelDTO                   `json:"models"`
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
// score/source/harness/matchedDisplay describe the deciding match;
// swebench and arena carry each source's own matched entry for this row
// (swebench is model-level — identical on every effort row — while
// arena is this effort row's); candidates lists the rows an ambiguous
// match could have meant and is [] otherwise.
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
	Harness        string                       `json:"harness"`
	MatchedDisplay *string                      `json:"matchedDisplay"`
	Swebench       *swebenchMatchDTO            `json:"swebench"`
	Arena          *arenaMatchDTO               `json:"arena"`
	Candidates     []valueobject.BenchmarkEntry `json:"candidates"`
}

// swebenchMatchDTO is the model-level SWE-bench match: the score's
// harness and submit date ride along for display.
type swebenchMatchDTO struct {
	Score     float64 `json:"score"`
	Display   string  `json:"display"`
	Harness   string  `json:"harness"`
	Submitted string  `json:"submitted"`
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

func snapshotJSON(snap appleaderboard.Snapshot, refreshing bool) snapshotDTO {
	sources := make([]sourceDTO, 0, len(snap.Sources))
	for _, s := range snap.Sources {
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
	models := make([]modelDTO, 0, len(snap.Models))
	for _, m := range snap.Models {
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
			Harness:        m.Verdict.Harness,
			MatchedDisplay: matchedDisplay(m.Verdict.Match),
			Swebench:       swebenchMatch(m.Swebench),
			Arena:          arenaMatch(m.Arena),
			Candidates:     nonNilEntries(m.Verdict.Candidates),
		})
	}
	return snapshotDTO{
		Refreshing: refreshing,
		Sources:    sources,
		Swebench:   nonNilEntries(snap.Swebench),
		Arena:      nonNilEntries(snap.Arena),
		Models:     models,
	}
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

func swebenchMatch(e *valueobject.BenchmarkEntry) *swebenchMatchDTO {
	if e == nil {
		return nil
	}
	return &swebenchMatchDTO{
		Score:     e.Score,
		Display:   e.ModelDisplay,
		Harness:   e.Agent,
		Submitted: e.Submitted,
	}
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
