package job

import (
	"context"
	"sync"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// RunningCalls holds the calls the owner can stop one by one, while they run.
// It is shared by every room and lives in memory with the app: a call cannot
// outlast the turn that runs it.
type RunningCalls struct {
	mu    sync.Mutex
	calls map[runningCall]*context.CancelCauseFunc
}

type runningCall struct{ convID, callID string }

func NewRunningCalls() *RunningCalls {
	return &RunningCalls{calls: map[runningCall]*context.CancelCauseFunc{}}
}

// start makes one call stoppable until done runs. A nil registry answers the
// context unchanged.
func (r *RunningCalls) start(ctx context.Context, convID, callID string) (_ context.Context, done func()) {
	if r == nil {
		return ctx, func() {}
	}
	ctx, cancel := context.WithCancelCause(ctx)
	key := runningCall{convID, callID}
	r.mu.Lock()
	r.calls[key] = &cancel
	r.mu.Unlock()
	return ctx, func() {
		r.mu.Lock()
		// Providers may repeat a call id: only this call's own entry goes.
		if r.calls[key] == &cancel {
			delete(r.calls, key)
		}
		r.mu.Unlock()
		cancel(nil)
	}
}

// Stop ends one running call for the owner and reports whether it was running.
// The turn goes on with what the call had printed.
func (r *RunningCalls) Stop(convID, callID string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	cancel, ok := r.calls[runningCall{convID, callID}]
	r.mu.Unlock()
	if ok {
		(*cancel)(dservice.ErrCallStoppedByUser)
	}
	return ok
}
