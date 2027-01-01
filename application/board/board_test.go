package appboard

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoboard "github.com/jahrulnr/nusashell/infrastructure/repository/board"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
	"github.com/jahrulnr/nusashell/migration"
)

// testThreads is the board's ThreadInfo fake: rooms is the stored record
// set, errs makes Exists fail for an id while its room still exists, and
// probes counts Exists calls so a test can prove per-response dedup.
type testThreads struct {
	mu     sync.Mutex
	rooms  map[string]drepo.ConversationInfo
	errs   map[string]error
	probes map[string]int
}

func (t *testThreads) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	info, ok := t.rooms[id]
	if !ok {
		return drepo.ConversationInfo{}, apperror.NewNotFoundError("conversation "+id, nil)
	}
	return info, nil
}

func (t *testThreads) List(context.Context) ([]drepo.ConversationInfo, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]drepo.ConversationInfo, 0, len(t.rooms))
	for _, info := range t.rooms {
		out = append(out, info)
	}
	return out, nil
}

func (t *testThreads) Exists(_ context.Context, id string) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.probes[id]++
	if err := t.errs[id]; err != nil {
		return false, err
	}
	_, ok := t.rooms[id]
	return ok, nil
}

// remove drops id's stored room — the deletion board reads must see.
func (t *testThreads) remove(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.rooms, id)
}

// fail makes Exists answer err for id while the room still exists.
func (t *testThreads) fail(id string, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.errs[id] = err
}

func (t *testThreads) probeCount(id string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.probes[id]
}

type wakeCall struct{ convID, text string }

type fakeWaker struct {
	mu      sync.Mutex
	calls   []wakeCall
	errs    map[string]error
	outcome WakeOutcome
	gate    chan struct{} // when non-nil, Wake records the call then blocks until it closes
}

func (w *fakeWaker) Wake(_ context.Context, convID, text string) (WakeOutcome, error) {
	w.mu.Lock()
	w.calls = append(w.calls, wakeCall{convID: convID, text: text})
	err := w.errs[convID]
	out := w.outcome
	w.mu.Unlock()
	if w.gate != nil {
		<-w.gate
	}
	return out, err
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

// syncBuffer is the log sink for tests whose wake flush runs on a timer
// goroutine: slog writes and the test's String read need a happens-before edge.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type boardFixture struct {
	app   *App
	repo  *repoboard.Repository
	files *repoupload.Store
	waker *fakeWaker
	// threads is the ThreadInfo fake the app reads — tests remove rooms or
	// fail probes through it.
	threads *testThreads
	delay   time.Duration
	// uploadDir is where the upload store keeps bytes, for tests that prove
	// nothing was left behind.
	uploadDir string
}

// flushPending runs the flush convID's queued batch's own timer would run:
// bound to the batch currently pending, like the AfterFunc callback.
func (fx boardFixture) flushPending(convID string) {
	fx.app.wakeMu.Lock()
	batch := fx.app.pending[convID]
	fx.app.wakeMu.Unlock()
	fx.app.flushWake(convID, batch)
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
	threads := &testThreads{
		rooms: map[string]drepo.ConversationInfo{
			"c_a":     {ID: "c_a", ProjectID: "p_1", Label: "fox", Title: "Fox room", ProviderID: "prov", ModelID: "m1", Effort: "high"},
			"c_b":     {ID: "c_b", ProjectID: "p_1", Label: "bear", Title: "Bear room"},
			"c_other": {ID: "c_other", ProjectID: "p_2", Label: "owl", Title: "Other room"},
			"c_none":  {ID: "c_none", ProjectID: "", Label: "free", Title: "Free room"},
		},
		errs:   map[string]error{},
		probes: map[string]int{},
	}
	app := New(repo, threads, files, waker, opts)
	t.Cleanup(app.Close)
	return boardFixture{app: app, repo: repo, files: files, waker: waker, threads: threads, delay: delay, uploadDir: filepath.Join(dir, "uploads")}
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
	if _, err := fx.app.Get(ctx, "p_2", v.Ref, false, DetailQuery{}); status(err) != 404 {
		t.Fatalf("other project ticket status=%d err=%v", status(err), err)
	}
	if _, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{}); err != nil {
		t.Fatalf("same project get: %v", err)
	}
}

func TestGetEmptyTicketRefHasRequiredMessage(t *testing.T) {
	fx := setupBoard(t)
	_, err := fx.app.Get(context.Background(), "p_1", "", false, DetailQuery{})
	if err == nil || err.Error() != `ticket ref is required: "#12", "12", or the ticket id` {
		t.Fatalf("empty ticket ref error = %v", err)
	}
	_, err = fx.app.Get(context.Background(), "p_1", "#x", false, DetailQuery{})
	if err == nil || err.Error() != "ticket ref must be #12, 12, or a ticket id" {
		t.Fatalf("malformed ticket ref error = %v", err)
	}
}

// removedFlag reads the tri-state actor flag: present distinguishes a
// definitive answer (true/false) from an undecided lookup (absent).
func removedFlag(a ActorView) (removed, present bool) {
	if a.Removed == nil {
		return false, false
	}
	return *a.Removed, true
}

func TestGetMarksRemovedThreadActors(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Actor rooms")
	fox := valueobject.ThreadActor("c_a", "fox", "Fox room")
	bear := valueobject.ThreadActor("c_b", "bear", "Bear room")
	for _, body := range []string{"fox one", "fox two"} {
		if _, err := fx.app.Comment(ctx, "p_1", fox, v.Ref, CommentInput{Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := fx.app.Comment(ctx, "p_1", bear, v.Ref, CommentInput{Body: "bear note"}); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Body: "owner note"}); err != nil {
		t.Fatal(err)
	}
	// A status move by the bear room lands in activity with the same actor
	// snapshot a comment carries.
	todo := "todo"
	if _, err := fx.app.Update(ctx, "p_1", bear, v.Ref, UpdateInput{Status: &todo}); err != nil {
		t.Fatal(err)
	}

	fx.threads.remove("c_a")
	detail, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	foxComments, bearComments, ownerComments := 0, 0, 0
	for _, c := range detail.Comments {
		switch c.Author.ID {
		case "c_a":
			foxComments++
			if removed, ok := removedFlag(c.Author); !ok || !removed || c.Author.Name != "@fox" {
				t.Fatalf("removed comment author = %+v, want snapshot kept with removed:true", c.Author)
			}
		case "c_b":
			bearComments++
			if removed, ok := removedFlag(c.Author); !ok || removed {
				t.Fatalf("live comment author not definitively false: %+v", c.Author)
			}
		default:
			ownerComments++
			if _, ok := removedFlag(c.Author); ok {
				t.Fatalf("owner flagged removed: %+v", c.Author)
			}
		}
	}
	if foxComments != 2 || bearComments != 1 || ownerComments != 1 {
		t.Fatalf("comment authors = %d fox, %d bear, %d owner", foxComments, bearComments, ownerComments)
	}
	foxActivity, bearActivity := 0, 0
	for _, a := range detail.Activity {
		switch a.Actor.ID {
		case "c_a":
			foxActivity++
			if removed, ok := removedFlag(a.Actor); !ok || !removed {
				t.Fatalf("removed activity actor = %+v", a.Actor)
			}
		case "c_b":
			bearActivity++
			if removed, ok := removedFlag(a.Actor); !ok || removed {
				t.Fatalf("live activity actor not definitively false: %+v", a.Actor)
			}
		}
	}
	if foxActivity == 0 || bearActivity == 0 {
		t.Fatalf("activity carried %d fox, %d bear actors — comments write activity too", foxActivity, bearActivity)
	}
	// c_a names several comments and activity rows yet probes once; owner
	// actors are never probed.
	if got := fx.threads.probeCount("c_a"); got != 1 {
		t.Fatalf("c_a probed %d times, want 1 per response", got)
	}
	if got := fx.threads.probeCount(""); got != 0 {
		t.Fatalf("empty id probed %d times", got)
	}
}

func TestGetCommentMarksRemovedAuthor(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Actor rooms")
	fox := valueobject.ThreadActor("c_a", "fox", "Fox room")
	comment, err := fx.app.Comment(ctx, "p_1", fox, v.Ref, CommentInput{Body: "fox note"})
	if err != nil {
		t.Fatal(err)
	}
	fx.threads.remove("c_a")
	view, err := fx.app.GetComment(ctx, "p_1", v.Ref, comment.ID)
	if err != nil {
		t.Fatal(err)
	}
	if removed, ok := removedFlag(view.Author); !ok || !removed || view.Author.Name != "@fox" {
		t.Fatalf("removed comment author = %+v", view.Author)
	}
}

func TestGetActorProbeFailureKeepsSnapshot(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Actor rooms")
	fox := valueobject.ThreadActor("c_a", "fox", "Fox room")
	if _, err := fx.app.Comment(ctx, "p_1", fox, v.Ref, CommentInput{Body: "fox note"}); err != nil {
		t.Fatal(err)
	}
	// The room still exists; only the probe fails. The read must answer
	// with the snapshot untouched and the flag absent — not "removed",
	// and not a definitive "live" the wire would claim.
	fx.threads.fail("c_a", errors.New("room store unavailable"))
	detail, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range detail.Comments {
		if c.Author.ID == "c_a" && (c.Author.Removed != nil || c.Author.Name != "@fox") {
			t.Fatalf("probe failure changed the author view: %+v", c.Author)
		}
	}
	view, err := fx.app.GetComment(ctx, "p_1", v.Ref, detail.Comments[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Author.Removed != nil {
		t.Fatalf("probe failure flagged the single read: %+v", view.Author)
	}
}

func TestActorStatusAnswersDeterminedIdsOnly(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	// c_a is stored, c_gone never was, c_err exists but its probe fails —
	// the map must carry the first two and leave the third absent.
	fx.threads.fail("c_err", errors.New("room store unavailable"))
	fx.threads.rooms["c_err"] = drepo.ConversationInfo{ID: "c_err", ProjectID: "p_1"}
	out, err := fx.app.ActorStatus(ctx, "p_1", []string{"c_a", "c_gone", "c_err", "c_a"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"c_a": false, "c_gone": true}
	if len(out) != len(want) {
		t.Fatalf("actor status = %v, want %v", out, want)
	}
	for id, removed := range want {
		if out[id] != removed {
			t.Fatalf("actor status[%q] = %v, want %v (all: %v)", id, out[id], removed, out)
		}
	}
	if _, ok := out["c_err"]; ok {
		t.Fatalf("failed lookup answered %v, want the id absent", out["c_err"])
	}
	// A room deleted after an earlier true re-answers false — re-creation
	// is a fact the next probe owns, not a sticky flag.
	fx.threads.remove("c_a")
	out, err = fx.app.ActorStatus(ctx, "p_1", []string{"c_a"})
	if err != nil {
		t.Fatal(err)
	}
	if out["c_a"] != true {
		t.Fatalf("removed room answered %v, want true", out["c_a"])
	}
	fx.threads.rooms["c_a"] = drepo.ConversationInfo{ID: "c_a", ProjectID: "p_1"}
	out, err = fx.app.ActorStatus(ctx, "p_1", []string{"c_a"})
	if err != nil {
		t.Fatal(err)
	}
	if out["c_a"] != false {
		t.Fatalf("recreated room answered %v, want false", out["c_a"])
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

func TestTerminalStatusTransitionDoesNotWakeWatchers(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Ship the thing")
	if err := fx.app.Watch(ctx, "p_1", "c_a", v.Ref); err != nil {
		t.Fatal(err)
	}

	// open puts the ticket in a working status and consumes the wake that
	// leaving a closed status earns, so the next assertion starts silent.
	open := func(status string) {
		t.Helper()
		s := status
		if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Status: &s}); err != nil {
			t.Fatalf("open %s: %v", status, err)
		}
		waitFor(t, "the "+status+" wake", 2*time.Second, func() bool { return len(fx.waker.snapshot()) >= 1 })
		fx.waker.clear()
	}
	// close moves the ticket into a closed status and asserts it woke nobody:
	// the rule reads the status it lands on, never the one it left.
	close := func(status string) {
		t.Helper()
		s := status
		start := time.Now()
		if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Status: &s}); err != nil {
			t.Fatalf("close %s: %v", status, err)
		}
		waitPast(start, 2*fx.delay)
		if calls := fx.waker.snapshot(); len(calls) != 0 {
			t.Fatalf("a %s transition woke the watcher: %+v", status, calls)
		}
	}

	// review → done, then the same from a working status: any X → done ends
	// the ticket, not only the review column.
	open("review")
	close("done")
	open("in_progress")
	close("done")
	// X → canceled follows the same rule, from whichever column.
	open("in_progress")
	close("canceled")
	open("review")
	close("canceled")

	// A reopen is news again — it proves the silences above came from the
	// rule, not from a stopped waker.
	review := "review"
	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Status: &review}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the reopen wake", 2*time.Second, func() bool { return len(fx.waker.snapshot()) >= 1 })
	if text := fx.waker.snapshot()[0].text; !strings.Contains(text, "changed status from canceled to review") {
		t.Fatalf("reopen wake lacks the transition:\n%s", text)
	}
	fx.waker.clear()

	// A patch that closes the ticket *and* changes another field is silent as
	// a whole: done and canceled end the work, so even the labels line is not
	// news. Each close lands from review again, and a sentinel comment at the
	// end proves the waker still answers.
	labels := []string{"shipped"}
	for i, closed := range []string{"done", "canceled"} {
		if i > 0 {
			reopen := "review"
			if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Status: &reopen}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the reopen wake", 2*time.Second, func() bool { return len(fx.waker.snapshot()) >= 1 })
			fx.waker.clear()
		}
		s := closed
		start := time.Now()
		if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Status: &s, Labels: &labels}); err != nil {
			t.Fatalf("close with labels to %s: %v", closed, err)
		}
		waitPast(start, 2*fx.delay)
		if calls := fx.waker.snapshot(); len(calls) != 0 {
			t.Fatalf("a %s patch with labels woke the watcher: %+v", closed, calls)
		}
	}
	if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Body: "sentinel"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the sentinel wake", 2*time.Second, func() bool { return len(fx.waker.snapshot()) >= 1 })
	calls := fx.waker.snapshot()
	if len(calls) != 1 || strings.Contains(calls[0].text, "changed labels") || strings.Contains(calls[0].text, "changed status") {
		t.Fatalf("sentinel wake = %+v, want one call with neither a labels nor a status line", calls)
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

// A burst across several tickets is one wake: every line lands in the same
// batched text and the ladder's delivery outcome is logged for the acceptance
// read.
func TestWakeBurstDeliversOneBatchedEvent(t *testing.T) {
	logs := &syncBuffer{}
	fx := setupBoardOptions(t, Options{Log: slog.New(slog.NewTextHandler(logs, nil))})
	ctx := context.Background()
	refs := make([]string, 0, 5)
	for range 5 {
		v := createFixtureTicket(t, fx.app, "Burst ticket")
		if err := fx.app.Watch(ctx, "p_1", "c_a", v.Ref); err != nil {
			t.Fatal(err)
		}
		refs = append(refs, v.Ref)
	}
	fx.waker.outcome = WakeOutcome{Delivery: "steer"}
	start := time.Now()
	for _, ref := range refs {
		if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), ref, CommentInput{Body: "ping"}); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "one batched wake", 2*time.Second, func() bool { return len(fx.waker.snapshot()) >= 1 })
	waitPast(start, 2*fx.delay)
	calls := fx.waker.snapshot()
	if len(calls) != 1 {
		t.Fatalf("wake calls = %d, want exactly 1: %+v", len(calls), calls)
	}
	if got := strings.Count(calls[0].text, "\n- "); got != 5 {
		t.Fatalf("wake lines = %d, want 5:\n%s", got, calls[0].text)
	}
	if !strings.Contains(logs.String(), "delivery=steer") {
		t.Fatalf("log lacks delivery=steer:\n%s", logs.String())
	}
}

