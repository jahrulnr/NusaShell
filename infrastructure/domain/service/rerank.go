package service

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
)

// RerankModelService scores documents against a query on a rerank model:
// one finite score per document, aligned with documents by index, where a
// higher score ranks first. The scores are the provider's relevance values,
// not probabilities.
type RerankModelService interface {
	Rerank(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, query string, documents []string) ([]float64, error)
}
