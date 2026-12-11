package service

import (
	"context"
	"sync"
)

// turnStateCtxKey carries the per-turn scratch pad the application binds
// once per runTurn. Every tool call of that turn sees the same instance —
// it is how a tool proves "the agent already read X in this pass" without
// persisting anything — and the next turn gets a fresh one, so state can
// never leak from one pass into the next.
type turnStateCtxKey struct{}

// TurnState is a per-turn bag of named string sets. The application owns
// the lifecycle (one instance per turn); tools own what they record under
// their own set names. It is concurrency-safe because parallel tool calls
// of one turn share it.
type TurnState struct {
	mu   sync.Mutex
	sets map[string]map[string]bool
}

// WithTurnState binds a fresh TurnState to the context. Called once per
// turn by the application; a context that never passes through it leaves
// TurnStateFrom nil and tools that need per-turn proof fail closed.
func WithTurnState(ctx context.Context) context.Context {
	return context.WithValue(ctx, turnStateCtxKey{}, &TurnState{sets: map[string]map[string]bool{}})
}

// TurnStateFrom returns the turn's scratch pad, nil when the turn never
// bound one.
func TurnStateFrom(ctx context.Context) *TurnState {
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(turnStateCtxKey{}).(*TurnState)
	return s
}

// Mark records key under set for the rest of this turn.
func (s *TurnState) Mark(set, key string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sets[set] == nil {
		s.sets[set] = map[string]bool{}
	}
	s.sets[set][key] = true
}

// Seen reports whether key was marked under set this turn.
func (s *TurnState) Seen(set, key string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sets[set][key]
}