// A burst larger than the cap keeps the first lines in arrival order, counts
// the rest in one line, and keeps the board pointer last.
func TestWakeBurstCapsTheText(t *testing.T) {
	fx := setupBoard(t)
	lines := make([]string, 0, 25)
	for i := 1; i <= 25; i++ {
		lines = append(lines, "- ticket changed")
	}
	fx.app.addWakeEntry("c_a", "tk_cap", "#1", lines)
	fx.flushPending("c_a")
	calls := fx.waker.snapshot()
	if len(calls) != 1 {
		t.Fatalf("wake calls = %d, want 1", len(calls))
	}
	text := calls[0].text
	if got := strings.Count(text, "\n- ticket changed"); got != 20 {
		t.Fatalf("kept lines = %d, want 20:\n%s", got, text)
	}
	if !strings.Contains(text, "…and 5 more tickets changed.") {
		t.Fatalf("cap line missing:\n%s", text)
	}
	if !strings.HasSuffix(text, "Read a ticket with the board get tool before acting on it.") {
		t.Fatalf("footer not last:\n%s", text)
	}
	if strings.Index(text, "…and 5 more") > strings.Index(text, "Read a ticket") {
		t.Fatalf("cap line sits after the footer:\n%s", text)
	}
}

// A skipped delivery is an answer, not a failure: the watch stays and nothing
// is logged as an error — the change remains on the board for the next wake.
func TestWakeSkippedKeepsTheWatch(t *testing.T) {
	logs := &syncBuffer{}
	fx := setupBoardOptions(t, Options{Log: slog.New(slog.NewTextHandler(logs, nil))})
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Skipped wake")
	if err := fx.app.Watch(ctx, "p_1", "c_a", v.Ref); err != nil {
		t.Fatal(err)
	}
	fx.waker.outcome = WakeOutcome{Delivery: "skipped", Reason: "permission"}
	if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Body: "still here?"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the skipped wake", 2*time.Second, func() bool { return len(fx.waker.snapshot()) >= 1 })
	waitPast(time.Now(), 2*fx.delay)
	watchers, err := fx.repo.Watchers(ctx, v.ID)
	if err != nil || len(watchers) != 1 {
		t.Fatalf("watchers = %+v, %v — a skip must keep the watch", watchers, err)
	}
	if strings.Contains(logs.String(), "could not wake") {
		t.Fatalf("a skip logged as an error:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "delivery=skipped") || !strings.Contains(logs.String(), "reason=permission") {
		t.Fatalf("log lacks the skip outcome:\n%s", logs.String())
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
	detail, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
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
	if _, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{}); status(err) != 404 {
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
	before, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	seen, err := fx.app.Get(ctx, "p_1", v.Ref, true, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if seen.Ticket.OwnerUnread {
		t.Fatal("ownerSeen did not clear unread")
	}
	if len(seen.Activity) != len(before.Activity) {
		t.Fatalf("ownerSeen added activity: before=%d after=%d", len(before.Activity), len(seen.Activity))
	}
	after, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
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

// commentChangeRecorder counts the ordinary resource.changed hook and the
// targeted comment-change hook a mutation may fire.
type commentChangeRecorder struct {
	ordinary int
	targeted []CommentChange
}

// commentHooks wires the ordinary change broadcast, the targeted
// comment-change hook, and the meaning index a committed mutation emits.
func commentHooks(fx boardFixture) (*commentChangeRecorder, *fakeBoardSearch) {
	rec := &commentChangeRecorder{}
	fx.app.OnChange(func(projectID, ticketID string) { rec.ordinary++ })
	fx.app.OnCommentChange(func(projectID, ticketID string, change CommentChange) {
		rec.targeted = append(rec.targeted, change)
	})
	search := &fakeBoardSearch{}
	fx.app.UseBoardSearch(search)
	return rec, search
}

func queuedWakes(fx boardFixture) int {
	fx.app.wakeMu.Lock()
	defer fx.app.wakeMu.Unlock()
	return len(fx.app.pending)
}

func TestEditCommentRewritesOwnerBodyOnly(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Comment editing")
	data := []byte("kept evidence")
	comment, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{
		Body:  "first draft",
		Files: []FileInput{{Name: "evidence.txt", Data: data}},
	})
	if err != nil {
		t.Fatal(err)
	}
	before, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	rec, search := commentHooks(fx)

	edited, err := fx.app.EditComment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, comment.ID, "  second draft  ")
	if err != nil {
		t.Fatal(err)
	}
	// The view's createdAt comes back through storage (millisecond precision),
	// so it is compared against the detail read, not the in-memory comment.
	if edited.ID != comment.ID || edited.Body != "second draft" || edited.Author.Kind != "owner" ||
		!edited.CreatedAt.Equal(before.Comments[0].CreatedAt) || len(edited.Files) != 1 || edited.Files[0].ID != comment.Files[0].ID {
		t.Fatalf("edited view = %+v", edited)
	}
	if rec.ordinary != 0 || len(rec.targeted) != 1 {
		t.Fatalf("edit emitted ordinary=%d targeted=%d, want 0/1", rec.ordinary, len(rec.targeted))
	}
	change := rec.targeted[0]
	if change != (CommentChange{ID: comment.ID, Deleted: false}) {
		t.Fatalf("edit change = %+v", change)
	}
	if got := countReindexed(search, v.ID); got != 1 {
		t.Fatalf("reindex calls = %d, want 1", got)
	}
	after, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if !after.Ticket.UpdatedAt.Equal(before.Ticket.UpdatedAt) {
		t.Fatalf("edit touched ticket timestamps: %v -> %v", before.Ticket.UpdatedAt, after.Ticket.UpdatedAt)
	}
	if len(after.Activity) != len(before.Activity) {
		t.Fatalf("edit added activity: before=%d after=%d", len(before.Activity), len(after.Activity))
	}
	if len(after.Comments) != 1 || after.Comments[0].Body != "second draft" {
		t.Fatalf("detail comments = %+v", after.Comments)
	}
	if n := queuedWakes(fx); n != 0 {
		t.Fatalf("edit queued %d wake batches", n)
	}
	if _, _, _, err := fx.app.File(ctx, "p_1", v.Ref, comment.Files[0].ID); err != nil {
		t.Fatalf("edit lost the attachment: %v", err)
	}
}

func TestEditCommentRefusals(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Rules ticket")
	other := createFixtureTicket(t, fx.app, "Other ticket")
	ownerComment, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Body: "owner note"})
	if err != nil {
		t.Fatal(err)
	}
	thread := valueobject.ThreadActor("c_a", "fox", "Fox room")
	threadComment, err := fx.app.Comment(ctx, "p_1", thread, v.Ref, CommentInput{Body: "thread note"})
	if err != nil {
		t.Fatal(err)
	}
	otherComment, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), other.Ref, CommentInput{Body: "elsewhere"})
	if err != nil {
		t.Fatal(err)
	}
	attachmentOnly, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{
		Files: []FileInput{{Name: "only.txt", Data: []byte("x")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec, search := commentHooks(fx)

	if _, err := fx.app.EditComment(ctx, "p_1", thread, v.Ref, ownerComment.ID, "thread edit"); status(err) != 403 {
		t.Fatalf("thread actor edit status=%d err=%v", status(err), err)
	}
	if _, err := fx.app.EditComment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, threadComment.ID, "owner over thread"); status(err) != 403 {
		t.Fatalf("thread comment edit status=%d err=%v", status(err), err)
	}
	if _, err := fx.app.EditComment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, "cm_missing", "ghost"); status(err) != 404 {
		t.Fatalf("unknown comment status=%d err=%v", status(err), err)
	}
	if _, err := fx.app.EditComment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, otherComment.ID, "wrong ticket"); status(err) != 404 {
		t.Fatalf("wrong-ticket comment status=%d err=%v", status(err), err)
	}
	if _, err := fx.app.EditComment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, ownerComment.ID, "   "); status(err) != 400 {
		t.Fatalf("empty text-only edit status=%d err=%v", status(err), err)
	}
	if rec.ordinary != 0 || len(rec.targeted) != 0 || countReindexed(search, v.ID) != 0 || countReindexed(search, other.ID) != 0 {
		t.Fatalf("refused edits emitted: ordinary=%d targeted=%d reindexed=%d", rec.ordinary, len(rec.targeted), countReindexed(search, v.ID)+countReindexed(search, other.ID))
	}

	// An attachment-only comment may keep an empty body — the change names
	// the id and flags no deletion; the body itself never leaves the event.
	edited, err := fx.app.EditComment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, attachmentOnly.ID, " ")
	if err != nil || edited.Body != "" || len(edited.Files) != 1 {
		t.Fatalf("attachment-only empty edit = %+v err=%v", edited, err)
	}
	if rec.ordinary != 0 || len(rec.targeted) != 1 || rec.targeted[0] != (CommentChange{ID: attachmentOnly.ID, Deleted: false}) {
		t.Fatalf("empty-body edit emitted ordinary=%d targeted=%+v", rec.ordinary, rec.targeted)
	}

	// Archived tickets refuse comment changes.
	archived, err := fx.app.Archive(ctx, "p_1", valueobject.OwnerActor(), v.Ref)
	if err != nil || !archived.Archived {
		t.Fatalf("archive = %+v err=%v", archived, err)
	}
	beforeOrdinary, beforeTargeted := rec.ordinary, len(rec.targeted)
	if _, err := fx.app.EditComment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, ownerComment.ID, "too late"); status(err) != 409 {
		t.Fatalf("archived edit status=%d err=%v", status(err), err)
	}
	if err := fx.app.DeleteComment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, ownerComment.ID); status(err) != 409 {
		t.Fatalf("archived delete status=%d err=%v", status(err), err)
	}
	if rec.ordinary != beforeOrdinary || len(rec.targeted) != beforeTargeted {
		t.Fatalf("archived refusals emitted changes: ordinary=%d targeted=%d", rec.ordinary, len(rec.targeted))
	}
}

