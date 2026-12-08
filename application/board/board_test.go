package appboard

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoboard "github.com/jahrulnr/nusashell/infrastructure/repository/board"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
	"github.com/jahrulnr/nusashell/migration"
)

type testThreads map[string]drepo.ConversationInfo

func (t testThreads) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	info, ok := t[id]
	if !ok {
		return drepo.ConversationInfo{}, apperror.NewNotFoundError("conversation "+id, nil)
	}
	return info, nil
}

func (t testThreads) List(context.Context) ([]drepo.ConversationInfo, error) {
	out := make([]drepo.ConversationInfo, 0, len(t))
	for _, info := range t {
		out = append(out, info)
	}
	return out, nil
}

type wakeCall struct{ convID, text string }

type fakeWaker struct {
	mu    sync.Mutex
	calls []wakeCall
	errs  map[string]error
}

func (w *fakeWaker) Wake(_ context.Context, convID, text string) error {
	w.mu.Lock()
	w.calls = append(w.calls, wakeCall{convID: convID, text: text})
	err := w.errs[convID]
	w.mu.Unlock()
	return err
}

func (w *fakeWaker) snapshot() []wakeCall {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]wakeCall(nil), w.calls...)
}

func (w *fakeWaker) clear() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = nil
}

type spawnCall struct{ in ThreadSpawn }

// fakeSpawner records each spawn request and answers a canned room.
type fakeSpawner struct {
	mu     sync.Mutex
	calls  []ThreadSpawn
	thread SpawnedThread
	err    error
}

func (s *fakeSpawner) SpawnThread(_ context.Context, in ThreadSpawn) (SpawnedThread, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, in)
	return s.thread, s.err
}

func (s *fakeSpawner) snapshot() []ThreadSpawn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ThreadSpawn(nil), s.calls...)
}

type boardFixture struct {
	app   *App
	repo  *repoboard.Repository
	files *repoupload.Store
	waker *fakeWaker
	delay time.Duration
	// uploadDir is where the upload store keeps bytes, for tests that prove
	// nothing was left behind.
	uploadDir string
}

func setupBoard(t *testing.T) boardFixture {
	return setupBoardOptions(t, Options{})
}

