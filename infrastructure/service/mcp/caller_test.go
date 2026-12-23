package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type callerTestKey struct{}

// One Local connection serves a room across turns, so each call must read
// the context values of its own caller — never those of the turn that
// opened the connection, and never none when the caller carried some.
func TestLocalCallReadsItsOwnCallerValues(t *testing.T) {
	entered := make(chan string, 4)
	release := make(chan struct{})
	c, err := Local(context.WithValue(context.Background(), callerTestKey{}, "open"), Server{
		Name: "probe", Version: "1",
		Call: func(ctx context.Context, name string, args json.RawMessage) (Result, error) {
			v, _ := ctx.Value(callerTestKey{}).(string)
			entered <- v
			<-release
			return TextResult("value=" + v), nil
		},
	}, "test", "1")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	call := func(ctx context.Context) chan Result {
		out := make(chan Result, 1)
		go func() {
			res, err := c.Call(ctx, "probe", nil)
			if err != nil {
				t.Errorf("call: %v", err)
			}
			out <- res
		}()
		return out
	}
	ctx1 := context.WithValue(context.Background(), callerTestKey{}, "one")
	ctx2 := context.WithValue(context.Background(), callerTestKey{}, "two")
	r1, r2 := call(ctx1), call(ctx2)
	// Both handlers are in flight together: the overlap is what makes a
	// leaked connection context visible.
	<-entered
	<-entered
	close(release)
	if got := (<-r1).Text(); got != "value=one" {
		t.Fatalf("first call read %q, want its own caller's value", got)
	}
	if got := (<-r2).Text(); got != "value=two" {
		t.Fatalf("second call read %q, want its own caller's value", got)
	}

	// A caller with no value sees none — even though the connection was
	// opened under a context that carried "open".
	res := <-call(context.Background())
	if got := res.Text(); got != "value=" {
		t.Fatalf("plain call read %q, want no value", got)
	}
}

// Cancelling the caller's context still cancels the running handler: the
// per-call binding changes whose values the call reads, not its lifetime.
func TestLocalCallCancelReachesHandler(t *testing.T) {
	started := make(chan struct{})
	var once sync.Once
	done := make(chan struct{})
	c, err := Local(context.Background(), Server{
		Name: "probe", Version: "1",
		Call: func(ctx context.Context, name string, args json.RawMessage) (Result, error) {
			once.Do(func() { close(started) })
			<-ctx.Done()
			close(done)
			return Result{}, ctx.Err()
		},
	}, "test", "1")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { _, err := c.Call(ctx, "block", nil); errc <- err }()
	<-started
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled call = %v, want context.Canceled", err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler never saw its context end")
	}
}

// bind answers the caller's context for a live id and refuses an unknown
// or dropped one.
func TestCallersBind(t *testing.T) {
	c := &callers{}
	caller := context.WithValue(context.Background(), callerTestKey{}, "caller")
	if _, ok := c.bind(context.Background(), "1"); ok {
		t.Fatal("bind answered for an id never put")
	}
	c.put("1", caller)
	bound, ok := c.bind(context.Background(), "1")
	if !ok {
		t.Fatal("bind refused a live id")
	}
	if v, _ := bound.Value(callerTestKey{}).(string); v != "caller" {
		t.Fatalf("bound context value = %q, want the caller's", v)
	}
	c.drop("1")
	if _, ok := c.bind(context.Background(), "1"); ok {
		t.Fatal("bind answered for a dropped id")
	}
}

// A tools/call whose id has no caller must not run: it would read as an
// unscoped owner call. The reply is the error result and the handler
// never fires.
func TestServeToolsCallWithoutCallerIsRefused(t *testing.T) {
	ran := make(chan struct{}, 1)
	s := Server{
		Name: "probe", Version: "1",
		Call: func(context.Context, string, json.RawMessage) (Result, error) {
			ran <- struct{}{}
			return TextResult("ran"), nil
		},
	}
	s.callers = &callers{} // a server that binds callers, a client that never puts
	a, b := net.Pipe()
	go func() { _ = Serve(context.Background(), b, b, s); b.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Connect(ctx, a, "test", "1")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	res, err := c.Call(ctx, "probe", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Text(), "the caller has gone") {
		t.Fatalf("call without a caller = %+v, want the gone error result", res)
	}
	select {
	case <-ran:
		t.Fatal("the handler ran without its caller")
	default:
	}
}
