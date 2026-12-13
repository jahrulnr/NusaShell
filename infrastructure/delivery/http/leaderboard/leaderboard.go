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

// modelDTO flattens one configured model's verdict: tier/reason/score/
// source/harness describe the deciding match (all empty on override or
// no match), while swebench/arena carry each source's own matched score.
type modelDTO struct {
	ProviderID   string                       `json:"providerId"`
	ProviderName string                       `json:"providerName"`
	ModelID      string                       `json:"modelId"`
	ModelName    string                       `json:"modelName"`
	Tier         string                       `json:"tier"`
	Reason       string                       `json:"reason"`
	Score        *float64                     `json:"score"`
	Source       *valueobject.BenchmarkSource `json:"source"`
	Harness      string                       `json:"harness"`
	Swebench     *float64                     `json:"swebench"`
	Arena        *float64                     `json:"arena"`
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
		models = append(models, modelDTO{
			ProviderID:   m.ProviderID,
			ProviderName: m.ProviderName,
			ModelID:      m.ModelID,
			ModelName:    m.ModelName,
			Tier:         m.Verdict.Tier.String(),
			Reason:       m.Verdict.Reason.String(),
			Score:        m.Verdict.Score,
			Source:       m.Verdict.Source,
			Harness:      m.Verdict.Harness,
			Swebench:     m.Swebench,
			Arena:        m.Arena,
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