func setupBoardOptions(t *testing.T, opts Options) boardFixture {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(context.Background(), filepath.Join(dir, "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	files, err := repoupload.New(filepath.Join(dir, "uploads"))
	if err != nil {
		t.Fatal(err)
	}
	repo := repoboard.New(db)
	waker := &fakeWaker{}
	delay := 60 * time.Millisecond
	opts.WakeDelay = delay
	app := New(repo, testThreads{
		"c_a":     {ID: "c_a", ProjectID: "p_1", Label: "fox", Title: "Fox room", ProviderID: "prov", ModelID: "m1", Effort: "high"},
		"c_b":     {ID: "c_b", ProjectID: "p_1", Label: "bear", Title: "Bear room"},
		"c_other": {ID: "c_other", ProjectID: "p_2", Label: "owl", Title: "Other room"},
		"c_none":  {ID: "c_none", ProjectID: "", Label: "free", Title: "Free room"},
	}, files, waker, opts)
	t.Cleanup(app.Close)
	return boardFixture{app: app, repo: repo, files: files, waker: waker, delay: delay, uploadDir: filepath.Join(dir, "uploads")}
}

func status(err error) int {
	if err == nil {
		return 0
	}
	if ae, ok := errors.AsType[*apperror.AppError](err); ok {
		return ae.StatusCode()
	}
	return 0
}

func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func waitPast(start time.Time, d time.Duration) {
	for time.Since(start) < d {
		time.Sleep(2 * time.Millisecond)
	}
}

func createFixtureTicket(t *testing.T, app *App, title string) TicketView {
	t.Helper()
	v, err := app.Create(context.Background(), "p_1", valueobject.OwnerActor(), CreateInput{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestThreadScopeAndProjectIsolation(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	if _, _, err := fx.app.ThreadScope(ctx, "c_none"); status(err) != 409 {
		t.Fatalf("non-project thread status=%d err=%v", status(err), err)
	}
	projectID, actor, err := fx.app.ThreadScope(ctx, "c_a")
	if err != nil || projectID != "p_1" || actor.ID != "c_a" || actor.Name != "@fox" {
		t.Fatalf("scope project=%q actor=%+v err=%v", projectID, actor, err)
	}
	v := createFixtureTicket(t, fx.app, "Fix login")
	if v.Number != 1 || v.Ref != "#1" || v.Status != "backlog" || v.Assignee != nil {
		t.Fatalf("created view = %+v", v)
	}
	if _, err := fx.app.Get(ctx, "p_2", v.Ref, false); status(err) != 404 {
		t.Fatalf("other project ticket status=%d err=%v", status(err), err)
	}
	if _, err := fx.app.Get(ctx, "p_1", v.Ref, false); err != nil {
		t.Fatalf("same project get: %v", err)
	}
}

func TestWakeBatchesTwoChangesAndExcludesActingThread(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Fix login")
	if err := fx.app.Watch(ctx, "p_1", "c_a", v.Ref); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Body: "first\nline"}); err != nil {
		t.Fatal(err)
	}
	review := "review"
	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Status: &review}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "one batched wake", 2*time.Second, func() bool { return len(fx.waker.snapshot()) >= 1 })
	waitPast(start, 2*fx.delay)
	calls := fx.waker.snapshot()
	if len(calls) != 1 {
		t.Fatalf("wake calls = %d, want exactly 1: %+v", len(calls), calls)
	}
	if calls[0].convID != "c_a" {
		t.Fatalf("wake target = %q", calls[0].convID)
	}
	text := calls[0].text
	for _, want := range []string{
		"Board: tickets you watch changed.\n",
		`- #1 "Fix login" — owner commented: "first line"`,
		`- #1 "Fix login" — owner changed status from backlog to review`,
		"\nRead a ticket with the board get tool before acting on it.",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("wake text lacks %q:\n%s", want, text)
		}
	}
	if got := strings.Count(text, "\n- "); got != 2 {
		t.Fatalf("wake line count = %d, want 2:\n%s", got, text)
	}

	fx.waker.clear()
	byThread := valueobject.ThreadActor("c_a", "fox", "Fox room")
	todo := "todo"
	threadStart := time.Now()
	if _, err := fx.app.Update(ctx, "p_1", byThread, v.Ref, UpdateInput{Status: &todo}); err != nil {
		t.Fatal(err)
	}
	waitPast(threadStart, 2*fx.delay)
	if calls := fx.waker.snapshot(); len(calls) != 0 {
		t.Fatalf("acting thread woke itself: %+v", calls)
	}
}

func TestMissingWakeTargetIsForgotten(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Wake cleanup")
	if err := fx.app.Watch(ctx, "p_1", "c_a", v.Ref); err != nil {
		t.Fatal(err)
	}
	fx.waker.errs = map[string]error{"c_a": apperror.NewNotFoundError("conversation c_a", nil)}
	if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Body: "still here?"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "missing watcher cleanup", 2*time.Second, func() bool {
		watchers, err := fx.repo.Watchers(ctx, v.ID)
		return err == nil && len(watchers) == 0
	})
	if calls := fx.waker.snapshot(); len(calls) != 1 || calls[0].convID != "c_a" {
		t.Fatalf("wake attempts = %+v", calls)
	}
}

func TestAssigningThreadMakesItWatcher(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Assign work")
	assignee := "@bear"
	updated, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Assignee: &assignee})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Assignee == nil || updated.Assignee.ID != "c_b" || updated.Assignee.Name != "@bear" {
		t.Fatalf("assignee view = %+v", updated.Assignee)
	}
	detail, err := fx.app.Get(ctx, "p_1", v.Ref, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Watchers) != 1 || detail.Watchers[0] != "c_b" {
		t.Fatalf("watchers after assignment = %v", detail.Watchers)
	}
	if err := fx.app.Watch(ctx, "p_1", "c_other", v.Ref); status(err) != 409 {
		t.Fatalf("watch by other project status=%d err=%v", status(err), err)
	}
}