func TestDeleteCommentRemovesRowFilesAndStaysSilent(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Deletable comment")
	data := []byte("doomed evidence")
	comment, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{
		Body:  "remove me",
		Files: []FileInput{{Name: "doomed.txt", Data: data}},
	})
	if err != nil {
		t.Fatal(err)
	}
	fileID := comment.Files[0].ID
	before, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	rec, search := commentHooks(fx)

	if err := fx.app.DeleteComment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, "cm_missing"); status(err) != 404 {
		t.Fatalf("unknown delete status=%d err=%v", status(err), err)
	}
	if rec.ordinary != 0 || len(rec.targeted) != 0 || countReindexed(search, v.ID) != 0 {
		t.Fatalf("refused delete emitted: ordinary=%d targeted=%d", rec.ordinary, len(rec.targeted))
	}
	if _, _, _, err := fx.app.File(ctx, "p_1", v.Ref, fileID); err != nil {
		t.Fatalf("file vanished before delete: %v", err)
	}

	if err := fx.app.DeleteComment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, comment.ID); err != nil {
		t.Fatal(err)
	}
	if rec.ordinary != 0 || len(rec.targeted) != 1 {
		t.Fatalf("delete emitted ordinary=%d targeted=%d, want 0/1", rec.ordinary, len(rec.targeted))
	}
	if change := rec.targeted[0]; change != (CommentChange{ID: comment.ID, Deleted: true}) {
		t.Fatalf("delete change = %+v", change)
	}
	if got := countReindexed(search, v.ID); got != 1 {
		t.Fatalf("reindex calls = %d, want 1", got)
	}
	if _, _, err := fx.files.Read(ctx, fileID); status(err) != 404 {
		t.Fatalf("stored file survived comment delete status=%d err=%v", status(err), err)
	}
	after, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Comments) != 0 || after.CommentsPage.Total != 0 {
		t.Fatalf("detail still lists the comment: %+v", after.Comments)
	}
	if len(after.Activity) != len(before.Activity) {
		t.Fatalf("delete added activity: before=%d after=%d", len(before.Activity), len(after.Activity))
	}
	if n := queuedWakes(fx); n != 0 {
		t.Fatalf("delete queued %d wake batches", n)
	}
	if err := fx.app.DeleteComment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, comment.ID); status(err) != 404 {
		t.Fatalf("second delete status=%d err=%v", status(err), err)
	}
	if len(rec.targeted) != 1 {
		t.Fatalf("repeat delete emitted another change: %+v", rec.targeted)
	}
}

// GetComment is the read a commentChange client makes: any stored comment
// answers — owner or thread authored, archived ticket or not — while a
// missing, wrong-ticket, or wrong-project id is the shared 404.
func TestGetCommentReadsAnyStoredComment(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Readable comments")
	other := createFixtureTicket(t, fx.app, "Other ticket")
	ownerComment, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{
		Body:  "owner note",
		Files: []FileInput{{Name: "ev.txt", Data: []byte("x")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	thread := valueobject.ThreadActor("c_a", "fox", "Fox room")
	threadComment, err := fx.app.Comment(ctx, "p_1", thread, v.Ref, CommentInput{Body: "thread note"})
	if err != nil {
		t.Fatal(err)
	}
	otherComment, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), other.Ref, CommentInput{Body: "elsewhere"})
	if err != nil {
		t.Fatal(err)
	}

	got, err := fx.app.GetComment(ctx, "p_1", v.Ref, ownerComment.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != ownerComment.ID || got.Body != "owner note" || got.Author.Kind != "owner" ||
		len(got.Files) != 1 || got.Files[0].Name != "ev.txt" || got.Files[0].Path != "" {
		t.Fatalf("owner comment view = %+v", got)
	}
	got, err = fx.app.GetComment(ctx, "p_1", v.Ref, threadComment.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != threadComment.ID || got.Body != "thread note" || got.Author.Kind != "thread" || got.Author.ID != "c_a" {
		t.Fatalf("thread comment view = %+v", got)
	}

	// Archived tickets still answer reads.
	if _, err := fx.app.Archive(ctx, "p_1", valueobject.OwnerActor(), v.Ref); err != nil {
		t.Fatal(err)
	}
	if got, err = fx.app.GetComment(ctx, "p_1", v.Ref, ownerComment.ID); err != nil || got.ID != ownerComment.ID {
		t.Fatalf("archived comment read = %+v err=%v", got, err)
	}

	for name, args := range map[string][3]string{
		"unknown comment":   {"p_1", v.Ref, "cm_missing"},
		"wrong ticket":      {"p_1", v.Ref, otherComment.ID},
		"wrong project":     {"p_2", v.Ref, ownerComment.ID},
		"unknown ticket":    {"p_1", "99", ownerComment.ID},
		"deleted ticket id": {"p_1", "tk_missing", ownerComment.ID},
	} {
		if _, err := fx.app.GetComment(ctx, args[0], args[1], args[2]); status(err) != 404 {
			t.Fatalf("%s status=%d err=%v", name, status(err), err)
		}
	}
}

// The comment-change callback runs after the board mutex unlocks, so a
// subscriber may call back into the app without deadlocking.
func TestCommentChangeCallbackRunsAfterUnlock(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Unlock check")
	comment, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Body: "note"})
	if err != nil {
		t.Fatal(err)
	}
	unlocked := false
	fx.app.OnCommentChange(func(projectID, ticketID string, change CommentChange) {
		if fx.app.mu.TryLock() {
			unlocked = true
			fx.app.mu.Unlock()
		}
	})
	if _, err := fx.app.EditComment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, comment.ID, "edited"); err != nil {
		t.Fatal(err)
	}
	if !unlocked {
		t.Fatal("comment-change callback ran while the board mutex was held")
	}
}

// Ordinary board operations keep the plain OnChange hook and never fire the
// targeted comment-change hook.
func TestOrdinaryBoardChangeSkipsCommentHook(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	rec, _ := commentHooks(fx)
	v := createFixtureTicket(t, fx.app, "Ordinary change")
	if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Body: "added"}); err != nil {
		t.Fatal(err)
	}
	if rec.ordinary == 0 || len(rec.targeted) != 0 {
		t.Fatalf("comment add emitted ordinary=%d targeted=%d, want >0/0", rec.ordinary, len(rec.targeted))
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
	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Status: &bad}); status(err) != 400 || !strings.Contains(err.Error(), "backlog, todo, in_progress, review, done, canceled") {
		t.Fatalf("invalid status error = %v", err)
	}
}

