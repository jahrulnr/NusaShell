package service

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// BenchmarkFetcher is one leaderboard source's fetch leg: pull the
// upstream data and normalize it into entries. Parsing the wire shape into
// BenchmarkEntry — including which rows count as a single model's score —
// is the adapter's job; deciding what the entries mean is the domain's.
type BenchmarkFetcher interface {
	Fetch(ctx context.Context) (valueobject.FetchedBenchmark, error)
}