func TestCommentFilesRoundTripAndDeleteRemovesStoredFiles(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Evidence ticket")
	data := []byte("plain evidence")
	comment, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Files: []FileInput{{Name: "evidence.txt", Data: data}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(comment.Files) != 1 || comment.Files[0].Size != int64(len(data)) || comment.Files[0].MediaType != "text/plain; charset=utf-8" || !strings.HasPrefix(comment.Files[0].ID, "u_") {
		t.Fatalf("comment files = %+v", comment.Files)
	}
	fileID := comment.Files[0].ID
	got, mediaType, name, err := fx.app.File(ctx, "p_1", v.Ref, fileID)
	if err != nil || !bytes.Equal(got, data) || mediaType != "text/plain; charset=utf-8" || name != "evidence.txt" {
		t.Fatalf("file roundtrip data=%q media=%q name=%q err=%v", got, mediaType, name, err)
	}
	if _, _, _, err := fx.app.File(ctx, "p_1", v.Ref, "u_missing"); status(err) != 404 {
		t.Fatalf("foreign file status=%d err=%v", status(err), err)
	}
	if err := fx.app.Delete(ctx, "p_1", valueobject.OwnerActor(), v.Ref); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fx.files.Read(ctx, fileID); status(err) != 404 {
		t.Fatalf("stored file survived delete status=%d err=%v", status(err), err)
	}
	if _, err := fx.app.Get(ctx, "p_1", v.Ref, false); status(err) != 404 {
		t.Fatalf("deleted ticket status=%d err=%v", status(err), err)
	}
}

func TestOwnerSeenClearsUnreadWithoutActivity(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	byThread := valueobject.ThreadActor("c_a", "fox", "Fox room")
	v, err := fx.app.Create(ctx, "p_1", byThread, CreateInput{Title: "Thread report"})
	if err != nil {
		t.Fatal(err)
	}
	if !v.OwnerUnread {
		t.Fatal("thread-created ticket is not owner-unread")
	}
	before, err := fx.app.Get(ctx, "p_1", v.Ref, false)
	if err != nil {
		t.Fatal(err)
	}
	seen, err := fx.app.Get(ctx, "p_1", v.Ref, true)
	if err != nil {
		t.Fatal(err)
	}
	if seen.Ticket.OwnerUnread {
		t.Fatal("ownerSeen did not clear unread")
	}
	if len(seen.Activity) != len(before.Activity) {
		t.Fatalf("ownerSeen added activity: before=%d after=%d", len(before.Activity), len(seen.Activity))
	}
	after, err := fx.app.Get(ctx, "p_1", v.Ref, false)
	if err != nil || after.Ticket.OwnerUnread {
		t.Fatalf("unread not persisted: %+v err=%v", after.Ticket, err)
	}
}

func TestArchivedTicketRefusesCommentAndApply(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Archive me")
	archived, err := fx.app.Archive(ctx, "p_1", valueobject.OwnerActor(), v.Ref)
	if err != nil || !archived.Archived {
		t.Fatalf("archive view=%+v err=%v", archived, err)
	}
	if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Body: "late"}); status(err) != 409 {
		t.Fatalf("comment on archived status=%d err=%v", status(err), err)
	}
	title := "new title"
	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Title: &title}); status(err) != 409 {
		t.Fatalf("update archived status=%d err=%v", status(err), err)
	}
	restored, err := fx.app.Restore(ctx, "p_1", valueobject.OwnerActor(), v.Ref)
	if err != nil || restored.Archived {
		t.Fatalf("restore view=%+v err=%v", restored, err)
	}
}

