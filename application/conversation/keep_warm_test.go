package appconversation

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// warmPingStub is the Ping a hand-armed WarmCache carries: it counts its
// calls, can hold one open until its context dies, and answers the expiry
// the next fire is armed for.
type warmPingStub struct {
	calls       atomic.Int32
	ctxCanceled atomic.Bool
	entered     chan struct{}
	enterOnce   sync.Once
	block       bool // wait for ctx.Done before answering
	err         error
	expires     func() time.Time
}

func newWarmPing() *warmPingStub {
	return &warmPingStub{entered: make(chan struct{})}
}

func (p *warmPingStub) ping(ctx context.Context) (time.Time, error) {
	p.calls.Add(1)
	p.enterOnce.Do(func() { close(p.entered) })
	if p.block {
		<-ctx.Done()
		p.ctxCanceled.Store(true)
		return time.Time{}, ctx.Err()
	}
	if p.err != nil {
		return time.Time{}, p.err
	}
	if p.expires != nil {
		return p.expires(), nil
	}
	return time.Now(), nil
}

// armWarmPing arms the room's warm entry the way a finished turn's report
// would: foldable history, a ping under test, and a first fire shortly
// out. The lead cancels out of the arithmetic — ExpiresAt sits one lead
// plus delta ahead, so the timer lands delta from now.
func armWarmPing(app *ConversationApp, ping *warmPingStub, maxPings int, firstIn time.Duration) {
	lead := idleLead(app)
	app.armWarmRoom("room", appjob.WarmCache{
		ExpiresAt: time.Now().Add(lead + firstIn),
		Foldable:  true,
		Ping:      ping.ping,
		MaxPings:  maxPings,
	})
}

