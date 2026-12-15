package service

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// DecisionModelService asks a decision model one choice question about a
// state. It picks one of the caller's options; it never answers prose.
type DecisionModelService interface {
	Choose(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, q valueobject.ChoiceQuestion) (valueobject.ChoiceAnswer, error)
}
