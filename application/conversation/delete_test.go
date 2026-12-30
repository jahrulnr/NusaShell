package appconversation

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repopick "github.com/jahrulnr/nusashell/infrastructure/repository/pick"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repothreadview "github.com/jahrulnr/nusashell/infrastructure/repository/threadview"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
	"github.com/jahrulnr/nusashell/migration"
)

// Deleting an idle room removes storage and retires its worker.
func TestDeleteIdle(t *testing.T) {
	app, _ := fixture(t, okHandler)
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := app.Delete(t.Context(), "room"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.deps.Convs.Load(t.Context(), "room"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("room must be gone: %v", err)
	}
	waitWorkers(t, app, 0)
}

// A lead delete takes its sidekick first. Even when the lead's own storage
// delete then fails, no hidden sidekick keeps running behind it; the lead can
// open a fresh one on retry or after recovery.
func TestDeleteLeadRemovesSidekickBeforeItsOwnDeleteFails(t *testing.T) {
	app, _ := fixture(t, okHandler)
	lead, err := aggregate.NewConversation("lead")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), lead); err != nil {
		t.Fatal(err)
	}
	side, err := aggregate.NewConversation("side")
	if err != nil {
		t.Fatal(err)
	}
	if err := side.SetSideOf(enum.RoomSidekick, "lead"); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), side); err != nil {
		t.Fatal(err)
	}
	wrap := &failDeleteRepo{Conversation: app.deps.Convs}
	app.deps.Convs = wrap
	wrap.failOn("lead")
	if err := app.Delete(t.Context(), "lead"); err == nil {
		t.Fatal("the lead delete should report its storage failure")
	}
	if _, err := app.deps.Convs.Info(t.Context(), "side"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("sidekick still exists after failed lead delete: %v", err)
	}
	if _, err := app.deps.Convs.Info(t.Context(), "lead"); err != nil {
		t.Fatalf("lead should survive its failed delete: %v", err)
	}
}

// A sidekick whose lead is already gone is not hidden as an implementation
// detail: the list surfaces the orphan so the owner can delete it.
func TestListShowsOrphanedSidekick(t *testing.T) {
	app, _ := fixture(t, okHandler)
	lead, err := aggregate.NewConversation("lead")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), lead); err != nil {
		t.Fatal(err)
	}
	side, err := aggregate.NewConversation("side")
	if err != nil {
		t.Fatal(err)
	}
	if err := side.SetSideOf(enum.RoomSidekick, "lead"); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), side); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Delete(t.Context(), "lead"); err != nil {
		t.Fatal(err)
	}
	rows, err := app.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range rows {
		if row.ID == "side" {
			found = true
		}
	}
	if !found {
		t.Fatalf("orphaned sidekick hidden from list: %+v", rows)
	}
}

// Delete on a nonexistent room is an honest 404 — and the worker spawned
// to answer it evaporates.
func TestDeleteAbsentRoom(t *testing.T) {
	app, _ := fixture(t, okHandler)
	if err := app.Delete(t.Context(), "ghost"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("delete missing room → %v, want 404", err)
	}
	waitWorkers(t, app, 0)
}