func TestInputValidationNamesValidSets(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	if _, err := fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{Title: "x", Kind: "bogus"}); status(err) != 400 || !strings.Contains(err.Error(), "feature, bug, task") {
		t.Fatalf("invalid kind error = %v", err)
	}
	v := createFixtureTicket(t, fx.app, "validate")
	bad := "bogus"
	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Status: &bad}); status(err) != 400 || !strings.Contains(err.Error(), "backlog, todo, in_progress, review, done") {
		t.Fatalf("invalid status error = %v", err)
	}
}

func TestProjectDeleteRestoreKeepsTicketsAndPurgeRemovesFiles(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "recoverable project")
	comment, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Files: []FileInput{{Name: "evidence.txt", Data: []byte("x")}}})
	if err != nil {
		t.Fatal(err)
	}
	fileID := comment.Files[0].ID
	if err := fx.app.ProjectDeleted(ctx, "p_1"); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.app.Get(ctx, "p_1", v.Ref, false); status(err) != 404 {
		t.Fatalf("deleted project board status=%d err=%v", status(err), err)
	}
	if err := fx.app.ProjectRestored(ctx, "p_1"); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.app.Get(ctx, "p_1", v.Ref, false); err != nil {
		t.Fatalf("restored project lost ticket: %v", err)
	}
	if err := fx.app.ProjectDeleted(ctx, "p_1"); err != nil {
		t.Fatal(err)
	}
	if err := fx.app.PurgeDeletedProjects(ctx, -time.Second); err != nil {
		t.Fatal(err)
	}
	if err := fx.app.ProjectRestored(ctx, "p_1"); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.app.Get(ctx, "p_1", v.Ref, false); status(err) != 404 {
		t.Fatalf("purged ticket status=%d err=%v", status(err), err)
	}
	if _, _, err := fx.files.Read(ctx, fileID); status(err) != 404 {
		t.Fatalf("purged file status=%d err=%v", status(err), err)
	}
}

// Creation-time field values are part of creation itself: a ticket opened
// with a status, labels, and an assignee records exactly its creation plus
// the assignment — never same-minute "changed status / edited labels" noise.
func TestCreateRecordsOnlyCreationAndAssignment(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v, err := fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{
		Title: "Seeded", Kind: "bug", Priority: "high", Status: "in_progress",
		Labels: []string{"auth"}, Assignee: "@fox",
	})
	if err != nil {
		t.Fatal(err)
	}
	detail, err := fx.app.Get(ctx, "p_1", v.Ref, false)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, a := range detail.Activity {
		kinds[a.Kind+":"+a.Field]++
	}
	if len(detail.Activity) != 2 || kinds["created:"] != 1 || kinds["assigned:assignee"] != 1 {
		t.Fatalf("creation activity = %v, want exactly one created and one assigned:assignee", kinds)
	}

	// Without an assignee, only the creation line stands.
	v2, err := fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{
		Title: "Plain", Status: "todo", Labels: []string{"x"},
	})
	if err != nil {
		t.Fatal(err)
	}
	detail2, err := fx.app.Get(ctx, "p_1", v2.Ref, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail2.Activity) != 1 || detail2.Activity[0].Kind != "created" {
		t.Fatalf("plain creation activity = %+v, want exactly one created line", detail2.Activity)
	}
}