// canceled is a first-class status end to end: create and update accept it
// and the view reports it.
func TestCanceledStatusCreateAndUpdate(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Dropped work")
	canceled := "canceled"
	updated, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Status: &canceled})
	if err != nil || updated.Status != "canceled" {
		t.Fatalf("update canceled = %+v err %v", updated, err)
	}
	created, err := fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{Title: "Born canceled", Status: "canceled"})
	if err != nil || created.Status != "canceled" {
		t.Fatalf("create canceled = %+v err %v", created, err)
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
	if _, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{}); status(err) != 404 {
		t.Fatalf("deleted project board status=%d err=%v", status(err), err)
	}
	if err := fx.app.ProjectRestored(ctx, "p_1"); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{}); err != nil {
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
	if _, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{}); status(err) != 404 {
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
	detail, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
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
	detail2, err := fx.app.Get(ctx, "p_1", v2.Ref, false, DetailQuery{})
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
	detail, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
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
	detail, err = fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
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
// claim on non-terminal tickets. Statuses stay as they were, the activity log
// and reporter snapshots are never rewritten, terminal tickets are untouched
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
	canceledTicket, err := fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{
		Title: "fox canceled", Status: "canceled", Assignee: "@fox",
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
		d, err := fx.app.Get(ctx, "p_1", ref, false, DetailQuery{})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	before := map[string]TicketDetail{}
	for _, v := range []TicketView{inProgress, doneTicket, canceledTicket, archivedTicket, other, reported} {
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

	afterCanceled := snapshot(canceledTicket.Ref)
	if !reflect.DeepEqual(afterCanceled.Ticket, before[canceledTicket.Ref].Ticket) {
		t.Fatalf("canceled ticket changed bit-for-bit:\nbefore=%+v\nafter=%+v", before[canceledTicket.Ref].Ticket, afterCanceled.Ticket)
	}
	if afterCanceled.Ticket.Assignee == nil || afterCanceled.Ticket.Assignee.ID != "c_a" {
		t.Fatalf("canceled ticket lost its assignee: %+v", afterCanceled.Ticket.Assignee)
	}
	if !reflect.DeepEqual(afterCanceled.Activity, before[canceledTicket.Ref].Activity) {
		t.Fatalf("canceled ticket activity changed")
	}
	if len(afterCanceled.Watchers) != 0 {
		t.Fatalf("canceled ticket watchers after forget = %v", afterCanceled.Watchers)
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
	wantNotify := map[string]int{inProgress.ID: 1, archivedTicket.ID: 1, doneTicket.ID: 1, canceledTicket.ID: 1}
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
	if in.Dispatch.Source != valueobject.DispatchSourceBoard || in.Dispatch.Ref != "#1" || in.Dispatch.By == nil || in.Dispatch.By.Kind != valueobject.BoardActorKindOwner {
		t.Fatalf("owner spawn dispatch = %+v", in.Dispatch)
	}
	ownerLine, err := entity.NewUserMessage(valueobject.UserInput{Text: in.Prompt, Dispatch: &in.Dispatch, Origin: enum.TurnOriginBoard})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ownerLine.From(), "assigned by the owner") || !strings.Contains(ownerLine.Dispatch().Head(), "assigned by the owner") {
		t.Fatalf("owner from %q head %q", ownerLine.From(), ownerLine.Dispatch().Head())
	}
	detail, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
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

// The owner route may name a fusion instead of a runtime: assignee "new"
// validates on the fusion alone — no provider/model is required — and the
// spawn carries the id through for the room's first send to resolve.
func TestCreateNewAgentSpawnsFusionLead(t *testing.T) {
	spawner := &fakeSpawner{thread: SpawnedThread{ID: "c_new", Label: "newbie", Title: "Board #1: Spawn me"}}
	route := func() (ThreadRoute, error) { return ThreadRoute{Fusion: "fusion_pair"}, nil }
	fx := setupBoardOptions(t, Options{Spawner: spawner, ThreadRoute: route})
	ctx := context.Background()

	v, err := fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{Title: "Spawn me", Assignee: "new"})
	if err != nil {
		t.Fatal(err)
	}
	if v.NewAgentError != "" || v.Assignee == nil || v.Assignee.ID != "c_new" {
		t.Fatalf("create view = %+v", v)
	}
	calls := spawner.snapshot()
	if len(calls) != 1 {
		t.Fatalf("spawn calls = %d, want 1", len(calls))
	}
	in := calls[0]
	if in.Fusion != "fusion_pair" || in.Agent != "" || in.Provider != "" || in.Model != "" {
		t.Fatalf("spawn input = %+v, want the fusion alone", in)
	}
}

func TestThreadAssignNewCarriesBoardDispatch(t *testing.T) {
	spawner := &fakeSpawner{thread: SpawnedThread{ID: "c_new", Label: "newbie", Title: "Board #1: Spawn me"}}
	route := func() (ThreadRoute, error) {
		return ThreadRoute{Provider: "prov", Model: "m1"}, nil
	}
	fx := setupBoardOptions(t, Options{Spawner: spawner, ThreadRoute: route})
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Spawn me")
	assignee := "new"
	by := valueobject.ThreadActor("c_a", "fox", "Fox room")
	if _, err := fx.app.Update(ctx, "p_1", by, v.Ref, UpdateInput{Assignee: &assignee}); err != nil {
		t.Fatal(err)
	}
	calls := spawner.snapshot()
	if len(calls) != 1 || calls[0].Dispatch.By == nil || calls[0].Dispatch.By.Kind != valueobject.BoardActorKindThread || calls[0].Dispatch.By.ID != "c_a" {
		t.Fatalf("thread spawn dispatch = %+v", calls)
	}
	line, err := entity.NewUserMessage(valueobject.UserInput{Text: calls[0].Prompt, Dispatch: &calls[0].Dispatch, Origin: enum.TurnOriginBoard})
	if err != nil {
		t.Fatal(err)
	}
	if line.From() == "" || !strings.Contains(line.Dispatch().Head(), "assigned by @fox") {
		t.Fatalf("from %q head %q", line.From(), line.Dispatch().Head())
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
	detail, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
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

// The 8 Dec incident payload sent every field at once, most of them empty.
// It must be refused atomically: nothing on the ticket may move — not even
// the valid-looking status or the assignee.
func TestUpdateRejectsIncidentPayloadAtomically(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v, err := fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{
		Title: "Guard the board", Body: "the description", Kind: "bug", Priority: "high",
		Labels: []string{"backend"},
	})
	if err != nil {
		t.Fatal(err)
	}
	inProgress := "in_progress"
	reason := "waiting on the owner"
	blocked := true
	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Status: &inProgress, Blocked: &blocked, BlockedReason: &reason}); err != nil {
		t.Fatal(err)
	}
	before, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}

	empty := ""
	noLabels := []string{}
	unblocked := false
	// assignee "me" is what the incident sent; the empty title refuses the
	// patch before assignee resolution, exactly as on the wire.
	me := "me"
	payload := UpdateInput{
		Title: &empty, Body: &empty, Kind: &empty, Status: &inProgress, Priority: &empty,
		Labels: &noLabels, Assignee: &me, Blocked: &unblocked, BlockedReason: &empty,
	}
	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, payload); status(err) != 400 {
		t.Fatalf("incident payload status = %d err = %v", status(err), err)
	}
	after, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before.Ticket, after.Ticket) {
		t.Fatalf("refused update mutated the ticket:\nbefore %+v\nafter  %+v", before.Ticket, after.Ticket)
	}
}

// clear names the only fields an update may erase; each works alone and
// leaves every other field byte-identical.
func TestUpdateClearErasesBodyAndLabels(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v, err := fx.app.Create(ctx, "p_1", valueobject.OwnerActor(), CreateInput{
		Title: "Clear me", Body: "the description", Kind: "bug", Labels: []string{"backend", "auth"},
	})
	if err != nil {
		t.Fatal(err)
	}
	before, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}

	updated, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Clear: []string{"body"}})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Body != "" || updated.Labels == nil || len(updated.Labels) != 2 || updated.Title != before.Ticket.Title || updated.Status != before.Ticket.Status {
		t.Fatalf("clear body view = %+v", updated)
	}
	updated, err = fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Clear: []string{"labels"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Labels) != 0 || updated.Body != "" || updated.Title != before.Ticket.Title {
		t.Fatalf("clear labels view = %+v", updated)
	}
	// Duplicates and an empty clear list are both accepted shapes.
	todo := "todo"
	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Clear: []string{"body", "body"}, Status: &todo}); err != nil {
		t.Fatalf("duplicate clear + real change: %v", err)
	}
	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Clear: []string{}}); status(err) != 400 || apperror.As(err).Code() != "board_noop" {
		t.Fatalf("empty clear alone = status %d code %q err %v", status(err), apperror.As(err).Code(), err)
	}
}

// Empty values are refused with the rule that teaches the fix, and nothing
// mutates — not even when the same patch also carries a valid field.
func TestUpdateRejectsEmptyValues(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Empty values")
	review := "review"

	cases := []struct {
		name string
		in   UpdateInput
	}{
		{"empty title", UpdateInput{Title: new("")}},
		{"blank title", UpdateInput{Title: new("   ")}},
		{"empty body", UpdateInput{Body: new("")}},
		{"empty labels", UpdateInput{Labels: &[]string{}}},
		{"blank-only labels", UpdateInput{Labels: &[]string{"", "  "}}},
		{"empty blockedReason", UpdateInput{BlockedReason: new("")}},
		{"empty assignee", UpdateInput{Assignee: new("")}},
		{"empty kind", UpdateInput{Kind: new("")}},
		{"empty status", UpdateInput{Status: new("")}},
		{"empty priority", UpdateInput{Priority: new("")}},
		{"bogus clear", UpdateInput{Clear: []string{"bogus"}}},
		{"clear plus body", UpdateInput{Clear: []string{"body"}, Body: new("x")}},
		{"clear plus labels", UpdateInput{Clear: []string{"labels"}, Labels: &[]string{"x"}}},
		{"empty title beside a real change", UpdateInput{Title: new(""), Status: &review}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, tc.in); status(err) != 400 {
				t.Fatalf("status = %d err = %v", status(err), err)
			}
		})
	}
	after, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if after.Ticket.Status != "backlog" || after.Ticket.Title != "Empty values" {
		t.Fatalf("refused updates mutated the ticket: %+v", after.Ticket)
	}
}

// A patch that changes nothing is refused with the board_noop code before
// any write or watch; a real change next to the same value still lands.
func TestUpdateNoopIsRefused(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Noop")
	backlog := "backlog"

	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Status: &backlog}); status(err) != 400 || apperror.As(err).Code() != "board_noop" {
		t.Fatalf("same-status update = status %d code %q err %v", status(err), apperror.As(err).Code(), err)
	}
	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{}); status(err) != 400 || apperror.As(err).Code() != "board_noop" {
		t.Fatalf("empty patch = status %d code %q err %v", status(err), apperror.As(err).Code(), err)
	}
	if calls := fx.waker.snapshot(); len(calls) != 0 {
		t.Fatalf("refused no-op woke watchers: %+v", calls)
	}

	todo := "todo"
	updated, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Status: &todo})
	if err != nil || updated.Status != "todo" {
		t.Fatalf("real change = %+v err %v", updated, err)
	}
	// blocked:false alone on a live ticket is a no-op too — there is no
	// reason to clear — while on a blocked ticket it stays the way to
	// unblock and drop the reason.
	unblocked := false
	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Blocked: &unblocked}); apperror.As(err).Code() != "board_noop" {
		t.Fatalf("unblock of live ticket = %v", err)
	}
	reason := "held"
	blocked := true
	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Blocked: &blocked, BlockedReason: &reason}); err != nil {
		t.Fatal(err)
	}
	updated, err = fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Blocked: &unblocked})
	if err != nil || updated.Blocked || updated.BlockedReason != "" {
		t.Fatalf("unblock = %+v err %v", updated, err)
	}
}