// Delete preempts a live turn: the running send dies with 408, storage
// goes, and no late persistence may resurrect the room.
func TestDeleteWhileLive(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	entered := make(chan struct{})
	var enteredOnce sync.Once
	app, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		enteredOnce.Do(func() { close(entered) })
		<-release
		okHandler(w, r)
	})
	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(t.Context(), "room", "gw1", "m1", "ping", nil, appjob.SendOptions{}, nil)
		sent <- err
	}()
	select {
	case <-entered: // the send is provably holding the slot
	case <-time.After(10 * time.Second):
		t.Fatal("send did not reach the upstream")
	}

	if err := app.Delete(t.Context(), "room"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-sent:
		if apperror.As(err).StatusCode() != 408 {
			t.Fatalf("killed send → %v, want 408", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("delete did not reach the running send")
	}
	if _, err := app.deps.Convs.Load(t.Context(), "room"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("room must be gone: %v", err)
	}
	waitWorkers(t, app, 0)
}

// A queued send behind the killed one gets 410 — the room it was waiting
// for no longer exists.
func TestDeleteFlushesPending(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	entered := make(chan struct{})
	var enteredOnce sync.Once
	app, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		enteredOnce.Do(func() { close(entered) })
		<-release
		okHandler(w, r)
	})
	go app.Send(t.Context(), "room", "gw1", "m1", "first", nil, appjob.SendOptions{}, nil)
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("first send did not reach the upstream")
	}
	queuedCtx := &signaledContext{Context: t.Context(), observed: make(chan struct{})}
	queued := make(chan error, 1)
	go func() {
		_, err := app.Send(queuedCtx, "room", "", "", "second", nil, appjob.SendOptions{}, nil)
		queued <- err
	}()
	select {
	case <-queuedCtx.observed: // second is queued behind the first
	case <-time.After(10 * time.Second):
		t.Fatal("second send never queued")
	}

	if err := app.Delete(t.Context(), "room"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-queued:
		if apperror.As(err).StatusCode() != 410 {
			t.Fatalf("queued send after delete → %v, want 410", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("queued send not flushed by delete")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("queued send reached upstream after delete: %d calls", got)
	}
	waitWorkers(t, app, 0)
}

// The id is reusable after delete — a Send mints a fresh room with no
// trace of the old history.
func TestSendAfterDeleteMintsFreshRoom(t *testing.T) {
	app, _ := fixture(t, okHandler)
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "old life", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := app.Delete(t.Context(), "room"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "new life", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	conv, err := app.deps.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 2 || msgs[0].Content() != "new life" || msgs[0].Role() != enum.RoleUser {
		t.Fatalf("resurrected room carries old history: %+v", msgs)
	}
}

// Delete is the retirement barrier: when it returns, the room's worker
// must be off the map — not merely marked dead — so the next post spawns
// a fresh worker instead of Submit-ing into a corpse whose drain would
// answer 410 for a room that is already gone.
func TestDeleteRetiresWorkerBeforeReturning(t *testing.T) {
	app, _ := fixture(t, okHandler)
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "old life", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := app.Delete(t.Context(), "room"); err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	_, registered := app.workers["room"]
	app.mu.Unlock()
	if registered {
		t.Fatal("dead worker still registered after Delete returned")
	}
	if _, err := app.Send(t.Context(), "room", "gw1", "m1", "new life", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	conv, err := app.deps.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 2 || msgs[0].Content() != "new life" || msgs[0].Role() != enum.RoleUser {
		t.Fatalf("resurrected room carries old history: %+v", msgs)
	}
}

// failDeleteRepo answers 500 for one room's Delete — a survivor whose
// shared artifacts must outlive the purge. The room is named after the app is
// built, when its workers already read this store, so the name is taken under
// a lock like every other field a background turn can see.
type failDeleteRepo struct {
	drepo.Conversation
	mu  sync.Mutex
	bad string
}

// failOn names the room that refuses to go.
func (r *failDeleteRepo) failOn(convID string) {
	r.mu.Lock()
	r.bad = convID
	r.mu.Unlock()
}

func (r *failDeleteRepo) Delete(ctx context.Context, convID string) error {
	r.mu.Lock()
	bad := r.bad
	r.mu.Unlock()
	if convID == bad {
		return apperror.New(500, "storage refused", nil)
	}
	return r.Conversation.Delete(ctx, convID)
}

// DeleteAll removes every room — the busy one is preempted, not skipped —
// then empties the shared stores. The proof is on disk: the three roots
// are really empty 0700 dirs, and the view table holds zero rows,
// fresh-room key included — not merely a count of zero threads.
func TestDeleteAllPurgesArtifacts(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	var gate atomic.Bool
	entered := make(chan struct{})
	var enteredOnce sync.Once
	app, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if gate.Load() {
			enteredOnce.Do(func() { close(entered) })
			<-release
		}
		okHandler(w, r)
	})
	ctx := t.Context()

	uploadRoot := t.TempDir()
	uploads, err := repoupload.New(uploadRoot)
	if err != nil {
		t.Fatal(err)
	}
	app.uploads = uploads
	if _, _, err := uploads.Save(ctx, "note.txt", "text/plain", []byte("x")); err != nil {
		t.Fatal(err)
	}

	pickRoot := t.TempDir()
	picks, err := repopick.New(pickRoot)
	if err != nil {
		t.Fatal(err)
	}
	app.picks = picks
	if _, err := picks.Save(ctx, valueobject.Pick{ConversationID: "r1", Marker: 1}); err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	views := repothreadview.New(db)
	app.UseThreadViews(views)
	if _, err := views.Put(ctx, "r1", json.RawMessage(`{"pane":"files"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := views.Put(ctx, "", json.RawMessage(`{"draft":true}`)); err != nil {
		t.Fatal(err)
	}

	if _, err := app.Send(ctx, "r1", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	gate.Store(true)
	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, "r2", "gw1", "m1", "hold", nil, appjob.SendOptions{}, nil)
		sent <- err
	}()
	select {
	case <-entered: // the busy room is provably holding its upstream
	case <-time.After(10 * time.Second):
		t.Fatal("busy send did not reach the upstream")
	}

	deleted, err := app.DeleteAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 2 {
		t.Fatalf("deleted = %d, want 2", deleted)
	}
	select {
	case err := <-sent:
		if apperror.As(err).StatusCode() != 408 {
			t.Fatalf("preempted send → %v, want 408", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("delete-all did not preempt the busy room")
	}

	for name, root := range map[string]string{"uploads": uploadRoot, "picks": pickRoot} {
		entries, rerr := os.ReadDir(root)
		if rerr != nil || len(entries) > 0 {
			t.Fatalf("%s root not emptied: entries=%d err=%v", name, len(entries), rerr)
		}
		info, serr := os.Stat(root)
		if serr != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("%s root mode = %v err=%v, want 0700", name, info.Mode().Perm(), serr)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM thread_views`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("thread_views holds %d rows (err=%v)", n, err)
	}
	for _, id := range []string{"r1", "r2"} {
		if _, err := app.deps.Convs.Load(ctx, id); apperror.As(err).StatusCode() != 404 {
			t.Fatalf("%s must be gone: %v", id, err)
		}
	}
	waitWorkers(t, app, 0)
}

// A room that refuses to delete keeps every shared store untouched — the
// survivors' uploads and views may not vanish with the purge, and the
// error names the ids it could not remove.
func TestDeleteAllFailureKeepsArtifacts(t *testing.T) {
	// The refusing store is installed at construction, the way the app is wired in
	// production: the room workers read their collaborators through app.deps, so a
	// store swapped in beside that lock would be read mid-write.
	var failing *failDeleteRepo
	app, _ := fixtureWith(t, okHandler, func(c drepo.Conversation) drepo.Conversation {
		failing = &failDeleteRepo{Conversation: c}
		return failing
	})
	ctx := t.Context()
	if _, err := app.Send(ctx, "r1", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(ctx, "r2", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	failing.failOn("r2")

	uploadRoot := t.TempDir()
	uploads, err := repoupload.New(uploadRoot)
	if err != nil {
		t.Fatal(err)
	}
	app.uploads = uploads
	if _, _, err := uploads.Save(ctx, "keep.txt", "text/plain", []byte("x")); err != nil {
		t.Fatal(err)
	}
	views := &memViews{docs: map[string]json.RawMessage{"r2": json.RawMessage(`{"x":1}`), "": json.RawMessage(`{"draft":true}`)}}
	app.UseThreadViews(views)

	deleted, err := app.DeleteAll(ctx)
	if err == nil {
		t.Fatal("expected a partial-failure error")
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1 (r1)", deleted)
	}
	if !strings.Contains(err.Error(), "r2") {
		t.Fatalf("error must name the failed id: %v", err)
	}
	if entries, _ := os.ReadDir(uploadRoot); len(entries) == 0 {
		t.Fatal("uploads purged while r2 survived")
	}
	if !views.has("r2") || !views.has("") {
		t.Fatal("survivor or fresh-room views purged while r2 survived")
	}
	waitWorkers(t, app, 0)
}

// DeleteReport on an idle room removes the room and reports what went:
// the message count, the room's pick and its screenshot upload, while an
// unrelated upload and another room's pick survive.
func TestDeleteReportCleansRoomArtifacts(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "r1", "gw1", "m1", "hi", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}

	uploads, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app.uploads = uploads
	shotID, _, err := uploads.Save(ctx, "shot.png", "image/png", []byte("png"))
	if err != nil {
		t.Fatal(err)
	}
	otherShotID, _, err := uploads.Save(ctx, "other.png", "image/png", []byte("png"))
	if err != nil {
		t.Fatal(err)
	}
	strayID, _, err := uploads.Save(ctx, "stray.txt", "text/plain", []byte("draft"))
	if err != nil {
		t.Fatal(err)
	}

	picks, err := repopick.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app.picks = picks
	mine, err := picks.Save(ctx, valueobject.Pick{ConversationID: "r1", Marker: 1, Upload: shotID})
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := picks.Save(ctx, valueobject.Pick{ConversationID: "r2", Marker: 1, Upload: otherShotID})
	if err != nil {
		t.Fatal(err)
	}

	report, err := app.DeleteReport(ctx, "r1", true)
	if err != nil {
		t.Fatal(err)
	}
	if report.Messages < 2 {
		t.Fatalf("messages = %d, want the room's stored count", report.Messages)
	}
	if report.Files.Picks != 1 || report.Files.Uploads != 1 {
		t.Fatalf("files = %+v", report.Files)
	}
	if _, err := app.deps.Convs.Load(ctx, "r1"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("room must be gone: %v", err)
	}
	// The pick's screenshot went; the stray upload and the other room's
	// pick screenshot stayed — ordinary uploads are not room-scoped.
	if _, _, err := uploads.Read(ctx, shotID); err == nil {
		t.Fatal("the deleted pick's upload must be gone")
	}
	for _, id := range []string{strayID, otherShotID} {
		if _, _, err := uploads.Read(ctx, id); err != nil {
			t.Fatalf("upload %s must stay: %v", id, err)
		}
	}
	if _, err := picks.Get(ctx, mine.ID); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("the room's pick must be gone: %v", err)
	}
	if _, err := picks.Get(ctx, theirs.ID); err != nil {
		t.Fatalf("the other room's pick must stay: %v", err)
	}
	waitWorkers(t, app, 0)
}

// requireIdle is the atomic guard, not a precheck: a room with a running
// turn and a queued message refuses the idle delete with 409 and stays
// whole; the same room deletes once it goes quiet.
func TestDeleteReportIdleRefusesBusyRoom(t *testing.T) {
	release := make(chan struct{})
	var gate atomic.Bool
	entered := make(chan struct{})
	var enteredOnce sync.Once
	app, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if gate.Load() {
			enteredOnce.Do(func() { close(entered) })
			<-release
		}
		okHandler(w, r)
	})
	ctx := t.Context()
	if _, err := app.Send(ctx, "r1", "gw1", "m1", "first", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	gate.Store(true)
	running := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, "r1", "gw1", "m1", "hold", nil, appjob.SendOptions{}, nil)
		running <- err
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("send did not reach the upstream")
	}
	queued := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, "r1", "gw1", "m1", "wait", nil, appjob.SendOptions{}, nil)
		queued <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		app.mu.Lock()
		w := app.workers["r1"]
		depth := 0
		if w != nil {
			depth = w.Depth()
		}
		app.mu.Unlock()
		if depth > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("second send never queued")
		}
		time.Sleep(5 * time.Millisecond)
	}

	if _, err := app.DeleteReport(ctx, "r1", true); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("idle delete on a busy room = %v, want 409", err)
	}
	if _, err := app.deps.Convs.Load(ctx, "r1"); err != nil {
		t.Fatalf("the refused delete must leave the room: %v", err)
	}

	close(release)
	for _, ch := range []chan error{running, queued} {
		select {
		case err := <-ch:
			if err != nil {
				t.Fatalf("send after release: %v", err)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("send did not finish after release")
		}
	}
	// Send replies before the worker clears its running slot.
	waitIdle(t, app, "r1")
	if _, err := app.DeleteReport(ctx, "r1", true); err != nil {
		t.Fatalf("idle delete once quiet: %v", err)
	}
	waitWorkers(t, app, 0)
}

