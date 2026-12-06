// Package corerank is the rerank family: the /rerank surface OpenRouter and
// compatible hosts share. One call scores every document against the query,
// and the scores come back aligned with the documents by index.
package corerank

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
)

type Service struct{ c *coremedia.Client }

func New(c *coremedia.Client) *Service { return &Service{c: c} }

// Rerank scores each document against query on the model's rerank surface.
// The answer must score every document exactly once: a missing, repeated, or
// out-of-range index, or a score that is not a number, is refused rather than
// guessed at.
func (s *Service) Rerank(ctx context.Context, prov *aggregate.Provider, model entity.Model, query string, documents []string) ([]float64, error) {
	style := model.WireStyle(prov.Style())
	if style != enum.StyleCompletion && style != enum.StyleResponses {
		return nil, apperror.New(400, "this model's surface cannot rerank — the rerank role needs a provider with a compatible /rerank endpoint", nil)
	}
	body, err := coremedia.JSON(struct {
		Model     string   `json:"model"`
		Query     string   `json:"query"`
		Documents []string `json:"documents"`
		TopN      int      `json:"top_n"`
	}{model.ID(), query, documents, len(documents)})
	if err != nil {
		return nil, err
	}
	resp, err := s.c.Do(ctx, prov, coremedia.Request{
		Method: http.MethodPost, Path: "rerank", Body: body, ContentType: "application/json",
		Style: style, Log: "rerank",
	})
	if err != nil {
		return nil, err
	}
	if err := coremedia.EnvelopeError(resp.Body); err != nil {
		return nil, err
	}
	var got struct {
		Results []struct {
			Index          *int     `json:"index"`
			RelevanceScore *float64 `json:"relevance_score"`
		} `json:"results"`
	}
	if err := json.Unmarshal(resp.Body, &got); err != nil {
		return nil, apperror.New(502, "malformed upstream body", err)
	}
	if len(got.Results) != len(documents) {
		return nil, apperror.New(502, "the provider answered a different number of scores", nil)
	}
	// Hosts answer in any order and may echo the documents; only the index
	// and the score matter. Equal counts with no repeated index cover every
	// document once.
	scores := make([]float64, len(documents))
	seen := make([]bool, len(documents))
	for _, r := range got.Results {
		if r.Index == nil || r.RelevanceScore == nil {
			return nil, apperror.New(502, "the provider answered a score without its index or value", nil)
		}
		at := *r.Index
		if at < 0 || at >= len(documents) || seen[at] {
			return nil, apperror.New(502, "the provider answered an index that is out of range or repeated", nil)
		}
		seen[at] = true
		scores[at] = *r.RelevanceScore
	}
	return scores, nil
}
