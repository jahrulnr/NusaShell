package appconversation

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// Detaching a running sidekick interrupts the upstream turn before the
// retention timestamp lands, retires the live index, and leaves the room's
// JSONL plus spilled tool output on disk for the lead's retained read.
func TestDetachSideInterruptsAndRetainsRoomFiles(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	interrupted := make(chan struct{})
	var onceEntered, onceInterrupted sync.Once
	var upstreamCalls atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		onceEntered.Do(func() { close(entered) })
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\n"))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			onceInterrupted.Do(func() {
				close(interrupted)
			})
			return
		case <-release:
		}
		_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"late\"},\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}
	dir := t.TempDir()
	app, prov := fixtureAt(t, dir, handler, nil)
	prov.EnableStream()
	if err := app.deps.Providers.Save(t.Context(), prov); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { onceInterrupted.Do(func() { close(interrupted) }) })
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	ctx := t.Context()
	lead, err := aggregate.NewConversation("lead")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(ctx, lead); err != nil {
		t.Fatal(err)
	}
	side, err := aggregate.NewConversation("side")
	if err != nil {
		t.Fatal(err)
	}
	if err := side.SetSideOf(enum.RoomSidekick, "lead"); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(ctx, side); err != nil {
		t.Fatal(err)
	}
	spillDir := filepath.Join(dir, "side", "tool-output")
	if err := os.MkdirAll(spillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(spillDir, "handoff.log"), []byte("spilled evidence"), 0o600); err != nil {
		t.Fatal(err)
	}

	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, "side", "gw1", "m1", "work", nil, appjob.SendOptions{}, nil)
		sent <- err
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("sidekick turn did not reach upstream")
	}

	detached, err := app.DetachSide(ctx, "lead", enum.RoomSidekick)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-interrupted:
	case <-time.After(5 * time.Second):
		t.Fatal("detach did not interrupt the running upstream")
	}
	if detached.ID != "side" || detached.SideDetachedAt.IsZero() {
		t.Fatalf("detach info = %+v", detached)
	}
	select {
	case err := <-sent:
		if err == nil {
			t.Fatal("the interrupted sidekick turn completed successfully")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("interrupted sidekick send did not settle")
	}

	if _, ok, err := app.SideRoom(ctx, "lead", enum.RoomSidekick); err != nil || ok {
		t.Fatalf("live lookup after detach ok=%v err=%v", ok, err)
	}
	if _, err := app.Info(ctx, "side"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("detached broker Info err=%v, want owner-hidden 404", err)
	}
	if _, err := app.deps.Convs.Load(ctx, "side"); apperror.As(err).StatusCode() != 410 {
		t.Fatalf("detached live Load err=%v, want 410", err)
	}
	if _, err := app.Send(ctx, "side", "gw1", "m1", "continue", nil, appjob.SendOptions{}, nil); apperror.As(err).StatusCode() != 410 {
		t.Fatalf("send to detached sidekick err=%v, want 410", err)
	}
	if got := upstreamCalls.Load(); got != 1 {
		t.Fatalf("detached room reached upstream %d times, want only the interrupted turn", got)
	}
	if _, err := app.OwnerPlace(ctx, Place{ConversationID: "side"}); apperror.As(err).StatusCode() != 410 {
		t.Fatalf("terminal roots on detached sidekick err=%v, want 410", err)
	}
	msgs, err := app.History(ctx, "side", 0, 0)
	if err != nil || len(msgs) == 0 {
		t.Fatalf("retained history unavailable to internal reader: %d %v", len(msgs), err)
	}
	for _, path := range []string{
		filepath.Join(dir, "side", "active.jsonl"),
		filepath.Join(spillDir, "handoff.log"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("retained file missing %s: %v", path, err)
		}
	}

	// A fresh sidekick claims the lead while the detached files remain.
	fresh, err := aggregate.NewConversation("fresh-side")
	if err != nil {
		t.Fatal(err)
	}
	if err := fresh.SetSideOf(enum.RoomSidekick, "lead"); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	live, ok, err := app.SideRoom(ctx, "lead", enum.RoomSidekick)
	if err != nil || !ok || live.ID != "fresh-side" {
		t.Fatalf("replacement live lookup = %+v ok=%v err=%v", live, ok, err)
	}

	// Restart hydration keeps the detach mark authoritative, and owner listing
	// stays hidden even when the lead itself is gone.
	reopened := repoconversation.NewConversationRepository(dir)
	info, err := reopened.Info(ctx, "side")
	if err != nil || info.SideDetachedAt.IsZero() {
		t.Fatalf("restart detached info = %+v err=%v", info, err)
	}
	if _, err := reopened.Load(ctx, "side"); apperror.As(err).StatusCode() != 410 {
		t.Fatalf("restart detached Load err=%v, want 410", err)
	}
	if err := app.deps.Convs.Delete(ctx, "lead"); err != nil {
		t.Fatal(err)
	}
	rows, err := app.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID == "side" {
			t.Fatalf("detached sidekick resurfaced after lead removal: %+v", rows)
		}
	}
}