// A ticket created with files carries them on its description: they read
// back through File and Get, attach and detach move them as activity, and
// deleting the ticket removes the stored bytes of every one of them.
func TestTicketDescriptionFilesLifecycle(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v, err := fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{Title: "With files", Body: "see attached", Files: []FileInput{{Name: "shot.png", MediaType: "image/png", Data: []byte("png")}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Files) != 1 || v.Files[0].Name != "shot.png" || v.Files[0].Path != "" {
		t.Fatalf("created files = %+v", v.Files)
	}
	first := v.Files[0].ID
	got, mediaType, name, err := fx.app.File(ctx, "p_1", v.Ref, first)
	if err != nil || string(got) != "png" || mediaType != "image/png" || name != "shot.png" {
		t.Fatalf("description file read %q %q %q %v", got, mediaType, name, err)
	}
	detail, err := fx.app.Get(ctx, "p_1", v.Ref, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Ticket.Files) != 1 || detail.Ticket.Files[0].Path == "" {
		t.Fatalf("detail files lack a local path: %+v", detail.Ticket.Files)
	}
	if len(detail.Activity) != 1 || detail.Activity[0].Kind != "created" {
		t.Fatalf("creation-time files added activity: %+v", detail.Activity)
	}

	thread := valueobject.ThreadActor("c_a", "fox", "")
	v, err = fx.app.Attach(ctx, "p_1", thread, v.Ref, []FileInput{{Name: "log.txt", Data: []byte("log")}})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Files) != 2 || !v.OwnerUnread {
		t.Fatalf("attach view = %+v", v)
	}
	second := v.Files[1].ID
	if _, err := fx.app.Attach(ctx, "p_1", thread, v.Ref, nil); status(err) != 400 {
		t.Fatalf("empty attach status = %d %v", status(err), err)
	}

	v, err = fx.app.Detach(ctx, "p_1", valueobject.OwnerActor(), v.Ref, first)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Files) != 1 || v.Files[0].ID != second {
		t.Fatalf("detach view files = %+v", v.Files)
	}
	if _, _, err := fx.files.Read(ctx, first); status(err) != 404 {
		t.Fatalf("detached file bytes survived: %d %v", status(err), err)
	}
	if _, err := fx.app.Detach(ctx, "p_1", valueobject.OwnerActor(), v.Ref, first); status(err) != 404 {
		t.Fatalf("second detach status = %d %v", status(err), err)
	}
	detail, err = fx.app.Get(ctx, "p_1", v.Ref, false)
	if err != nil {
		t.Fatal(err)
	}
	kinds := []string{}
	for _, a := range detail.Activity {
		kinds = append(kinds, a.Kind)
	}
	if !slices.Contains(kinds, "attached") || !slices.Contains(kinds, "detached") {
		t.Fatalf("activity kinds = %v", kinds)
	}

	if err := fx.app.Delete(ctx, "p_1", valueobject.OwnerActor(), v.Ref); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fx.files.Read(ctx, second); status(err) != 404 {
		t.Fatalf("description file survived ticket delete: %d %v", status(err), err)
	}
}

// A create whose ticket is refused stores nothing: the files saved ahead of
// the domain's file-cap check are removed again.
func TestRefusedCreateLeavesNoFiles(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	before, err := os.ReadDir(fx.uploadDir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	files := make([]FileInput, aggregate.MaxTicketFiles+1)
	for i := range files {
		files[i] = FileInput{Name: "a.txt", Data: []byte("a")}
	}
	_, err = fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{Title: "Too many", Files: files})
	if status(err) != 400 {
		t.Fatalf("over-cap create status = %d %v", status(err), err)
	}
	after, err := os.ReadDir(fx.uploadDir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("refused create left stored files: %d → %d", len(before), len(after))
	}
}

