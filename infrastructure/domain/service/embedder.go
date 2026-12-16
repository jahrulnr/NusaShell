package service

import "context"

// Embedder makes vectors on the embedding role's model. model names it so
// vectors from another model are not compared; an empty model with no
// error means no embedding model is set.
type Embedder interface {
	Embed(ctx context.Context, texts []string, purpose EmbedPurpose) (vectors [][]float32, model string, err error)
}
