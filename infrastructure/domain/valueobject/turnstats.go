package valueobject

import "time"

// TurnStats is what one completed turn measured, kept on the reply that
// closed it: how long the turn ran, tool calls and waits included, and the
// estimated tokens of the answer text it showed. Both runtimes measure it
// the same way — provider token counts also hold reasoning and tool
// arguments, and some agents report none. The zero value means not recorded.
type TurnStats struct {
	DurationMS   int64
	AnswerTokens int
}

// NewTurnStats estimates the answer tokens as bytes/4, the heuristic of
// Conversation.EstimatedTokens. A recorded turn lasts at least 1 ms.
func NewTurnStats(d time.Duration, answerBytes int) TurnStats {
	return TurnStats{DurationMS: max(d.Milliseconds(), 1), AnswerTokens: answerBytes / 4}
}

func (s TurnStats) IsZero() bool { return s == TurnStats{} }
