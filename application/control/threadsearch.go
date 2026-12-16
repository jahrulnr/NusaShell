package appcontrol

import (
	"context"

	"github.com/jahrulnr/nusashell/application/threadsearch"
)

// ThreadSearcher adds meaning matches to Search on top of the word pass.
type ThreadSearcher interface {
	// Meaning embeds the query and returns the indexed messages whose
	// vectors clear the cosine threshold, best first. model is "" when no
	// embedding model is set; an error means meaning search cannot run.
	Meaning(ctx context.Context, query string, conversationIDs []string) (model string, hits []threadsearch.Scored, err error)
}

// UseThreadSearch wires meaning search into Search; nil keeps word
// search alone.
func (a *App) UseThreadSearch(s ThreadSearcher) { a.search = s }
