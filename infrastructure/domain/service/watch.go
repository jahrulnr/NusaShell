package service

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// WatchProbe runs one code-declared watcher check: a direct TCP dial or an
// HTTP GET. It never fails as a call — a check that could not determine its
// result says so in the result's Err.
type WatchProbe interface {
	Probe(ctx context.Context, check enum.WatchCheck, target string) valueobject.WatchResult
}