// Watch and unwatch are owner-side bookkeeping: each commits the watcher
// set change and its one socket nudge, but never ticket activity, a wake,
// or a seen mark — for the thread added, the thread removed, or any other.
func TestWatcherChangesAreSilent(t *testing.T) {
	fx := setupBoard(t)
	fx.app.wakeDelay = time.Hour
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Silent watchers")
	if err := fx.app.Watch(ctx, "p_1", "c_b", v.Ref); err != nil {
		t.Fatal(err)
	}
	before, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var nudges [][2]string
	fx.app.OnChange(func(projectID, ticketID string) {
		mu.Lock()
		nudges = append(nudges, [2]string{projectID, ticketID})
		mu.Unlock()
	})
	pendingLen := func() int {
		fx.app.wakeMu.Lock()
		defer fx.app.wakeMu.Unlock()
		return len(fx.app.pending)
	}
	steps := []struct {
		name  string
		call  func() error
		watch []string
	}{
		{"watch", func() error { return fx.app.Watch(ctx, "p_1", "c_a", v.Ref) }, []string{"c_a", "c_b"}},
		{"unwatch", func() error { return fx.app.Unwatch(ctx, "p_1", "c_a", v.Ref) }, []string{"c_b"}},
	}
	wantNudges := 0
	for _, step := range steps {
		if err := step.call(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		after, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(after.Ticket, before.Ticket) || !reflect.DeepEqual(after.Comments, before.Comments) || !reflect.DeepEqual(after.Activity, before.Activity) {
			t.Fatalf("%s changed the ticket record", step.name)
		}
		if len(after.Watchers) != len(step.watch) {
			t.Fatalf("%s watchers = %v, want %v", step.name, after.Watchers, step.watch)
		}
		for _, id := range step.watch {
			if !slices.Contains(after.Watchers, id) {
				t.Fatalf("%s watchers = %v, want %v", step.name, after.Watchers, step.watch)
			}
		}
		wantNudges++
		mu.Lock()
		gotNudges := slices.Clone(nudges)
		mu.Unlock()
		if len(gotNudges) != wantNudges {
			t.Fatalf("%s change nudges = %v, want %d", step.name, gotNudges, wantNudges)
		}
		for _, n := range gotNudges {
			if n != [2]string{"p_1", v.ID} {
				t.Fatalf("%s nudge = %v, want (p_1, %s)", step.name, n, v.ID)
			}
		}
		if got := pendingLen(); got != 0 {
			t.Fatalf("%s left %d pending wakes", step.name, got)
		}
		if calls := fx.waker.snapshot(); len(calls) != 0 {
			t.Fatalf("%s woke a thread: %+v", step.name, calls)
		}
	}
}

// Owner-initiated removal must reach stale watches without a live project
// membership check.
func TestStaleWatchCanBeRemoved(t *testing.T) {
	fx := setupBoard(t)
	fx.app.wakeDelay = time.Hour
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Stale watch")
	now := time.Now()
	if err := fx.repo.Watch(ctx, v.ID, "c_other", now); err != nil {
		t.Fatal(err)
	}
	if err := fx.repo.Watch(ctx, v.ID, "c_missing", now); err != nil {
		t.Fatal(err)
	}
	for _, conv := range []string{"c_other", "c_missing"} {
		if err := fx.app.Unwatch(ctx, "p_1", conv, v.Ref); err != nil {
			t.Fatalf("unwatch %s: %v", conv, err)
		}
	}
	if err := fx.app.Watch(ctx, "p_1", "c_other", v.Ref); status(err) != 409 {
		t.Fatalf("watch by other project status=%d err=%v", status(err), err)
	}
	if err := fx.app.Watch(ctx, "p_1", "c_missing", v.Ref); status(err) != 404 {
		t.Fatalf("watch by missing thread status=%d err=%v", status(err), err)
	}
	detail, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Watchers) != 0 {
		t.Fatalf("watchers = %v, want none", detail.Watchers)
	}
	// The same ticket under another project's scope is still not found.
	if err := fx.app.Unwatch(ctx, "p_2", "c_other", v.ID); status(err) != 404 {
		t.Fatalf("cross-project unwatch status=%d err=%v", status(err), err)
	}
}

// Removing a watcher drops that ticket's queued wake entries: a batch
// holding only the removed ticket's lines never delivers, and the edits
// after the removal reach nobody because the watch itself is gone.
func TestUnwatchDropsTheQueuedWake(t *testing.T) {
	fx := setupBoard(t)
	fx.app.wakeDelay = time.Hour
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Batched wake")
	if err := fx.app.Watch(ctx, "p_1", "c_a", v.Ref); err != nil {
		t.Fatal(err)
	}
	before := "Before removal"
	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Title: &before}); err != nil {
		t.Fatal(err)
	}
	if err := fx.app.Unwatch(ctx, "p_1", "c_a", v.Ref); err != nil {
		t.Fatal(err)
	}
	fx.app.wakeMu.Lock()
	_, pending := fx.app.pending["c_a"]
	fx.app.wakeMu.Unlock()
	if pending {
		t.Fatal("unwatch left the emptied wake batch pending")
	}
	after := "After removal"
	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Title: &after}); err != nil {
		t.Fatal(err)
	}
	fx.flushPending("c_a")
	if calls := fx.waker.snapshot(); len(calls) != 0 {
		t.Fatalf("unwatched thread woke: %+v", calls)
	}
}

// A queued batch keeps one entry per ticket change: unwatching one ticket
// drops only its lines, and the surviving ticket's wake still delivers.
func TestUnwatchDropsOnlyThatTicketsQueuedLines(t *testing.T) {
	fx := setupBoard(t)
	fx.app.wakeDelay = time.Hour
	ctx := context.Background()
	a := createFixtureTicket(t, fx.app, "Ticket A")
	b := createFixtureTicket(t, fx.app, "Ticket B")
	for _, ref := range []string{a.Ref, b.Ref} {
		if err := fx.app.Watch(ctx, "p_1", "c_a", ref); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), a.Ref, CommentInput{Body: "alpha change"}); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), b.Ref, CommentInput{Body: "bravo change"}); err != nil {
		t.Fatal(err)
	}
	if err := fx.app.Unwatch(ctx, "p_1", "c_a", a.Ref); err != nil {
		t.Fatal(err)
	}
	fx.flushPending("c_a")
	calls := fx.waker.snapshot()
	if len(calls) != 1 {
		t.Fatalf("wake calls = %d, want 1: %+v", len(calls), calls)
	}
	text := calls[0].text
	if strings.Contains(text, "alpha change") || strings.Contains(text, a.Ref+" ") {
		t.Fatalf("wake carries the unwatched ticket:\n%s", text)
	}
	if !strings.Contains(text, "bravo change") || !strings.Contains(text, b.Ref+" ") {
		t.Fatalf("wake lost the surviving ticket's line:\n%s", text)
	}
}

// Entries flush in queue order across tickets and repeat visits of one
// ticket: flattening preserves the arrival order the line cap reads.
func TestWakeEntriesKeepQueueOrder(t *testing.T) {
	fx := setupBoard(t)
	fx.app.addWakeEntry("c_a", "tk_1", "#1", []string{"- first"})
	fx.app.addWakeEntry("c_a", "tk_2", "#2", []string{"- second", "- third"})
	fx.app.addWakeEntry("c_a", "tk_1", "#1", []string{"- fourth"})
	fx.flushPending("c_a")
	calls := fx.waker.snapshot()
	if len(calls) != 1 {
		t.Fatalf("wake calls = %d, want 1", len(calls))
	}
	text := calls[0].text
	pos := -1
	for _, want := range []string{"- first", "- second", "- third", "- fourth"} {
		i := strings.Index(text, want)
		if i < 0 {
			t.Fatalf("wake lacks %q:\n%s", want, text)
		}
		if i <= pos {
			t.Fatalf("wake out of order at %q:\n%s", want, text)
		}
		pos = i
	}
}

// Unwatch then rewatch does not resurrect the dropped entries: the old
// event never delivers, and the next change queues and delivers normally.
func TestRewatchDoesNotResurrectDroppedWake(t *testing.T) {
	fx := setupBoard(t)
	fx.app.wakeDelay = time.Hour
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Rewatch me")
	if err := fx.app.Watch(ctx, "p_1", "c_a", v.Ref); err != nil {
		t.Fatal(err)
	}
	old := "Old queued edit"
	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Title: &old}); err != nil {
		t.Fatal(err)
	}
	if err := fx.app.Unwatch(ctx, "p_1", "c_a", v.Ref); err != nil {
		t.Fatal(err)
	}
	if err := fx.app.Watch(ctx, "p_1", "c_a", v.Ref); err != nil {
		t.Fatal(err)
	}
	fresh := "Fresh edit after rewatch"
	if _, err := fx.app.Update(ctx, "p_1", valueobject.OwnerActor(), v.Ref, UpdateInput{Title: &fresh}); err != nil {
		t.Fatal(err)
	}
	fx.flushPending("c_a")
	calls := fx.waker.snapshot()
	if len(calls) != 1 {
		t.Fatalf("wake calls = %d, want 1: %+v", len(calls), calls)
	}
	text := calls[0].text
	if strings.Contains(text, "Old queued edit") || !strings.Contains(text, "Fresh edit after rewatch") {
		t.Fatalf("wake text =\n%s", text)
	}
}

// Refs are project-local: "#1" in p_1 and "#1" in p_2 are different tickets.
// Unwatch matches the immutable ticket id, so the same-ref ticket in the
// other project keeps its queued lines in the shared batch.
func TestUnwatchMatchesTicketIDNotRef(t *testing.T) {
	fx := setupBoard(t)
	fx.app.wakeDelay = time.Hour
	ctx := context.Background()
	a := createFixtureTicket(t, fx.app, "First project ticket")
	b, err := fx.app.Create(ctx, "p_2", valueobject.OwnerActor(), CreateInput{Title: "Second project ticket"})
	if err != nil {
		t.Fatal(err)
	}
	if a.Ref != "#1" || b.Ref != "#1" {
		t.Fatalf("refs = %q and %q, want both #1", a.Ref, b.Ref)
	}
	// repo.Watch bypasses the project-membership check on purpose: it sets
	// up the ref collision the ticket-id match exists for.
	now := time.Now()
	if err := fx.repo.Watch(ctx, a.ID, "c_a", now); err != nil {
		t.Fatal(err)
	}
	if err := fx.repo.Watch(ctx, b.ID, "c_a", now); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), a.Ref, CommentInput{Body: "first project note"}); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.app.Comment(ctx, "p_2", valueobject.OwnerActor(), b.Ref, CommentInput{Body: "second project note"}); err != nil {
		t.Fatal(err)
	}
	if err := fx.app.Unwatch(ctx, "p_1", "c_a", a.Ref); err != nil {
		t.Fatal(err)
	}
	fx.flushPending("c_a")
	calls := fx.waker.snapshot()
	if len(calls) != 1 {
		t.Fatalf("wake calls = %d, want 1: %+v", len(calls), calls)
	}
	text := calls[0].text
	if strings.Contains(text, "first project note") {
		t.Fatalf("wake carries the unwatched ticket:\n%s", text)
	}
	if !strings.Contains(text, "second project note") {
		t.Fatalf("wake lost the other project's same-ref ticket:\n%s", text)
	}
}

