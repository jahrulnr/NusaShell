package appconversation

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// foldCountingSvc counts the scratch dialogues folds run — one per
// compaction — apart from ordinary turn calls.
type foldCountingSvc struct {
	compactSvc
	folds atomic.Int32
}

func (s *foldCountingSvc) Send(ctx context.Context, conv *aggregate.Conversation, prov *aggregate.Provider, _ string, _ string, model entity.Model, h event.TurnEventHandler) (entity.TextReply, error) {
	if isFoldRequest(conv) {
		s.folds.Add(1)
	}
	return s.compactSvc.Send(ctx, conv, prov, "", "", model, h)
}

// blockingTurnSvc holds a turn open once armed, so a test can fire the
// idle fold into a busy worker; seeding sends pass through untouched.
type blockingTurnSvc struct {
	foldCountingSvc
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	armed   atomic.Bool
}

func (s *blockingTurnSvc) Send(ctx context.Context, conv *aggregate.Conversation, prov *aggregate.Provider, _ string, _ string, model entity.Model, h event.TurnEventHandler) (entity.TextReply, error) {
	if isFoldRequest(conv) {
		return s.foldCountingSvc.Send(ctx, conv, prov, "", "", model, h)
	}
	if s.armed.Load() {
		s.once.Do(func() { close(s.entered) })
		select {
		case <-s.release:
		case <-ctx.Done():
			return entity.TextReply{}, ctx.Err()
		}
	}
	return s.foldCountingSvc.Send(ctx, conv, prov, "", "", model, h)
}

func idleLead(app *ConversationApp) time.Duration {
	return time.Duration(app.cfg.IdleCompactLead)
}

