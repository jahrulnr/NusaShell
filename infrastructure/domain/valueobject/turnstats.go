package valueobject

import "time"

// TurnStats is what one completed turn measured, kept on the reply that
// closed it: how long the turn ran, tool calls and waits included, the
// span its visible answer text arrived over, and the estimated tokens of
// that text. Both runtimes measure it the same way — provider token
// counts also hold reasoning and tool arguments, and some agents report
// none. The zero value means not recorded.
type TurnStats struct {
	DurationMS   int64
	AnswerTokens int
	// OutputSpanMS is the first-to-last visible answer-text update
	// latency the speed estimate divides by; 0 means no measurable span —
	// a single update or a runtime that cannot time its stream.
	OutputSpanMS int64
}

// NewTurnStats estimates the answer tokens as bytes/4, the heuristic of
// Conversation.EstimatedTokens. A recorded turn lasts at least 1 ms; a
// span that cannot be measured clamps to 0.
func NewTurnStats(d time.Duration, answerBytes int, outputSpanMS int64) TurnStats {
	return TurnStats{DurationMS: max(d.Milliseconds(), 1), AnswerTokens: answerBytes / 4, OutputSpanMS: max(outputSpanMS, 0)}
}

func (s TurnStats) IsZero() bool { return s == TurnStats{} }