// ForgetThread drops a deleted thread's watches and clears its assignee
// claim on non-done tickets. Statuses stay as they were, the activity log
// and reporter snapshots are never rewritten, done tickets are untouched
// bit-for-bit, and cleanup keys on the conversation id — never the label.
func TestForgetThreadClearsDeadAssignee(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()

	inProgress, err := fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{
		Title: "fox wip", Status: "in_progress", Assignee: "@fox",
	})
	if err != nil {
		t.Fatal(err)
	}
	doneTicket, err := fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{
		Title: "fox done", Status: "done", Assignee: "@fox",
	})
	if err != nil {
		t.Fatal(err)
	}
	archivedTicket, err := fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{
		Title: "fox archived", Status: "todo", Assignee: "@fox",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fx.app.Archive(ctx, "p_1", valueobject.OwnerActor(), archivedTicket.Ref); err != nil {
		t.Fatal(err)
	}
	other, err := fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{
		Title: "bear work", Assignee: "@bear",
	})
	if err != nil {
		t.Fatal(err)
	}
	reported, err := fx.app.Create(ctx, "p_1", valueobject.ThreadActor("c_a", "fox", "Fox room"), CreateInput{
		Title: "fox report",
	})
	if err != nil {
		t.Fatal(err)
	}

	snapshot := func(ref string) TicketDetail {
		t.Helper()
		d, err := fx.app.Get(ctx, "p_1", ref, false)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	before := map[string]TicketDetail{}
	for _, v := range []TicketView{inProgress, doneTicket, archivedTicket, other, reported} {
		before[v.Ref] = snapshot(v.Ref)
	}

	// Cleanup is keyed by conversation id: forgetting a different thread
	// leaves c_a's claims alone.
	if err := fx.app.ForgetThread(ctx, "c_new"); err != nil {
		t.Fatal(err)
	}
	if d := snapshot(inProgress.Ref); d.Ticket.Assignee == nil || d.Ticket.Assignee.ID != "c_a" {
		t.Fatalf("forgetting c_new cleared c_a's claim: %+v", d.Ticket.Assignee)
	}

	var mu sync.Mutex
	notify := map[string]int{}
	fx.app.OnChange(func(projectID, ticketID string) {
		mu.Lock()
		notify[ticketID]++
		mu.Unlock()
	})
	if err := fx.app.ForgetThread(ctx, "c_a"); err != nil {
		t.Fatal(err)
	}

	for _, ref := range []string{inProgress.Ref, archivedTicket.Ref} {
		after := snapshot(ref)
		if after.Ticket.Assignee != nil {
			t.Fatalf("%s still assigned after forget: %+v", ref, after.Ticket.Assignee)
		}
		want := before[ref].Ticket
		want.Assignee = nil
		if !reflect.DeepEqual(after.Ticket, want) {
			t.Fatalf("%s changed beyond its assignee:\nbefore=%+v\nafter=%+v", ref, before[ref].Ticket, after.Ticket)
		}
		if after.Ticket.Status != before[ref].Ticket.Status {
			t.Fatalf("%s status rewritten: %s → %s", ref, before[ref].Ticket.Status, after.Ticket.Status)
		}
		if !reflect.DeepEqual(after.Activity, before[ref].Activity) {
			t.Fatalf("%s activity changed by forget:\nbefore=%+v\nafter=%+v", ref, before[ref].Activity, after.Activity)
		}
		if len(after.Watchers) != 0 {
			t.Fatalf("%s watchers after forget = %v", ref, after.Watchers)
		}
	}
	if got := snapshot(inProgress.Ref).Ticket.Status; got != "in_progress" {
		t.Fatalf("in_progress ticket status = %s", got)
	}

	afterDone := snapshot(doneTicket.Ref)
	if !reflect.DeepEqual(afterDone.Ticket, before[doneTicket.Ref].Ticket) {
		t.Fatalf("done ticket changed bit-for-bit:\nbefore=%+v\nafter=%+v", before[doneTicket.Ref].Ticket, afterDone.Ticket)
	}
	if afterDone.Ticket.Assignee == nil || afterDone.Ticket.Assignee.ID != "c_a" {
		t.Fatalf("done ticket lost its assignee: %+v", afterDone.Ticket.Assignee)
	}
	if !reflect.DeepEqual(afterDone.Activity, before[doneTicket.Ref].Activity) {
		t.Fatalf("done ticket activity changed")
	}
	if len(afterDone.Watchers) != 0 {
		t.Fatalf("done ticket watchers after forget = %v", afterDone.Watchers)
	}

	afterOther := snapshot(other.Ref)
	if !reflect.DeepEqual(afterOther.Ticket, before[other.Ref].Ticket) {
		t.Fatalf("other thread's ticket changed:\nbefore=%+v\nafter=%+v", before[other.Ref].Ticket, afterOther.Ticket)
	}
	if len(afterOther.Watchers) != 1 || afterOther.Watchers[0] != "c_b" {
		t.Fatalf("other thread's watchers = %v", afterOther.Watchers)
	}

	afterReported := snapshot(reported.Ref)
	if afterReported.Ticket.Reporter != (ActorView{Kind: "thread", ID: "c_a", Name: "@fox"}) {
		t.Fatalf("reporter snapshot changed: %+v", afterReported.Ticket.Reporter)
	}
	if !reflect.DeepEqual(afterReported.Ticket, before[reported.Ref].Ticket) {
		t.Fatalf("reporter-only ticket changed:\nbefore=%+v\nafter=%+v", before[reported.Ref].Ticket, afterReported.Ticket)
	}

	mu.Lock()
	defer mu.Unlock()
	wantNotify := map[string]int{inProgress.ID: 1, archivedTicket.ID: 1, doneTicket.ID: 1}
	if !reflect.DeepEqual(notify, wantNotify) {
		t.Fatalf("change notifications = %+v, want each affected ticket once: %+v", notify, wantNotify)
	}
}

