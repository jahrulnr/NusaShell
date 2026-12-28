package valueobject

import "time"

// TurnStats is what one completed turn measured, kept on the reply that
// closed it: how long the turn ran, tool calls and waits included, the
// tokens the model generated, and the time the model had the work. Both
// runtimes mean the same by it, so their speeds compare: OutputTokens over
// ModelMS. The zero value means not recorded.
type TurnStats struct {
	DurationMS int64
	// OutputTokens is everything the model generated — reasoning, tool
	// arguments, and answer text — as reported, or estimated from the
	// streamed bytes when no usable report came.
	OutputTokens int
	// ModelMS is the turn without its tool runs and owner waits: the sum of
	// the provider requests, or an agent turn less its local work. The wait
	// for the first token counts, because hidden reasoning happens in it.
	// 0 means not measured, and no speed can be derived.
	ModelMS int64
}

// NewTurnStats records a turn. A recorded turn lasts at least 1 ms; a model
// time that cannot be measured clamps to 0.
func NewTurnStats(d time.Duration, outputTokens int, modelMS int64) TurnStats {
	return TurnStats{DurationMS: max(d.Milliseconds(), 1), OutputTokens: outputTokens, ModelMS: max(modelMS, 0)}
}

func (s TurnStats) IsZero() bool { return s == TurnStats{} }