// A wake flushWake already detached is in delivery: the unwatch has no
// pending entry left to remove, and the delivery proceeds regardless. The
// gate holds Wake open so the unwatch lands mid-flight.
func TestDetachedWakeIsNotRetracted(t *testing.T) {
	fx := setupBoard(t)
	fx.app.wakeDelay = time.Hour
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "In flight")
	if err := fx.app.Watch(ctx, "p_1", "c_a", v.Ref); err != nil {
		t.Fatal(err)
	}
	fx.waker.gate = make(chan struct{})
	if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Body: "already delivering"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { fx.flushPending("c_a"); close(done) }()
	waitFor(t, "the wake to reach the waker", 2*time.Second, func() bool { return len(fx.waker.snapshot()) == 1 })
	if err := fx.app.Unwatch(ctx, "p_1", "c_a", v.Ref); err != nil {
		t.Fatal(err)
	}
	close(fx.waker.gate)
	<-done
	calls := fx.waker.snapshot()
	if len(calls) != 1 || !strings.Contains(calls[0].text, "already delivering") {
		t.Fatalf("detached wake calls = %+v", calls)
	}
}

// Deletion wakes reach the watchers the ticket had before it was deleted.
func TestDeleteStillWakesPreDeletionWatchers(t *testing.T) {
	fx := setupBoard(t)
	fx.app.wakeDelay = time.Hour
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Doomed ticket")
	if err := fx.app.Watch(ctx, "p_1", "c_a", v.Ref); err != nil {
		t.Fatal(err)
	}
	if err := fx.app.Delete(ctx, "p_1", valueobject.OwnerActor(), v.Ref); err != nil {
		t.Fatal(err)
	}
	fx.flushPending("c_a")
	calls := fx.waker.snapshot()
	if len(calls) != 1 {
		t.Fatalf("wake calls = %d, want 1: %+v", len(calls), calls)
	}
	if !strings.Contains(calls[0].text, "deleted it") {
		t.Fatalf("wake text =\n%s", calls[0].text)
	}
}

// failUnwatch makes repo.Unwatch fail so the test can prove a refused
// unwatch leaves the queued entries alone.
type failUnwatch struct{ drepo.Board }

func (failUnwatch) Unwatch(context.Context, string, string) error {
	return errors.New("unwatch failed")
}

func TestFailedUnwatchKeepsQueuedWake(t *testing.T) {
	fx := setupBoard(t)
	fx.app.wakeDelay = time.Hour
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Keep me queued")
	if err := fx.app.Watch(ctx, "p_1", "c_a", v.Ref); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Body: "still queued"}); err != nil {
		t.Fatal(err)
	}
	fx.app.repo = failUnwatch{fx.repo}
	if err := fx.app.Unwatch(ctx, "p_1", "c_a", v.Ref); err == nil {
		t.Fatal("unwatch succeeded against a failing repo")
	}
	fx.flushPending("c_a")
	calls := fx.waker.snapshot()
	if len(calls) != 1 || !strings.Contains(calls[0].text, "still queued") {
		t.Fatalf("wake calls = %+v, want the queued line delivered", calls)
	}
}

// Timer.Stop cannot recall a callback that already started: a stale flush
// bound to a dropped batch must leave the fresh batch a rewatch queued
// pending and untouched, and only that batch's own flush may deliver it.
func TestStaleWakeCallbackLeavesNewBatchPending(t *testing.T) {
	fx := setupBoard(t)
	fx.app.wakeDelay = time.Hour
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Stale timer")
	if err := fx.app.Watch(ctx, "p_1", "c_a", v.Ref); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Body: "old batch"}); err != nil {
		t.Fatal(err)
	}
	fx.app.wakeMu.Lock()
	batchA := fx.app.pending["c_a"]
	fx.app.wakeMu.Unlock()
	if batchA == nil {
		t.Fatal("comment queued no wake batch")
	}
	if err := fx.app.Unwatch(ctx, "p_1", "c_a", v.Ref); err != nil {
		t.Fatal(err)
	}
	if err := fx.app.Watch(ctx, "p_1", "c_a", v.Ref); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Body: "new batch"}); err != nil {
		t.Fatal(err)
	}
	fx.app.wakeMu.Lock()
	batchB := fx.app.pending["c_a"]
	fx.app.wakeMu.Unlock()
	if batchB == nil || batchB == batchA {
		t.Fatal("rewatch did not queue a fresh wake batch")
	}
	// A's timer fired late and its callback reaches flushWake after B queued.
	fx.app.flushWake("c_a", batchA)
	fx.app.wakeMu.Lock()
	still := fx.app.pending["c_a"]
	fx.app.wakeMu.Unlock()
	if still != batchB {
		t.Fatalf("stale callback disturbed the pending batch")
	}
	if calls := fx.waker.snapshot(); len(calls) != 0 {
		t.Fatalf("stale callback woke the thread: %+v", calls)
	}
	// B's own flush delivers exactly once and clears pending.
	fx.app.flushWake("c_a", batchB)
	calls := fx.waker.snapshot()
	if len(calls) != 1 || !strings.Contains(calls[0].text, "new batch") {
		t.Fatalf("wake calls = %+v, want the new batch delivered once", calls)
	}
	fx.app.wakeMu.Lock()
	_, left := fx.app.pending["c_a"]
	fx.app.wakeMu.Unlock()
	if left {
		t.Fatal("delivered batch still pending")
	}
}

// Paging: 250 comments walk three newest-first pages of 100/100/50 — the
// first with no cursor, the rest through commentsBefore. Rows come back
// ascending within each page and PageInfo names the older remainder.
func TestGetPagesCommentsBySeqCursor(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Paged comments")
	for i := range 250 {
		if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Body: "comment " + string(rune('a'+i/26)) + string(rune('a'+i%26))}); err != nil {
			t.Fatal(err)
		}
	}
	indexOf := func(body string) int {
		return int(body[len("comment ")]-'a')*26 + int(body[len("comment ")+1]-'a')
	}
	var cursor int64
	for page := range 3 {
		q := DetailQuery{Limit: 100}
		if page > 0 {
			q.CommentsBefore = cursor
		}
		d, err := fx.app.Get(ctx, "p_1", v.Ref, false, q)
		if err != nil {
			t.Fatal(err)
		}
		cp := d.CommentsPage
		if cp.Total != 250 {
			t.Fatalf("page %d commentsPage.Total = %d", page, cp.Total)
		}
		wantReturned := []int{100, 100, 50}[page]
		wantRemaining := []int{150, 50, 0}[page]
		wantFirst := []int{150, 50, 0}[page]
		if cp.Returned != wantReturned || len(d.Comments) != wantReturned || cp.Remaining != wantRemaining {
			t.Fatalf("page %d pageInfo = %+v returned=%d", page, cp, len(d.Comments))
		}
		if cp.HasMore != (wantRemaining > 0) {
			t.Fatalf("page %d HasMore = %v", page, cp.HasMore)
		}
		for j, c := range d.Comments {
			if got := indexOf(c.Body); got != wantFirst+j {
				t.Fatalf("page %d comment %d index = %d, want %d", page, j, got, wantFirst+j)
			}
		}
		if wantRemaining > 0 {
			if cp.NextCursor == 0 {
				t.Fatalf("page %d HasMore without NextCursor", page)
			}
			cursor = cp.NextCursor
		} else if cp.NextCursor != 0 {
			t.Fatalf("page %d NextCursor = %d on the last page", page, cp.NextCursor)
		}
	}
}