func TestDetachSideMissingIsAlreadyClear(t *testing.T) {
	app, _ := fixture(t, okHandler)
	info, err := app.DetachSide(t.Context(), "missing-lead", enum.RoomSidekick)
	if err != nil || info.ID != "" {
		t.Fatalf("missing detach = %+v err=%v, want zero nil", info, err)
	}
}

func TestRetainedSideExactOwnerAndExpiry(t *testing.T) {
	ctx := t.Context()
	repo := repoconversation.NewConversationRepository(t.TempDir())
	lead, err := aggregate.NewConversation("lead")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, lead); err != nil {
		t.Fatal(err)
	}
	side, err := aggregate.NewConversation("side")
	if err != nil {
		t.Fatal(err)
	}
	if err := side.SetSideOf(enum.RoomSidekick, "lead"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, side); err != nil {
		t.Fatal(err)
	}
	if err := repo.DetachSide(ctx, "side", "lead", enum.RoomSidekick, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	app := &ConversationApp{deps: appjob.Deps{Convs: repo}}
	got, err := app.RetainedSide(ctx, "lead", "side")
	if err != nil || got.ID != "side" {
		t.Fatalf("owner retained exact read = %+v err=%v", got, err)
	}
	if _, err := app.RetainedSide(ctx, "other", "side"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("other lead retained read err=%v, want 404", err)
	}
	if _, err := app.RetainedSide(ctx, "lead", "@side"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("label-shaped retained read err=%v, want exact-id 404", err)
	}

	// Expiry is a predicate on the stored timestamp itself; exact boundary is
	// closed, one nanosecond before it is still retained.
	at := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	info := got
	info.SideDetachedAt = at.Add(-valueobject.SideRetention)
	if info.RetainedSideFor("lead", at) {
		t.Fatal("exact retention deadline still reads as retained")
	}
	if !info.RetainedSideFor("lead", at.Add(-time.Nanosecond)) {
		t.Fatal("one nanosecond before the deadline is not retained")
	}
}

func TestDeleteHidesDetachedSidekick(t *testing.T) {
	dir := t.TempDir()
	app, _ := fixtureAt(t, dir, okHandler, nil)
	ctx := t.Context()
	lead, err := aggregate.NewConversation("lead")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(ctx, lead); err != nil {
		t.Fatal(err)
	}
	side, err := aggregate.NewConversation("side")
	if err != nil {
		t.Fatal(err)
	}
	if err := side.SetSideOf(enum.RoomSidekick, "lead"); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(ctx, side); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.DetachSide(ctx, "side", "lead", enum.RoomSidekick, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := app.Delete(ctx, "side"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("Delete detached sidekick err=%v, want hidden 404", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "side")); err != nil {
		t.Fatalf("hidden Delete removed retained files: %v", err)
	}
}

func TestCleanupDetachedSidesDeletesExpiredRoomThroughIdleGuard(t *testing.T) {
	dir := t.TempDir()
	app, _ := fixtureAt(t, dir, okHandler, nil)
	ctx := t.Context()
	lead, err := aggregate.NewConversation("lead")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(ctx, lead); err != nil {
		t.Fatal(err)
	}
	side, err := aggregate.NewConversation("side")
	if err != nil {
		t.Fatal(err)
	}
	if err := side.SetSideOf(enum.RoomSidekick, "lead"); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(ctx, side); err != nil {
		t.Fatal(err)
	}
	expiredAt := time.Now().UTC().Add(-valueobject.SideRetention - time.Minute)
	if err := app.deps.Convs.DetachSide(ctx, "side", "lead", enum.RoomSidekick, expiredAt); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "side", "active.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = CleanupDetachedSides(ctx, app.deps.Convs, func(delCtx context.Context, id string) error {
		_, derr := app.DeleteReport(delCtx, id, true)
		return derr
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "side")); !os.IsNotExist(err) {
		t.Fatalf("expired detached room remains: stat err=%v", err)
	}
	if _, err := app.deps.Convs.Info(ctx, "side"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("deleted detached room Info err=%v, want 404", err)
	}
}

func TestDeleteAllIncludesRetainedRoomsFromRawList(t *testing.T) {
	dir := t.TempDir()
	app, _ := fixtureAt(t, dir, okHandler, nil)
	ctx := t.Context()
	lead, err := aggregate.NewConversation("lead")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(ctx, lead); err != nil {
		t.Fatal(err)
	}
	side, err := aggregate.NewConversation("side")
	if err != nil {
		t.Fatal(err)
	}
	if err := side.SetSideOf(enum.RoomSidekick, "lead"); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(ctx, side); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.DetachSide(ctx, "side", "lead", enum.RoomSidekick, time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	deleted, err := app.DeleteAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 2 {
		t.Fatalf("deleted = %d, want lead plus retained sidekick", deleted)
	}
	for _, id := range []string{"lead", "side"} {
		if _, err := app.deps.Convs.Info(ctx, id); apperror.As(err).StatusCode() != 404 {
			t.Fatalf("%s remains after DeleteAll: %v", id, err)
		}
	}
}
