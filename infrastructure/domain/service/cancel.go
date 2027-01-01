package service

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Cancel causes name who ended a running job when the reason is neither the
// model's own doing nor a deadline. They travel on the context — set with
// context.WithCancelCause at the point the cancel is decided — so a tool
// whose process was stopped can say who stopped it instead of leaving a bare
// SIGKILL the model cannot read. One vocabulary, from the worker down to the
// tool result: "interrupted by user", "interrupted by agent", "nusashell
// restarted".
var (
	// ErrInterruptedByUser is the owner's own stop: the Stop button, or a
	// /cancel in any client.
	ErrInterruptedByUser = errors.New("interrupted by user")
	// ErrCallStoppedByUser is the owner's stop of one running command: the call
	// ends and the turn goes on. It is an ErrInterruptedByUser, so it reads
	// with the same words.
	ErrCallStoppedByUser = fmt.Errorf("one call: %w", ErrInterruptedByUser)
	// ErrInterruptedByAgent is one call canceled by the agent that asked for
	// it — the agent's own steering cancel. No path sets it yet; it exists so
	// a tool result never has to borrow the owner's words for it later.
	ErrInterruptedByAgent = errors.New("interrupted by agent")
	// ErrServerRestarted is the server stopping the work it owns: shutdown,
	// restart, or a worker terminated on the way down.
	ErrServerRestarted = errors.New("nusashell restarted")
)

// StopLine is the status line a stopped call's result ends with: who stopped
// it and how long it ran. Every call this side cuts reads the same, whether
// NusaShell ran it or an agent did. It answers "" when nobody on our side
// decided: a deadline is the caller's own cap and an external kill has no
// cause at all.
func StopLine(cause error, elapsed time.Duration) string {
	switch {
	case errors.Is(cause, ErrInterruptedByUser):
		return fmt.Sprintf("(interrupted by user after %.1fs — partial output above)", elapsed.Seconds())
	case errors.Is(cause, ErrInterruptedByAgent):
		return fmt.Sprintf("(interrupted by agent after %.1fs — partial output above)", elapsed.Seconds())
	case errors.Is(cause, ErrServerRestarted):
		return fmt.Sprintf("(nusashell restarted after %.1fs — partial output above)", elapsed.Seconds())
	case errors.Is(cause, context.Canceled):
		// The caller went away — a closed tab, a dropped socket. Nobody
		// decided this, so no actor is named.
		return fmt.Sprintf("(canceled after %.1fs — partial output above)", elapsed.Seconds())
	}
	return ""
}