// Comments cursors: with neither cursor Get answers the newest page;
// commentsBefore walks older pages and commentsAfter walks newer ones —
// the two together are refused.
func TestGetCommentsCursorDirections(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Cursor comments")
	for i := range 5 {
		if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Body: "c" + string(rune('a'+i))}); err != nil {
			t.Fatal(err)
		}
	}
	bodies := func(ds []CommentView) []string {
		out := make([]string, len(ds))
		for i, c := range ds {
			out[i] = c.Body
		}
		return out
	}

	// CB5: no cursor answers the newest page — the two newest comments,
	// ascending within the page, HasMore with the smaller seq as cursor.
	d, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if got := bodies(d.Comments); !reflect.DeepEqual(got, []string{"cd", "ce"}) {
		t.Fatalf("CB5 comments = %v", got)
	}
	cp := d.CommentsPage
	if cp.Total != 5 || cp.Returned != 2 || cp.Remaining != 3 || !cp.HasMore || cp.NextCursor == 0 {
		t.Fatalf("CB5 commentsPage = %+v", cp)
	}
	// The cursor is the smallest seq of the returned page.
	all, _, err := fx.repo.Comments(ctx, v.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	seqOf := map[string]int64{}
	for _, c := range all {
		seqOf[c.Body()] = c.Seq()
	}
	if cp.NextCursor != seqOf["cd"] {
		t.Fatalf("CB5 NextCursor = %d, want smallest returned seq %d", cp.NextCursor, seqOf["cd"])
	}

	// CB6: feeding it back as commentsBefore returns the next older page,
	// no overlap.
	d2, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{CommentsBefore: cp.NextCursor, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if got := bodies(d2.Comments); !reflect.DeepEqual(got, []string{"cb", "cc"}) {
		t.Fatalf("CB6 comments = %v", got)
	}
	if d2.CommentsPage.Remaining != 1 || !d2.CommentsPage.HasMore {
		t.Fatalf("CB6 commentsPage = %+v", d2.CommentsPage)
	}
	d3, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{CommentsBefore: d2.CommentsPage.NextCursor, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if got := bodies(d3.Comments); !reflect.DeepEqual(got, []string{"ca"}) {
		t.Fatalf("CB6 last page comments = %v", got)
	}
	if d3.CommentsPage.Remaining != 0 || d3.CommentsPage.HasMore {
		t.Fatalf("CB6 last pageInfo = %+v", d3.CommentsPage)
	}

	// CB7: both cursors at once is refused.
	if _, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{CommentsAfter: 1, CommentsBefore: 3}); status(err) != 400 || !strings.Contains(err.Error(), "commentsAfter and commentsBefore are exclusive") {
		t.Fatalf("CB7 err = %v, want 400 exclusive", err)
	}

	// CB8: commentsAfter alone still walks forward; nextCursor is the
	// largest seq returned.
	d4, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{CommentsAfter: seqOf["ca"], Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if got := bodies(d4.Comments); !reflect.DeepEqual(got, []string{"cb", "cc"}) {
		t.Fatalf("CB8 comments = %v", got)
	}
	if d4.CommentsPage.NextCursor != seqOf["cc"] {
		t.Fatalf("CB8 NextCursor = %d, want largest returned seq %d", d4.CommentsPage.NextCursor, seqOf["cc"])
	}
}

// Paging: activity walks newest-first; the second page resumes through
// ActivityBefore and ends with HasMore false.
func TestGetPagesActivityNewestFirst(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Paged activity")
	agg, err := fx.repo.GetTicket(ctx, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	owner := valueobject.OwnerActor()
	acts := make([]entity.TicketActivity, 160)
	for i := range acts {
		acts[i] = entity.TicketActivity{
			TicketID: v.ID, Actor: owner, Kind: enum.TicketActivityEdited,
			Field: "title", From: "a", To: "to-" + string(rune('a'+i/26)) + string(rune('a'+i%26)), At: time.Now(),
		}
	}
	if err := fx.repo.SaveTicket(ctx, agg, acts); err != nil {
		t.Fatal(err)
	}
	d1, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(d1.Activity) != 100 {
		t.Fatalf("first page activity = %d", len(d1.Activity))
	}
	ap := d1.ActivityPage
	if ap.Total != 161 || ap.Returned != 100 || ap.Remaining != 61 || !ap.HasMore || ap.NextCursor == 0 {
		t.Fatalf("first pageInfo = %+v", ap)
	}
	// Newest first: the last fabricated row leads, the 100th newest ends the page.
	if got := d1.Activity[0].To; got != "to-"+string(rune('a'+159/26))+string(rune('a'+159%26)) {
		t.Fatalf("activity[0].To = %q, want newest", got)
	}
	cursor := ap.NextCursor
	d2, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{ActivityBefore: cursor})
	if err != nil {
		t.Fatal(err)
	}
	if len(d2.Activity) != 61 {
		t.Fatalf("second page activity = %d", len(d2.Activity))
	}
	ap2 := d2.ActivityPage
	if ap2.Total != 161 || ap2.Returned != 61 || ap2.Remaining != 0 || ap2.HasMore || ap2.NextCursor != 0 {
		t.Fatalf("second pageInfo = %+v", ap2)
	}
	// The page boundary is exact: d1's last row is d2's predecessor in seq.
	if d2.Activity[60].Kind != "created" {
		t.Fatalf("oldest surviving row = %+v, want created", d2.Activity[60])
	}
	if d1.Activity[99].To == "" || d2.Activity[0].To >= d1.Activity[99].To {
		t.Fatalf("page boundary not descending: d1.last=%q d2.first=%q", d1.Activity[99].To, d2.Activity[0].To)
	}
}

// Paging: a small ticket answers one page with HasMore false and no cursor;
// Limit clamps at 500 and negatives are refused.
func TestGetDetailPageInfoAndLimitRules(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	v := createFixtureTicket(t, fx.app, "Small ticket")
	if _, err := fx.app.Comment(ctx, "p_1", valueobject.OwnerActor(), v.Ref, CommentInput{Body: "one"}); err != nil {
		t.Fatal(err)
	}
	d, err := fx.app.Get(ctx, "p_1", v.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]PageInfo{"comments": d.CommentsPage, "activity": d.ActivityPage} {
		if p.HasMore || p.Remaining != 0 || p.NextCursor != 0 || p.Returned != len(d.Comments) && name == "comments" {
			t.Fatalf("%s pageInfo = %+v", name, p)
		}
	}
	if d.CommentsPage.Total != 1 || d.CommentsPage.Returned != 1 {
		t.Fatalf("commentsPage = %+v", d.CommentsPage)
	}
	if d.ActivityPage.Total != 2 || d.ActivityPage.Returned != 2 {
		t.Fatalf("activityPage = %+v", d.ActivityPage)
	}

	// Limit above the maximum clamps to 500: 600 fabricated activity rows
	// still answer 500 with the rest marked remaining.
	v2 := createFixtureTicket(t, fx.app, "Big activity")
	agg, err := fx.repo.GetTicket(ctx, v2.ID)
	if err != nil {
		t.Fatal(err)
	}
	acts := make([]entity.TicketActivity, 600)
	for i := range acts {
		acts[i] = entity.TicketActivity{TicketID: v2.ID, Actor: valueobject.OwnerActor(), Kind: enum.TicketActivityEdited, Field: "title", From: "a", To: "b", At: time.Now()}
	}
	if err := fx.repo.SaveTicket(ctx, agg, acts); err != nil {
		t.Fatal(err)
	}
	d2, err := fx.app.Get(ctx, "p_1", v2.Ref, false, DetailQuery{Limit: 600})
	if err != nil {
		t.Fatal(err)
	}
	if d2.ActivityPage.Returned != 500 || !d2.ActivityPage.HasMore {
		t.Fatalf("limit 600 pageInfo = %+v", d2.ActivityPage)
	}
	if d2.CommentsPage.Returned != 0 && d2.CommentsPage.Total != 0 {
		t.Fatalf("unexpected comments page %+v", d2.CommentsPage)
	}

	for _, q := range []DetailQuery{{Limit: -1}, {CommentsAfter: -1}, {CommentsBefore: -1}, {ActivityBefore: -1}} {
		if _, err := fx.app.Get(ctx, "p_1", v.Ref, false, q); status(err) != 400 {
			t.Fatalf("query %+v err = %v, want 400", q, err)
		}
	}
}

func TestBlockedByCreateUpdateAndEffectiveState(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	owner := valueobject.OwnerActor()

	blocker := createFixtureTicket(t, fx.app, "the blocker") // #1
	waiting := createFixtureTicket(t, fx.app, "the waiter")  // #2

	// Create with blockedBy resolves refs and ids alike; the view reports
	// effective blocked with the manual flag separate.
	d, err := fx.app.Create(ctx, "p_1", owner, CreateInput{Title: "created waiting", BlockedBy: []string{"#1", waiting.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if !d.Blocked || d.BlockedManual {
		t.Fatalf("created view blocked=%v manual=%v, want effective only", d.Blocked, d.BlockedManual)
	}
	if len(d.BlockedBy) != 2 || d.BlockedBy[0].Ref != "#1" || d.BlockedBy[1].ID != waiting.ID {
		t.Fatalf("blockedBy = %+v", d.BlockedBy)
	}

	// Update replaces the whole set: keep #1, drop the second.
	u, err := fx.app.Update(ctx, "p_1", owner, d.Ref, UpdateInput{BlockedBy: &[]string{"#1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(u.BlockedBy) != 1 || u.BlockedBy[0].Ref != "#1" {
		t.Fatalf("updated blockedBy = %+v", u.BlockedBy)
	}
	if !u.Blocked {
		t.Fatal("still effectively blocked by #1")
	}

	// One activity per added and removed edge.
	detail, err := fx.app.Get(ctx, "p_1", d.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var added, removed int
	for _, a := range detail.Activity {
		if a.Kind == "blocked" && a.Field == "blockedBy" {
			added++
		}
		if a.Kind == "blocked" && a.Field == "unblockedBy" {
			removed++
		}
	}
	if added != 2 || removed != 1 {
		t.Fatalf("link activities added=%d removed=%d, want 2/1", added, removed)
	}

	// The blocker's reverse view lists the waiting ticket while it is not done.
	bd, err := fx.app.Get(ctx, "p_1", blocker.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(bd.Ticket.Blocks) != 1 || bd.Ticket.Blocks[0].ID != d.ID {
		t.Fatalf("blocker blocks = %+v", bd.Ticket.Blocks)
	}
}

func TestBlockedByRefusals(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	owner := valueobject.OwnerActor()

	a := createFixtureTicket(t, fx.app, "A") // #1
	b := createFixtureTicket(t, fx.app, "B") // #2

	// Self-link refused.
	if _, err := fx.app.Update(ctx, "p_1", owner, a.Ref, UpdateInput{BlockedBy: &[]string{a.Ref}}); status(err) != 400 {
		t.Fatalf("self-link err = %v, want 400", err)
	}
	// Unknown ref refused.
	if _, err := fx.app.Update(ctx, "p_1", owner, a.Ref, UpdateInput{BlockedBy: &[]string{"#999"}}); status(err) != 404 {
		t.Fatalf("unknown ref err = %v, want 404", err)
	}
	// Duplicate refused.
	if _, err := fx.app.Update(ctx, "p_1", owner, a.Ref, UpdateInput{BlockedBy: &[]string{"#2", b.ID}}); status(err) != 400 {
		t.Fatalf("duplicate err = %v, want 400", err)
	}
	// A done blocker cannot be newly linked.
	if _, err := fx.app.Update(ctx, "p_1", owner, b.Ref, UpdateInput{Status: new("done")}); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.app.Update(ctx, "p_1", owner, a.Ref, UpdateInput{BlockedBy: &[]string{b.Ref}}); status(err) != 400 {
		t.Fatalf("done blocker err = %v, want 400", err)
	}
	// Direct cycle refused with the chain named.
	if _, err := fx.app.Update(ctx, "p_1", owner, b.Ref, UpdateInput{BlockedBy: &[]string{a.Ref}, Status: new("todo")}); err != nil {
		t.Fatal(err)
	}
	_, err := fx.app.Update(ctx, "p_1", owner, a.Ref, UpdateInput{BlockedBy: &[]string{b.Ref}})
	if status(err) != 400 || !strings.Contains(err.Error(), "#1 -> #2 -> #1") {
		t.Fatalf("cycle err = %v, want 400 naming #1 -> #2 -> #1", err)
	}
	// Transitive cycle: c waits on b, b waits on a; a cannot wait on c.
	c := createFixtureTicket(t, fx.app, "C") // #3
	if _, err := fx.app.Update(ctx, "p_1", owner, c.Ref, UpdateInput{BlockedBy: &[]string{b.Ref}}); err != nil {
		t.Fatal(err)
	}
	_, err = fx.app.Update(ctx, "p_1", owner, a.Ref, UpdateInput{BlockedBy: &[]string{c.Ref}})
	if status(err) != 400 || !strings.Contains(err.Error(), "#1 -> #3 -> #2 -> #1") {
		t.Fatalf("transitive cycle err = %v, want chain #1 -> #3 -> #2 -> #1", err)
	}
}

func TestBlockedByAutoUnblockAndReopen(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	owner := valueobject.OwnerActor()

	// Two blockers; the waiter is watched by thread c_a.
	a := createFixtureTicket(t, fx.app, "blocker one")
	b := createFixtureTicket(t, fx.app, "blocker two")
	w := createFixtureTicket(t, fx.app, "waiter")
	if _, err := fx.app.Update(ctx, "p_1", owner, w.Ref, UpdateInput{BlockedBy: &[]string{a.Ref, b.Ref}}); err != nil {
		t.Fatal(err)
	}
	if err := fx.app.Watch(ctx, "p_1", "c_a", w.Ref); err != nil {
		t.Fatal(err)
	}
	fx.waker.clear()

	// Finishing one blocker keeps the wait.
	if _, err := fx.app.Update(ctx, "p_1", owner, a.Ref, UpdateInput{Status: new("done")}); err != nil {
		t.Fatal(err)
	}
	d, err := fx.app.Get(ctx, "p_1", w.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if !d.Ticket.Blocked || len(d.Ticket.BlockedBy) != 1 || d.Ticket.BlockedBy[0].Ref != b.Ref {
		t.Fatalf("after one done: blocked=%v by=%+v", d.Ticket.Blocked, d.Ticket.BlockedBy)
	}
	for _, act := range d.Activity {
		if act.Field == "autoUnblocked" {
			t.Fatal("premature autoUnblocked activity")
		}
	}

	// Finishing the last blocker lifts it: the timeline records the unblock,
	// but closing a blocker is silent — nobody is woken.
	start := time.Now()
	if _, err := fx.app.Update(ctx, "p_1", owner, b.Ref, UpdateInput{Status: new("done")}); err != nil {
		t.Fatal(err)
	}
	d, err = fx.app.Get(ctx, "p_1", w.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if d.Ticket.Blocked {
		t.Fatal("waiter still blocked after last blocker done")
	}
	var unblocked bool
	for _, act := range d.Activity {
		if act.Field == "autoUnblocked" && strings.Contains(act.From, b.Ref) {
			unblocked = true
		}
	}
	if !unblocked {
		t.Fatal("missing autoUnblocked activity")
	}
	waitPast(start, 2*fx.delay)
	if calls := fx.waker.snapshot(); len(calls) != 0 {
		t.Fatalf("finishing a blocker woke the watcher: %+v", calls)
	}

	// Reopening the blocker blocks the waiter again.
	if _, err := fx.app.Update(ctx, "p_1", owner, b.Ref, UpdateInput{Status: new("todo")}); err != nil {
		t.Fatal(err)
	}
	d, err = fx.app.Get(ctx, "p_1", w.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if !d.Ticket.Blocked {
		t.Fatal("waiter not re-blocked after blocker reopened")
	}
	var reblocked bool
	for _, act := range d.Activity {
		if act.Field == "autoBlocked" {
			reblocked = true
		}
	}
	if !reblocked {
		t.Fatal("missing autoBlocked activity")
	}

	// A manual block survives the link set being cleared entirely.
	if _, err := fx.app.Update(ctx, "p_1", owner, w.Ref, UpdateInput{Blocked: new(true), BlockedBy: &[]string{}}); err != nil {
		t.Fatal(err)
	}
	d, err = fx.app.Get(ctx, "p_1", w.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if !d.Ticket.Blocked || !d.Ticket.BlockedManual || len(d.Ticket.BlockedBy) != 0 {
		t.Fatalf("manual+cleared: blocked=%v manual=%v by=%d", d.Ticket.Blocked, d.Ticket.BlockedManual, len(d.Ticket.BlockedBy))
	}
}

func TestClosingABlockerIsSilent(t *testing.T) {
	ctx := context.Background()
	owner := valueobject.OwnerActor()
	statuses := []string{"backlog", "todo", "in_progress", "review", "done", "canceled"}

	// setup seats a waiter blocked by one blocker in the given status, with
	// c_a watching and the waker drained of whatever the setup earned.
	setup := func(t *testing.T, status string) (boardFixture, TicketView, TicketView) {
		t.Helper()
		fx := setupBoard(t)
		blocker := createFixtureTicket(t, fx.app, "the blocker")
		waiter := createFixtureTicket(t, fx.app, "the waiter")
		if _, err := fx.app.Update(ctx, "p_1", owner, waiter.Ref, UpdateInput{BlockedBy: &[]string{blocker.Ref}}); err != nil {
			t.Fatal(err)
		}
		if err := fx.app.Watch(ctx, "p_1", "c_a", waiter.Ref); err != nil {
			t.Fatal(err)
		}
		if status != "backlog" {
			if _, err := fx.app.Update(ctx, "p_1", owner, waiter.Ref, UpdateInput{Status: new(status)}); err != nil {
				t.Fatal(err)
			}
			if status == "done" || status == "canceled" {
				waitPast(time.Now(), 2*fx.delay)
			} else {
				waitFor(t, "the setup wake", 2*time.Second, func() bool { return len(fx.waker.snapshot()) >= 1 })
			}
		}
		fx.waker.clear()
		return fx, blocker, waiter
	}

	hasField := func(t *testing.T, fx boardFixture, waiter TicketView, field string) bool {
		t.Helper()
		d, err := fx.app.Get(ctx, "p_1", waiter.Ref, false, DetailQuery{})
		if err != nil {
			t.Fatal(err)
		}
		for _, act := range d.Activity {
			if act.Field == field {
				return true
			}
		}
		return false
	}
	isBlocked := func(t *testing.T, fx boardFixture, waiter TicketView) bool {
		t.Helper()
		d, err := fx.app.Get(ctx, "p_1", waiter.Ref, false, DetailQuery{})
		if err != nil {
			t.Fatal(err)
		}
		return d.Ticket.Blocked
	}
	// flip moves the blocker to `to` and checks the waiter's timeline and
	// c_a's wake. A silence is proven by a later sentinel comment, which
	// must wake — the waker was live for the quiet flip.
	flip := func(t *testing.T, fx boardFixture, blocker, waiter TicketView, to, act, want string, expectWake bool) {
		t.Helper()
		start := time.Now()
		if _, err := fx.app.Update(ctx, "p_1", owner, blocker.Ref, UpdateInput{Status: new(to)}); err != nil {
			t.Fatal(err)
		}
		if !hasField(t, fx, waiter, act) {
			t.Fatalf("missing %s activity after blocker → %s", act, to)
		}
		if expectWake {
			waitFor(t, "the "+act+" wake", 2*time.Second, func() bool {
				for _, call := range fx.waker.snapshot() {
					if call.convID == "c_a" && strings.Contains(call.text, want) {
						return true
					}
				}
				return false
			})
			calls := fx.waker.snapshot()
			if len(calls) != 1 || calls[0].convID != "c_a" || !strings.Contains(calls[0].text, want) {
				t.Fatalf("wake calls = %+v, want one c_a wake containing %q", calls, want)
			}
			fx.waker.clear()
			return
		}
		waitPast(start, 2*fx.delay)
		if calls := fx.waker.snapshot(); len(calls) != 0 {
			t.Fatalf("blocker → %s woke the watcher of %s: %+v", to, waiter.Ref, calls)
		}
		if _, err := fx.app.Comment(ctx, "p_1", owner, waiter.Ref, CommentInput{Body: "sentinel"}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the sentinel wake", 2*time.Second, func() bool {
			for _, call := range fx.waker.snapshot() {
				if call.convID == "c_a" && strings.Contains(call.text, "commented") {
					return true
				}
			}
			return false
		})
		fx.waker.clear()
	}

	// Closing the blocker is silent for every waiter status: the block still
	// lifts (or returns, for a canceled blocker) and the timeline records it.
	t.Run("closing", func(t *testing.T) {
		for _, status := range statuses {
			t.Run(status, func(t *testing.T) {
				fx, blocker, waiter := setup(t, status)
				flip(t, fx, blocker, waiter, "done", "autoUnblocked", "", false)
				if isBlocked(t, fx, waiter) {
					t.Fatal("waiter still blocked after blocker done")
				}
				flip(t, fx, blocker, waiter, "canceled", "autoBlocked", "", false)
				if !isBlocked(t, fx, waiter) {
					t.Fatal("waiter not re-blocked after blocker canceled")
				}
			})
		}
	})

	// Reopening the blocker is news only to a waiter whose own work is not
	// finished: done and canceled tickets hear nothing.
	t.Run("reopen", func(t *testing.T) {
		for _, status := range statuses {
			wakes := status != "done" && status != "canceled"
			t.Run(status, func(t *testing.T) {
				fx, blocker, waiter := setup(t, status)
				flip(t, fx, blocker, waiter, "done", "autoUnblocked", "", false)
				flip(t, fx, blocker, waiter, "todo", "autoBlocked", "blocked it again", wakes)
			})
		}
	})
}

func TestBlockedSurfacesAgree(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	owner := valueobject.OwnerActor()

	blocker := createFixtureTicket(t, fx.app, "blocker")
	waiting := createFixtureTicket(t, fx.app, "waiter")
	if _, err := fx.app.Update(ctx, "p_1", owner, waiting.Ref, UpdateInput{BlockedBy: &[]string{blocker.Ref}}); err != nil {
		t.Fatal(err)
	}
	// get, list, and the update response all report the same effective value.
	d, err := fx.app.Get(ctx, "p_1", waiting.Ref, false, DetailQuery{})
	if err != nil {
		t.Fatal(err)
	}
	list, err := fx.app.List(ctx, "p_1", drepo.TicketFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var item *TicketView
	for i := range list.Tickets {
		if list.Tickets[i].ID == waiting.ID {
			item = &list.Tickets[i]
		}
	}
	if item == nil || !item.Blocked || len(item.BlockedBy) != 1 {
		t.Fatalf("list item = %+v", item)
	}
	u, err := fx.app.Update(ctx, "p_1", owner, waiting.Ref, UpdateInput{Title: new("waiter renamed")})
	if err != nil {
		t.Fatal(err)
	}
	if !d.Ticket.Blocked || !item.Blocked || !u.Blocked {
		t.Fatalf("blocked disagree: get=%v list=%v update=%v", d.Ticket.Blocked, item.Blocked, u.Blocked)
	}
}

// A query that is exactly a ticket ref passes through with the filters
// ignored, and counts cover the same one-row set.
func TestRefQueryBypassesFilters(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	owner := valueobject.OwnerActor()
	tk := createFixtureTicket(t, fx.app, "done target")
	done := "done"
	if _, err := fx.app.Update(ctx, "p_1", owner, tk.Ref, UpdateInput{Status: &done}); err != nil {
		t.Fatal(err)
	}
	list, err := fx.app.List(ctx, "p_1", drepo.TicketFilter{Query: "#1", Status: []enum.TicketStatus{enum.TicketStatusTodo}})
	if err != nil {
		t.Fatal(err)
	}
	if list.Total != 1 || len(list.Tickets) != 1 || list.Tickets[0].Number != 1 {
		t.Fatalf("ref list = %+v", list)
	}
	if list.Counts.Live != 1 || list.Counts.Archived != 0 || list.Counts.ByStatus[enum.TicketStatusDone] != 1 {
		t.Fatalf("ref counts = %+v", list.Counts)
	}
	list, err = fx.app.List(ctx, "p_1", drepo.TicketFilter{Query: "#999", Status: []enum.TicketStatus{enum.TicketStatusTodo}})
	if err != nil {
		t.Fatal(err)
	}
	if list.Total != 0 || len(list.Tickets) != 0 || list.Counts.Live != 0 || len(list.Counts.ByStatus) != 0 {
		t.Fatalf("missing ref list = %+v", list)
	}
}

// Tickets is the read the conversation reference candidates reuse: live
// tickets of the project matching the query, with the whole match count —
// archived tickets stay out even when the query names one exactly.
func TestTicketsReferenceRead(t *testing.T) {
	fx := setupBoard(t)
	ctx := context.Background()
	createFixtureTicket(t, fx.app, "Fix the login bug")
	createFixtureTicket(t, fx.app, "Write the launch notes")
	old := createFixtureTicket(t, fx.app, "Retired launch plan")
	if _, err := fx.app.Archive(ctx, "p_1", valueobject.OwnerActor(), old.Ref); err != nil {
		t.Fatal(err)
	}

	hits, total, err := fx.app.Tickets(ctx, "p_1", "login", 10)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(hits) != 1 || hits[0].Title() != "Fix the login bug" || hits[0].Ref() != "#1" {
		t.Fatalf("query hits = %+v total=%d", hits, total)
	}

	hits, total, err = fx.app.Tickets(ctx, "p_1", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(hits) != 2 {
		t.Fatalf("live hits = %d total=%d, want 2 live tickets (archived excluded)", len(hits), total)
	}

	// An exact ref resolves one ticket — and the archived one stays out.
	hits, _, err = fx.app.Tickets(ctx, "p_1", "#3", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || !hits[0].Archived() {
		t.Fatalf("ref query returned %+v — the adapter hands archived hits over; the caller filters", hits)
	}

	hits, total, err = fx.app.Tickets(ctx, "p_1", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || total != 2 {
		t.Fatalf("limited hits = %d total=%d, want 1 of 2", len(hits), total)
	}
}
