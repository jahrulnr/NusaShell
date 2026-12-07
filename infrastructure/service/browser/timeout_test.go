package browser

import (
	"context"
	"errors"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// The session seam reads its own CDP wait as a ToolTimeout; cancellation of
// the caller's parent context stays cancellation, never a browser timeout.
func TestSessionFailClassifiesInternalDeadlineOnly(t *testing.T) {
	s := &Session{ctx: context.Background()}
	err := s.fail(context.DeadlineExceeded)
	var timeout *dservice.ToolTimeout
	if !errors.As(err, &timeout) || timeout.What != "the browser" || timeout.Wait != callWait {
		t.Fatalf("internal deadline = %#v, want browser ToolTimeout", err)
	}

	parent, cancel := context.WithCancel(context.Background())
	callCtx, stop := s.call(parent, time.Minute)
	cancel()
	<-callCtx.Done()
	stop()
	err = s.fail(callCtx.Err())
	if errors.As(err, &timeout) {
		t.Fatalf("parent cancellation became %#v", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("parent cancellation = %v, want context.Canceled", err)
	}
}