func seedFoldableRoom(t *testing.T, app *ConversationApp) {
	t.Helper()
	for _, content := range []string{"first", "second", "third"} {
		if _, err := app.Send(t.Context(), "room", "gw1", "m1", content, nil, appjob.SendOptions{}, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func waitFold(t *testing.T, svc *foldCountingSvc, want int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for svc.folds.Load() != want {
		if time.Now().After(deadline) {
			t.Fatalf("fold calls = %d, want %d", svc.folds.Load(), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// An armed fold fires just before the cache expires: the room's history
// seals into a checkpoint and open views hear the change once.
func TestIdleFoldCompactsBeforeCacheExpiry(t *testing.T) {
	svc := &foldCountingSvc{}
	app, convs := compactApp(t, svc, 0)
	seedFoldableRoom(t, app)
	changed := make(chan string, 4)
	app.OnChanged(func(convID string) { changed <- convID })
	app.armWarmRoom("room", appjob.WarmCache{ExpiresAt: time.Now().Add(idleLead(app) + 100*time.Millisecond), Foldable: true})
	select {
	case id := <-changed:
		if id != "room" {
			t.Fatalf("changed hook heard %q, want room", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the idle fold never ran")
	}
	// The fold announces its start (the room reads Compacting) and its end
	// (it no longer does) — two transitions, and nothing after the end.
	waitFold(t, svc, 1)
	select {
	case id := <-changed:
		if id != "room" {
			t.Fatalf("changed hook heard %q at the fold's end, want room", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the fold's end was never announced")
	}
	select {
	case id := <-changed:
		t.Fatalf("changed hook fired a third time: %q", id)
	case <-time.After(200 * time.Millisecond):
	}
	info, err := convs.Info(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if info.SealedSegments != 1 {
		t.Fatalf("sealed segments = %d, want 1", info.SealedSegments)
	}
}

// A job admitted before the fire retires the arm: the room is about to
// move, so the cache the timer guarded is already spoken for.
func TestIdleFoldDisarmedBySend(t *testing.T) {
	svc := &foldCountingSvc{}
	app, _ := compactApp(t, svc, 0)
	seedFoldableRoom(t, app)
	app.armWarmRoom("room", appjob.WarmCache{ExpiresAt: time.Now().Add(idleLead(app) + 100*time.Millisecond), Foldable: true})
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "more", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if got := svc.folds.Load(); got != 0 {
		t.Fatalf("disarmed fold still ran: %d fold calls", got)
	}
	app.mu.Lock()
	_, armed := app.warmRooms["room"]
	app.mu.Unlock()
	if armed {
		t.Fatal("the disarmed room still holds an idle-fold timer")
	}
}

// A Fork only copies history — the room's own cache stays warm, so its
// arm survives the job.
func TestIdleFoldSurvivesFork(t *testing.T) {
	svc := &foldCountingSvc{}
	app, _ := compactApp(t, svc, 0)
	seedFoldableRoom(t, app)
	app.armWarmRoom("room", appjob.WarmCache{ExpiresAt: time.Now().Add(idleLead(app) + 250*time.Millisecond), Foldable: true})
	dst, err := aggregate.NewConversation("fork-dst")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Fork(t.Context(), "room", dst); err != nil {
		t.Fatal(err)
	}
	waitFold(t, svc, 1)
}

// A deadline already past arms nothing — there is no cache left to beat.
func TestIdleFoldPastDeadlineArmsNothing(t *testing.T) {
	svc := &foldCountingSvc{}
	app, _ := compactApp(t, svc, 0)
	seedFoldableRoom(t, app)
	app.armWarmRoom("room", appjob.WarmCache{ExpiresAt: time.Now().Add(-time.Hour), Foldable: true})
	app.mu.Lock()
	_, armed := app.warmRooms["room"]
	app.mu.Unlock()
	if armed {
		t.Fatal("a past deadline must not arm a timer")
	}
	time.Sleep(200 * time.Millisecond)
	if got := svc.folds.Load(); got != 0 {
		t.Fatalf("past-deadline arm folded anyway: %d", got)
	}
}

// A second arm replaces the first: exactly one fold fires.
func TestIdleFoldRearmFiresOnce(t *testing.T) {
	svc := &foldCountingSvc{}
	app, _ := compactApp(t, svc, 0)
	seedFoldableRoom(t, app)
	app.armWarmRoom("room", appjob.WarmCache{ExpiresAt: time.Now().Add(idleLead(app) + 150*time.Millisecond), Foldable: true})
	app.armWarmRoom("room", appjob.WarmCache{ExpiresAt: time.Now().Add(idleLead(app) + 150*time.Millisecond), Foldable: true})
	waitFold(t, svc, 1)
	time.Sleep(200 * time.Millisecond)
	if got := svc.folds.Load(); got != 1 {
		t.Fatalf("re-armed fold fired %d times, want 1", got)
	}
}

// A busy room at the fire skips the fold: postIdle refuses, nothing
// retries, and nothing re-arms.
func TestIdleFoldSkipsBusyRoom(t *testing.T) {
	svc := &blockingTurnSvc{entered: make(chan struct{}), release: make(chan struct{})}
	app, _ := compactApp(t, svc, 0)
	seedFoldableRoom(t, app)
	svc.armed.Store(true)
	done := make(chan error, 1)
	go func() {
		_, err := app.Send(t.Context(), "room", "gw1", "m1", "block", nil, appjob.SendOptions{}, nil)
		done <- err
	}()
	<-svc.entered
	app.armWarmRoom("room", appjob.WarmCache{ExpiresAt: time.Now().Add(idleLead(app) + 80*time.Millisecond), Foldable: true})
	time.Sleep(300 * time.Millisecond)
	if got := svc.folds.Load(); got != 0 {
		t.Fatalf("busy room folded anyway: %d", got)
	}
	close(svc.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	_, armed := app.warmRooms["room"]
	app.mu.Unlock()
	if armed {
		t.Fatal("a skipped fold re-armed itself")
	}
}

// Shutdown retires every armed fold with the workers.
func TestIdleFoldStopsOnShutdown(t *testing.T) {
	svc := &foldCountingSvc{}
	app, _ := compactApp(t, svc, 0)
	seedFoldableRoom(t, app)
	app.armWarmRoom("room", appjob.WarmCache{ExpiresAt: time.Now().Add(idleLead(app) + 80*time.Millisecond), Foldable: true})
	if err := app.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if got := svc.folds.Load(); got != 0 {
		t.Fatalf("fold ran after shutdown: %d", got)
	}
}

// A room whose own background work will wake it keeps its history: the fold
// is skipped for a session opened with wake, a finish it has not read, and a
// working sidekick. A session that never asked to wake the room does not
// hold it.
func TestIdleFoldHeldByBackgroundWork(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, app *ConversationApp, svc *blockingTurnSvc)
		folds int32
	}{
		{"wake session", func(t *testing.T, app *ConversationApp, _ *blockingTurnSvc) {
			useTerminals(t, app, dservice.LiveExecSession{ID: 1}, dservice.LiveExecSession{ID: 2, Wake: true})
		}, 0},
		{"session without wake", func(t *testing.T, app *ConversationApp, _ *blockingTurnSvc) {
			useTerminals(t, app, dservice.LiveExecSession{ID: 1})
		}, 1},
		{"unread finish", func(t *testing.T, app *ConversationApp, _ *blockingTurnSvc) {
			c := dservice.Completion{Source: "session", ID: "1", Status: "exited"}
			if _, err := app.depsSnapshot().Convs.SaveCompletions(t.Context(), "room", []dservice.Completion{c}); err != nil {
				t.Fatal(err)
			}
		}, 0},
		{"working sidekick", func(t *testing.T, app *ConversationApp, svc *blockingTurnSvc) {
			side, err := aggregate.NewConversation("side")
			if err != nil {
				t.Fatal(err)
			}
			if err := side.SetSideOf(enum.RoomSidekick, "room"); err != nil {
				t.Fatal(err)
			}
			if err := app.depsSnapshot().Convs.Save(t.Context(), side); err != nil {
				t.Fatal(err)
			}
			svc.armed.Store(true)
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = app.Send(context.Background(), "side", "gw1", "m1", "work", nil, appjob.SendOptions{}, nil)
			}()
			select {
			case <-svc.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("the sidekick's turn never started")
			}
			t.Cleanup(func() { close(svc.release); <-done })
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &blockingTurnSvc{entered: make(chan struct{}), release: make(chan struct{})}
			app, _ := compactApp(t, svc, 0)
			seedFoldableRoom(t, app)
			tc.setup(t, app, svc)
			app.armWarmRoom("room", appjob.WarmCache{ExpiresAt: time.Now().Add(idleLead(app) + 50*time.Millisecond), Foldable: true})
			if tc.folds > 0 {
				waitFold(t, &svc.foldCountingSvc, tc.folds)
				return
			}
			time.Sleep(300 * time.Millisecond)
			if got := svc.folds.Load(); got != 0 {
				t.Fatalf("fold calls = %d, want 0 while background work is pending", got)
			}
		})
	}
}

// useTerminals gives the app canned live sessions and takes them away before
// the app's own shutdown, which the double does not implement.
func useTerminals(t *testing.T, app *ConversationApp, live ...dservice.LiveExecSession) {
	t.Helper()
	set := func(terms dservice.TerminalSessions) {
		app.mu.Lock()
		app.deps.Terminals = terms
		app.mu.Unlock()
	}
	set(&fakeExecTerms{live: live})
	t.Cleanup(func() { set(nil) })
}