// assignee "new" is a sentinel, never a stored value: the owner create
// spawns a project room on the live thread route, the ticket commits
// first, and the room's label lands as the assignee in a second mutation —
// with its watch and its activity line.
func TestCreateNewAgentSpawnsRoomAndAssignsLabel(t *testing.T) {
	spawner := &fakeSpawner{thread: SpawnedThread{ID: "c_new", Label: "newbie", Title: "Board #1: Spawn me"}}
	route := func() (ThreadRoute, error) {
		return ThreadRoute{Provider: "prov", Model: "m1", Effort: enum.EffortHigh}, nil
	}
	fx := setupBoardOptions(t, Options{Spawner: spawner, ThreadRoute: route})
	ctx := context.Background()

	v, err := fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{Title: "Spawn me", Body: "do the thing", Assignee: "new"})
	if err != nil {
		t.Fatal(err)
	}
	if v.NewAgentError != "" {
		t.Fatalf("newAgentError = %q", v.NewAgentError)
	}
	if v.Assignee == nil || v.Assignee.ID != "c_new" || v.Assignee.Name != "@newbie" {
		t.Fatalf("assignee = %+v, want the spawned room's label", v.Assignee)
	}
	calls := spawner.snapshot()
	if len(calls) != 1 {
		t.Fatalf("spawn calls = %d, want 1", len(calls))
	}
	in := calls[0]
	if in.Project != "p_1" || in.Agent != "" || in.Provider != "prov" || in.Model != "m1" || in.Effort != enum.EffortHigh {
		t.Fatalf("spawn input = %+v", in)
	}
	for _, want := range []string{"ticket #1: Spawn me", "do the thing", "board get tool"} {
		if !strings.Contains(in.Prompt, want) {
			t.Fatalf("prompt lacks %q:\n%s", want, in.Prompt)
		}
	}
	if in.Title != "Board #1: Spawn me" {
		t.Fatalf("spawn title = %q", in.Title)
	}
	detail, err := fx.app.Get(ctx, "p_1", v.Ref, false)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, id := range detail.Watchers {
		found = found || id == "c_new"
	}
	if !found {
		t.Fatalf("spawned room is not a watcher: %v", detail.Watchers)
	}
	kinds := map[string]int{}
	for _, a := range detail.Activity {
		kinds[a.Kind+":"+a.Field]++
	}
	if kinds["created:"] != 1 || kinds["assigned:assignee"] != 1 {
		t.Fatalf("activity = %v, want created + assigned", kinds)
	}
}

