package appboard

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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

type boardFixture struct {
	app   *App
	repo  *repoboard.Repository
	files *repoupload.Store
	waker *fakeWaker
	delay time.Duration
}

func setupBoard(t *testing.T) boardFixture {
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
	app := New(repo, testThreads{
		"c_a":     {ID: "c_a", ProjectID: "p_1", Label: "fox", Title: "Fox room"},
		"c_b":     {ID: "c_b", ProjectID: "p_1", Label: "bear", Title: "Bear room"},
		"c_other": {ID: "c_other", ProjectID: "p_2", Label: "owl", Title: "Other room"},
		"c_none":  {ID: "c_none", ProjectID: "", Label: "free", Title: "Free room"},
	}, files, waker, Options{WakeDelay: delay})
	t.Cleanup(app.Close)
	return boardFixture{app: app, repo: repo, files: files, waker: waker, delay: delay}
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
