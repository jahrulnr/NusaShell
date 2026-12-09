// Package coredecision is the decision family: the System One dialect,
// where a decision model picks one of the caller's options instead of
// writing text. OpenRouter serves it as its Decisions API at
// /api/alpha/decisions; every other host answers {endpoint}/systemone.
// The guard is its consumer.
package coredecision

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
)

// answerKey is the one question key every request carries; the response
// answers under the same key.
const answerKey = "answer"

// question is the wire shape of one choice question on the Decisions API.
type question struct {
	Type         string            `json:"type"`
	Instructions string            `json:"instructions"`
	Criteria     map[string]string `json:"criteria"`
}

type Service struct{ c *coremedia.Client }

func New(c *coremedia.Client) *Service { return &Service{c: c} }

var _ dservice.DecisionModelService = (*Service)(nil)

// Choose asks the model to pick one of q.Criteria's options about q.State.
// The call speaks the System One dialect: OpenRouter's Decisions API for
// an OpenRouter provider, {endpoint}/systemone for any other host that
// speaks it. A model pinned to a surface that is neither completion nor
// responses cannot carry the call. The answer is a choice key with its
// confidence — a refusal, a missing answer, or a pick the question never
// offered is an error, never a guess.
func (s *Service) Choose(ctx context.Context, prov *aggregate.Provider, model entity.Model, q valueobject.ChoiceQuestion) (valueobject.ChoiceAnswer, error) {
	style := model.WireStyle(prov.Style())
	if style != enum.StyleCompletion && style != enum.StyleResponses {
		return valueobject.ChoiceAnswer{}, apperror.New(400, "this model's surface cannot reach a decisions endpoint", nil)
	}
	// OpenRouter's Decisions API lives host-absolutely at
	// /api/alpha/decisions; every other System One host answers the
	// relative "systemone" joined onto its endpoint base.
	path := "systemone"
	if enum.OpenRouter.MatchesEndpoint(prov.Endpoint()) {
		path = "/api/alpha/decisions"
	}
	body, err := coremedia.JSON(struct {
		Model     string              `json:"model"`
		State     any                 `json:"state"`
		Questions map[string]question `json:"questions"`
	}{model.ID(), q.State, map[string]question{
		answerKey: {Type: "choice", Instructions: q.Instructions, Criteria: q.Criteria},
	}})
	if err != nil {
		return valueobject.ChoiceAnswer{}, err
	}
	resp, err := s.c.Do(ctx, prov, coremedia.Request{
		Method: http.MethodPost, Path: path, Body: body, ContentType: "application/json",
		Style: style, Log: "decision",
	})
	if err != nil {
		return valueobject.ChoiceAnswer{}, err
	}
	if err := coremedia.EnvelopeError(resp.Body); err != nil {
		return valueobject.ChoiceAnswer{}, err
	}
	var got struct {
		Model   string `json:"model"`
		Answers map[string]struct {
			Type          string             `json:"type"`
			Choice        string             `json:"choice"`
			Confidence    *float64           `json:"confidence"`
			Probabilities map[string]float64 `json:"probabilities"`
		} `json:"answers"`
		Usage *struct {
			InputTokens  int      `json:"input_tokens"`
			OutputTokens int      `json:"output_tokens"`
			Cost         *float64 `json:"cost"`
			Details      *struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(resp.Body, &got); err != nil {
		return valueobject.ChoiceAnswer{}, apperror.New(502, "malformed upstream body", err)
	}
	ans, ok := got.Answers[answerKey]
	if !ok {
		return valueobject.ChoiceAnswer{}, apperror.New(502, "the decision model did not answer the question", nil)
	}
	out := valueobject.ChoiceAnswer{Model: got.Model}
	if out.Model == "" {
		out.Model = model.ID()
	}
	if got.Usage != nil {
		cached := 0
		if got.Usage.Details != nil {
			cached = max(got.Usage.Details.CachedTokens, 0)
		}
		if u, uerr := valueobject.NewUsage(max(got.Usage.InputTokens-cached, 0), cached, 0, max(got.Usage.OutputTokens, 0)); uerr == nil {
			out.Usage = u
		}
		out.CostUSD = got.Usage.Cost
	}
	switch ans.Type {
	case "refusal":
		out.Refused = true
	case "choice":
		if _, offered := q.Criteria[ans.Choice]; !offered {
			return valueobject.ChoiceAnswer{}, apperror.New(502, "the decision model picked an option it was not offered", nil)
		}
		out.Choice = ans.Choice
		out.Probabilities = ans.Probabilities
		out.Confidence = ans.Confidence
		if out.Confidence == nil {
			if p, ok := ans.Probabilities[ans.Choice]; ok {
				v := p
				out.Confidence = &v
			}
		}
	default:
		return valueobject.ChoiceAnswer{}, apperror.New(502, "the decision model did not answer the question", nil)
	}
	return out, nil
}