func waitPingCalls(t *testing.T, p *warmPingStub, want int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for p.calls.Load() != want {
		if time.Now().After(deadline) {
			t.Fatalf("ping calls = %d, want %d", p.calls.Load(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitPingCanceled(t *testing.T, p *warmPingStub) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !p.ctxCanceled.Load() {
		if time.Now().After(deadline) {
			t.Fatal("the in-flight ping was never canceled")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func warmRoomArmed(app *ConversationApp) bool {
	app.mu.Lock()
	defer app.mu.Unlock()
	_, armed := app.warmRooms["room"]
	return armed
}

// While the room waits on work that will wake it, the armed entry pings
// the last request back instead of folding — each ping re-arms the timer
// for the new expiry, up to MaxPings, after which the spent budget
// disarms and the live work still keeps the fold away.
func TestWarmPingWhileBackgroundWorkLive(t *testing.T) {
	svc := &foldCountingSvc{}
	app, _ := compactApp(t, svc, 0)
	seedFoldableRoom(t, app)
	useTerminals(t, app, dservice.LiveExecSession{ID: 1, Wake: true})
	lead := idleLead(app)
	ping := newWarmPing()
	ping.expires = func() time.Time { return time.Now().Add(lead + 60*time.Millisecond) }
	armWarmPing(app, ping, 2, 60*time.Millisecond)
	waitPingCalls(t, ping, 2)
	// The budget is spent: the next fire disarms without another ping.
	time.Sleep(300 * time.Millisecond)
	if got := ping.calls.Load(); got != 2 {
		t.Fatalf("ping calls = %d, want exactly MaxPings 2", got)
	}
	if got := svc.folds.Load(); got != 0 {
		t.Fatalf("fold calls = %d while background work is live", got)
	}
	if warmRoomArmed(app) {
		t.Fatal("the spent ping budget left the room armed")
	}
}

// The work ending between pings hands the fire back to the fold: the next
// deadline seals the history the pings were protecting.
func TestWarmPingFoldsWhenWorkEnds(t *testing.T) {
	svc := &foldCountingSvc{}
	app, _ := compactApp(t, svc, 0)
	seedFoldableRoom(t, app)
	useTerminals(t, app, dservice.LiveExecSession{ID: 1, Wake: true})
	lead := idleLead(app)
	ping := newWarmPing()
	ping.expires = func() time.Time { return time.Now().Add(lead + 120*time.Millisecond) }
	armWarmPing(app, ping, 5, 60*time.Millisecond)
	waitPingCalls(t, ping, 1)
	// The wake session goes away before the re-armed fire: nothing will
	// wake the room now, so the fold runs.
	useTerminals(t, app)
	waitFold(t, svc, 1)
	time.Sleep(200 * time.Millisecond)
	if got := ping.calls.Load(); got != 1 {
		t.Fatalf("ping calls = %d after the fold, want 1", got)
	}
	if warmRoomArmed(app) {
		t.Fatal("the fold left the room armed")
	}
}

// A ping that fails ends the keep-alive: the entry disarms, so neither
// another ping nor the held fold ever runs.
func TestWarmPingErrorStopsEverything(t *testing.T) {
	svc := &foldCountingSvc{}
	app, _ := compactApp(t, svc, 0)
	seedFoldableRoom(t, app)
	useTerminals(t, app, dservice.LiveExecSession{ID: 1, Wake: true})
	ping := newWarmPing()
	ping.err = errors.New("provider gone")
	armWarmPing(app, ping, 5, 60*time.Millisecond)
	waitPingCalls(t, ping, 1)
	time.Sleep(300 * time.Millisecond)
	if got := ping.calls.Load(); got != 1 {
		t.Fatalf("ping calls = %d after the error, want 1", got)
	}
	if got := svc.folds.Load(); got != 0 {
		t.Fatalf("fold calls = %d after the ping error", got)
	}
	if warmRoomArmed(app) {
		t.Fatal("a failed ping left the room armed")
	}
}

// A job admitted while the ping is in flight retires the room's entry:
// the ping's context dies with it, and the turn it made room for runs.
func TestWarmPingCanceledBySend(t *testing.T) {
	svc := &foldCountingSvc{}
	app, _ := compactApp(t, svc, 0)
	seedFoldableRoom(t, app)
	useTerminals(t, app, dservice.LiveExecSession{ID: 1, Wake: true})
	ping := newWarmPing()
	ping.block = true
	armWarmPing(app, ping, 5, 60*time.Millisecond)
	select {
	case <-ping.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the ping never fired")
	}
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "more", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	waitPingCanceled(t, ping)
	if got := svc.calls.Load(); got != 4 {
		t.Fatalf("turn sends = %d, want the queued turn to run", got)
	}
	if got := svc.folds.Load(); got != 0 {
		t.Fatalf("fold calls = %d", got)
	}
}

// Shutdown retires the armed entry and cuts the ping in flight with it.
func TestWarmPingCanceledByShutdown(t *testing.T) {
	svc := &foldCountingSvc{}
	app, _ := compactApp(t, svc, 0)
	seedFoldableRoom(t, app)
	useTerminals(t, app, dservice.LiveExecSession{ID: 1, Wake: true})
	ping := newWarmPing()
	ping.block = true
	armWarmPing(app, ping, 5, 60*time.Millisecond)
	select {
	case <-ping.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the ping never fired")
	}
	if err := app.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitPingCanceled(t, ping)
}

// Deleting the room retires its entry the same way: the in-flight ping's
// context dies, and the delete itself completes.
func TestWarmPingCanceledByDelete(t *testing.T) {
	svc := &foldCountingSvc{}
	app, _ := compactApp(t, svc, 0)
	seedFoldableRoom(t, app)
	useTerminals(t, app, dservice.LiveExecSession{ID: 1, Wake: true})
	ping := newWarmPing()
	ping.block = true
	armWarmPing(app, ping, 5, 60*time.Millisecond)
	select {
	case <-ping.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the ping never fired")
	}
	if err := app.Delete(t.Context(), "room"); err != nil {
		t.Fatal(err)
	}
	waitPingCanceled(t, ping)
}

// A cache already gone by the wall clock — the monotonic timer can lag a
// sleeping machine — fires neither the ping nor the fold.
func TestWarmExpiredCacheFiresNothing(t *testing.T) {
	svc := &foldCountingSvc{}
	app, _ := compactApp(t, svc, 0)
	seedFoldableRoom(t, app)
	useTerminals(t, app, dservice.LiveExecSession{ID: 1, Wake: true})
	app.mu.Lock()
	app.cfg.IdleCompactLead = 0
	app.mu.Unlock()
	ping := newWarmPing()
	app.armWarmRoom("room", appjob.WarmCache{
		ExpiresAt: time.Now().Add(60 * time.Millisecond),
		Foldable:  true,
		Ping:      ping.ping,
		MaxPings:  5,
	})
	time.Sleep(300 * time.Millisecond)
	if got := ping.calls.Load(); got != 0 {
		t.Fatalf("ping calls = %d on an expired cache", got)
	}
	if got := svc.folds.Load(); got != 0 {
		t.Fatalf("fold calls = %d on an expired cache", got)
	}
	if warmRoomArmed(app) {
		t.Fatal("the expired entry stayed armed")
	}
}

// keep-alive switched off after the arm is read at the fire: the ping is
// skipped and the entry disarms — the fold stays held by the live work.
func TestWarmPingSkippedWhenKeepAliveOff(t *testing.T) {
	svc := &foldCountingSvc{}
	app, _ := compactApp(t, svc, 0)
	seedFoldableRoom(t, app)
	useTerminals(t, app, dservice.LiveExecSession{ID: 1, Wake: true})
	ping := newWarmPing()
	armWarmPing(app, ping, 5, 60*time.Millisecond)
	app.mu.Lock()
	app.cfg.CacheKeepAlive = "off"
	app.mu.Unlock()
	time.Sleep(300 * time.Millisecond)
	if got := ping.calls.Load(); got != 0 {
		t.Fatalf("ping calls = %d with cache_keep_alive off", got)
	}
	if got := svc.folds.Load(); got != 0 {
		t.Fatalf("fold calls = %d while background work is live", got)
	}
	if warmRoomArmed(app) {
		t.Fatal("the skipped ping left the room armed")
	}
}
