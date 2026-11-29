package service

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// WatchProbe runs one watcher check: a shell command in dir, or a GET of a
// URL. It never fails as a call — a check that could not run says so in the
// result's Err.
type WatchProbe interface {
	Probe(ctx context.Context, check enum.WatchCheck, target, dir string) valueobject.WatchResult
}
