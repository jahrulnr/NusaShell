package job

import "context"

// answerSurfaceKey carries the turn's answer-surface verdict: whether a
// surface exists that can show the owner a question and carry their answer
// back. LiveActivity is a subscriber, not an answer surface — its fanout
// handler is non-nil even when no socket admitted the turn and TurnSurface
// opened nothing, so the job records the pre-fanout verdict on the turn's
// context and ask_owner reads it instead of mistaking observability for
// answerability. Callers that never set the fact (direct runTurn tests)
// fall back to the handler check they always made.
type answerSurfaceKey struct{}

func withAnswerSurface(ctx context.Context, answerable bool) context.Context {
	return context.WithValue(ctx, answerSurfaceKey{}, answerable)
}

func hasAnswerSurface(ctx context.Context, fallback bool) bool {
	if answerable, ok := ctx.Value(answerSurfaceKey{}).(bool); ok {
		return answerable
	}
	return fallback
}
