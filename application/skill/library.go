package skill

import (
	"context"
	"sync"

	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// LibraryWrites serializes the learned library's write phases and fails them
// closed while a reset's quarantine marker is unsettled. One instance is
// shared engine-wide: the owner routes hold it for their whole call, the
// review agent's Manage holds it across admission, apply, and retirement,
// the candidate pass — eval-only today — takes it around each write phase,
// and the reset itself takes the same lock without the pending check,
// because settling the marker is what the check waits for. The gate is
// never held across a model or review pass: those are the caller's concern,
// and the lock only ever covers store and filesystem writes.
type LibraryWrites struct {
	mu     sync.Mutex
	resets repository.SkillResets
}

// NewLibraryWrites wires the gate to the reset port it asks about pending
// markers. A nil resets leaves the check a no-op — the lock still
// serializes.
func NewLibraryWrites(resets repository.SkillResets) *LibraryWrites {
	return &LibraryWrites{resets: resets}
}

// Run is one ordinary write phase: the lock, then the pending-reset check,
// then fn. Checking inside the lock means a writer queued behind an
// in-flight reset judges the world the reset left, not the one it found
// before waiting. A nil gate runs fn ungated — tests and evals that never
// wire one.
func (w *LibraryWrites) Run(ctx context.Context, fn func(context.Context) error) error {
	if w == nil {
		return fn(ctx)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.resets != nil {
		if err := w.resets.CheckResetPending(ctx); err != nil {
			return err
		}
	}
	return fn(ctx)
}

// Locked is the reset's own section: the same lock without the pending
// check. The reset — and only the reset — may write while a marker stands,
// because finishing that marker is the settlement every other writer waits
// on. A nil gate runs fn ungated.
func (w *LibraryWrites) Locked(ctx context.Context, fn func(context.Context) error) error {
	if w == nil {
		return fn(ctx)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return fn(ctx)
}