// A project thread assigning "new" inherits its own room's runtime and
// effort; the owner route is not consulted.
func TestUpdateNewAgentInheritsThreadRuntime(t *testing.T) {
	spawner := &fakeSpawner{thread: SpawnedThread{ID: "c_new", Label: "newbie", Title: "Board #1: Delegate"}}
	fx := setupBoardOptions(t, Options{Spawner: spawner})
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Delegate")

	by := valueobject.ThreadActor("c_a", "fox", "Fox room")
	assignee, status := "new", "todo"
	updated, err := fx.app.Update(ctx, "p_1", by, v.Ref, UpdateInput{Assignee: &assignee, Status: &status})
	if err != nil {
		t.Fatal(err)
	}
	if updated.NewAgentError != "" || updated.Status != "todo" {
		t.Fatalf("update view = %+v", updated)
	}
	if updated.Assignee == nil || updated.Assignee.ID != "c_new" || updated.Assignee.Name != "@newbie" {
		t.Fatalf("assignee = %+v", updated.Assignee)
	}
	calls := spawner.snapshot()
	if len(calls) != 1 {
		t.Fatalf("spawn calls = %d, want 1", len(calls))
	}
	in := calls[0]
	if in.Agent != "" || in.Provider != "prov" || in.Model != "m1" || in.Effort != enum.EffortHigh {
		t.Fatalf("spawn did not inherit the thread runtime: %+v", in)
	}
	if !strings.Contains(in.Prompt, "ticket #1: Delegate") || in.Title != "Board #1: Delegate" {
		t.Fatalf("spawn prompt/title = %q / %q", in.Prompt, in.Title)
	}
}

// With no spawner the operation is unavailable; with an owner route that
// names nothing it refuses before the ticket mutates.
func TestNewAgentValidationHappensBeforeMutation(t *testing.T) {
	ctx := context.Background()

	fx := setupBoard(t)
	if _, err := fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{Title: "No spawner", Assignee: "new"}); status(err) != 503 {
		t.Fatalf("no spawner status = %d err = %v", status(err), err)
	}

	spawner := &fakeSpawner{}
	fx = setupBoardOptions(t, Options{
		Spawner:     spawner,
		ThreadRoute: func() (ThreadRoute, error) { return ThreadRoute{}, nil },
	})
	if _, err := fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{Title: "No route", Assignee: "new"}); status(err) != 409 || !strings.Contains(err.Error(), "default thread model") {
		t.Fatalf("unassigned route err = %v", err)
	}
	if list, err := fx.app.List(ctx, "p_1", drepo.TicketFilter{}); err != nil || list.Total != 0 {
		t.Fatalf("refused create still stored a ticket: %+v err=%v", list, err)
	}
	if len(spawner.snapshot()) != 0 {
		t.Fatal("spawner ran for a refused assignment")
	}
}

// A spawn that fails after the ticket's own mutation committed is feedback
// on the view, not a transport error: the ticket keeps its other changes
// and stays unassigned.
func TestNewAgentSpawnFailureKeepsTicketChange(t *testing.T) {
	spawner := &fakeSpawner{err: errors.New("dial tcp: connection refused")}
	route := func() (ThreadRoute, error) { return ThreadRoute{Provider: "prov", Model: "m1"}, nil }
	fx := setupBoardOptions(t, Options{Spawner: spawner, ThreadRoute: route})
	ctx := context.Background()

	v, err := fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{Title: "Half done", Body: "kept", Priority: "high", Assignee: "new"})
	if err != nil {
		t.Fatalf("spawn failure became a transport error: %v", err)
	}
	if v.NewAgentError == "" || !strings.Contains(v.NewAgentError, "the ticket changed, but the new agent could not be assigned") || !strings.Contains(v.NewAgentError, "internal error") {
		t.Fatalf("newAgentError = %q", v.NewAgentError)
	}
	if v.Assignee != nil || v.Priority != "high" || v.Title != "Half done" {
		t.Fatalf("ticket view = %+v", v)
	}
	detail, err := fx.app.Get(ctx, "p_1", v.Ref, false)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Ticket.Assignee != nil {
		t.Fatalf("failed spawn left an assignee: %+v", detail.Ticket.Assignee)
	}

	// The update path reports the same way: the field change commits, the
	// assignment does not.
	status, assignee := "review", "new"
	updated, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Status: &status, Assignee: &assignee})
	if err != nil {
		t.Fatal(err)
	}
	if updated.NewAgentError == "" || updated.Status != "review" || updated.Assignee != nil {
		t.Fatalf("update after spawn failure = %+v", updated)
	}
}
