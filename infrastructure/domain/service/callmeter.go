package service

import (
	"context"
	"sync"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// CallUsage is what a provider reported about one media, embedding, rerank,
// or search call. A nil counter was not reported.
type CallUsage struct {
	Input      *int
	MediaInput int // the image or audio part of Input
	CacheRead  *int
	CacheWrite *int
	Output     *int
	Total      *int
	Seconds    float64
	Searches   int
	CostUSD    *float64
}

// CallMeter collects the usage of one use-case call across the requests it
// takes: a batch sends several, a video job is asked about until it is done.
// The adapters that read the answers report here, so their ports keep
// answering only the work itself. A nil meter drops everything.
type CallMeter struct {
	mu   sync.Mutex
	sum  CallUsage
	job  CallUsage
	sent int
}

type callMeterKey struct{}

// WithCallMeter opens a meter for the provider requests made under ctx.
func WithCallMeter(ctx context.Context) (context.Context, *CallMeter) {
	m := &CallMeter{}
	return context.WithValue(ctx, callMeterKey{}, m), m
}

// CallMeterOf answers the meter ctx carries, nil when it carries none.
func CallMeterOf(ctx context.Context) *CallMeter {
	m, _ := ctx.Value(callMeterKey{}).(*CallMeter)
	return m
}

// Add counts the usage of one more request.
func (m *CallMeter) Add(u CallUsage) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sum = addUsage(m.sum, u)
}

// SetJob keeps the latest usage a job's status reported: each answer repeats
// the job's total, so the last one stands.
func (m *CallMeter) SetJob(u CallUsage) {
	if m == nil || u == (CallUsage{}) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.job = u
}

// Sent counts the bytes of a request body.
func (m *CallMeter) Sent(bytes int) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent += bytes
}

// Usage answers the total so far and how many bytes were sent.
func (m *CallMeter) Usage() (CallUsage, int) {
	if m == nil {
		return CallUsage{}, 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return addUsage(m.sum, m.job), m.sent
}

func addUsage(a, b CallUsage) CallUsage {
	return CallUsage{
		Input: addCount(a.Input, b.Input), MediaInput: a.MediaInput + b.MediaInput,
		CacheRead: addCount(a.CacheRead, b.CacheRead), CacheWrite: addCount(a.CacheWrite, b.CacheWrite),
		Output: addCount(a.Output, b.Output), Total: addCount(a.Total, b.Total),
		Seconds: a.Seconds + b.Seconds, Searches: a.Searches + b.Searches,
		CostUSD: addCount(a.CostUSD, b.CostUSD),
	}
}

func addCount[T int | float64](a, b *T) *T {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	sum := *a + *b
	return &sum
}

// Apply writes the usage onto a call's row. The token counters follow the
// ledger's convention: Input is the uncached part, and a total reported
// without a split is input when nothing else was counted.
func (u CallUsage) Apply(c *valueobject.ModelCall) {
	count := func(n *int) int {
		if n == nil || *n < 0 {
			return 0
		}
		return *n
	}
	c.RawUsage.Input, c.RawUsage.CacheRead, c.RawUsage.CacheWrite = u.Input, u.CacheRead, u.CacheWrite
	c.RawUsage.Output, c.RawUsage.Total = u.Output, u.Total
	c.CacheRead = min(count(u.CacheRead), count(u.Input))
	c.CacheWrite = min(count(u.CacheWrite), count(u.Input)-c.CacheRead)
	c.Input = count(u.Input) - c.CacheRead - c.CacheWrite
	c.Output = count(u.Output)
	if u.Input == nil && u.Total != nil {
		c.Input = max(0, count(u.Total)-c.Output)
	}
	c.MediaInput = min(max(0, u.MediaInput), c.Input)
	if u.Seconds > 0 {
		c.Units.Seconds = u.Seconds
	}
	if u.Searches > 0 {
		c.Units.Searches = u.Searches
	}
	if u.CostUSD != nil && *u.CostUSD >= 0 {
		c.CostUSD = u.CostUSD
	}
}