// An idle-guarded delete refused on a busy lead must leave the pair
// untouched: the sidekick reset lives inside the admitted delete job, so
// the refusal never reaches it. Once the lead goes idle the same guarded
// delete takes the sidekick down with it.
func TestIdleGuardedDeleteLeavesBusyLeadAndSidekick(t *testing.T) {
	release := make(chan struct{})
	var gate atomic.Bool
	entered := make(chan struct{})
	var enteredOnce sync.Once
	app, _ := fixtureAt(t, t.TempDir(), func(w http.ResponseWriter, r *http.Request) {
		if gate.Load() {
			enteredOnce.Do(func() { close(entered) })
			<-release
		}
		okHandler(w, r)
	}, nil)
	ctx := t.Context()

	for _, room := range []struct{ id, lead string }{{"lead", ""}, {"side", "lead"}} {
		conv, err := aggregate.NewConversation(room.id)
		if err != nil {
			t.Fatal(err)
		}
		if room.lead != "" {
			if err := conv.SetSideOf(enum.RoomSidekick, room.lead); err != nil {
				t.Fatal(err)
			}
		}
		if err := app.deps.Convs.Save(ctx, conv); err != nil {
			t.Fatal(err)
		}
	}

	gate.Store(true)
	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, "lead", "gw1", "m1", "hold", nil, appjob.SendOptions{}, nil)
		sent <- err
	}()
	select {
	case <-entered: // the lead is provably holding its upstream
	case <-time.After(10 * time.Second):
		t.Fatal("lead send did not reach the upstream")
	}

	if _, err := app.DeleteReport(ctx, "lead", true); err == nil ||
		apperror.As(err).StatusCode() != apperror.StatusConflict {
		t.Fatalf("busy lead's idle delete = %v, want 409", err)
	}
	for _, id := range []string{"lead", "side"} {
		if _, err := app.deps.Convs.Info(ctx, id); err != nil {
			t.Fatalf("room %s must survive the refused delete: %v", id, err)
		}
	}

	// The refused delete canceled nothing: the running turn finishes,
	// and the sidekick still takes work.
	close(release)
	select {
	case err := <-sent:
		if err != nil {
			t.Fatalf("lead send after release: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("lead send did not finish after release")
	}
	waitIdle(t, app, "lead")
	if _, err := app.Send(ctx, "side", "gw1", "m1", "still here", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatalf("sidekick send after the refusal: %v", err)
	}
	waitIdle(t, app, "side")

	if _, err := app.DeleteReport(ctx, "lead", true); err != nil {
		t.Fatalf("idle delete of the now-quiet lead: %v", err)
	}
	for _, id := range []string{"lead", "side"} {
		if _, err := app.deps.Convs.Info(ctx, id); apperror.As(err).StatusCode() != apperror.StatusNotFound {
			t.Fatalf("room %s must be gone after the admitted delete: %v", id, err)
		}
	}
}

// A lead delete takes every side room it has — the sidekick and the
// critic — through the same ResetSides path, not only the first role.
func TestDeleteLeadRemovesEverySideRoom(t *testing.T) {
	app, _ := fixture(t, okHandler)
	lead, err := aggregate.NewConversation("lead")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), lead); err != nil {
		t.Fatal(err)
	}
	for _, role := range enum.SideRoles() {
		side, err := aggregate.NewConversation(role.String() + "-side")
		if err != nil {
			t.Fatal(err)
		}
		if err := side.SetSideOf(role, "lead"); err != nil {
			t.Fatal(err)
		}
		if err := app.deps.Convs.Save(t.Context(), side); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.Delete(t.Context(), "lead"); err != nil {
		t.Fatal(err)
	}
	for _, role := range enum.SideRoles() {
		id := role.String() + "-side"
		if _, err := app.deps.Convs.Info(t.Context(), id); apperror.As(err).StatusCode() != 404 {
			t.Fatalf("%s room still exists after lead delete: %v", role, err)
		}
	}
}
