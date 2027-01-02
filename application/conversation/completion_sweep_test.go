package appconversation

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	textcompletion "github.com/jahrulnr/nusashell/infrastructure/service/core/text/completion"
)

// sweepApp builds an app over dir whose provider and secret stores live
// inside it — the restart shape fixtureAt cannot give: its provider repo
// sits in a private TempDir, so a second app could never resolve the
// room's binding. The secret store is shared by the caller so both app
// instances read the same sealed credentials.
func sweepApp(t *testing.T, dir string, secrets *reposecret.Store, url string) *ConversationApp {
	t.Helper()
	prov, err := aggregate.NewProvider("gw1", "stub", url, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk-test"))
	prov.DisableStream()
	m, _ := entity.NewModel("m1")
	prov.SetModels([]entity.Model{m})
	providers := repoprovider.NewProviderRepository(filepath.Join(dir, "providers"), secrets)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(dir)
	app := New(
		convs,
		providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			WorkspaceStore: repoworkspace.NewLocal(),
			Services:       map[enum.Style]dservice.TextModelService{enum.StyleCompletion: textcompletion.New(coretext.Options{})},
		}},
		config.NewConfig(),
		nil,
		"",
		nil,
		nil,
		WithCredentials(testCredentials{}),
	)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = app.Shutdown(ctx)
	})
	return app
}

// sweepSecrets opens the file-backed secret store a restart shares.
func sweepSecrets(t *testing.T, dir string) *reposecret.Store {
	t.Helper()
	secrets, err := reposecret.New(filepath.Join(dir, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	return secrets
}

// giveSide saves a side room that reports to convID: only such a lead is asked
// for finishes at boot.
func giveSide(t *testing.T, app *ConversationApp, convID string) {
	t.Helper()
	side, err := aggregate.NewConversation("c_side_of_" + convID)
	if err != nil {
		t.Fatal(err)
	}
	if err := side.ClaimMarks(valueobject.RoomMarks{SidekickOf: convID}); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), side); err != nil {
		t.Fatal(err)
	}
}

// parkCompletion makes the room a lead with a side room and writes the record
// directly — the deterministic stand-in for "the finish was saved, then the process stopped before its
// batch timer could fire". OnCompletion would arm the timer this test
// needs absent.
func parkCompletion(t *testing.T, app *ConversationApp, convID string, c dservice.Completion) {
	t.Helper()
	giveSide(t, app, convID)
	recorded, err := app.deps.Convs.SaveCompletions(t.Context(), convID, []dservice.Completion{c})
	if err != nil || !recorded {
		t.Fatalf("park completion: recorded=%v err=%v", recorded, err)
	}
}

func sideCompletion(id, occurrence string) dservice.Completion {
	return dservice.Completion{
		Source: "sidekick", ID: id, Occurrence: occurrence,
		Status: "completed", Detail: "conversationId " + id + ", reportSeq 4",
	}
}

// The restart case: a sidekick finish the sidecar kept across a shutdown
// finds its wake at boot — exactly one delivery, through the same broker
// path a live arrival takes. A repeated sweep inside the window arms
// nothing twice, and a sweep after the delivery finds nothing left.
func TestCompletionSweepDeliversFinishParkedBeforeShutdown(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		okHandler(w, r)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	secrets := sweepSecrets(t, dir)
	ctx := t.Context()

	app1 := sweepApp(t, dir, secrets, srv.URL)
	if _, err := app1.Send(ctx, "c_sweep", "gw1", "m1", "work", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, app1, "c_sweep")
	turnCalls := calls.Load()

	// The finish lands and the process stops inside the batch window:
	// the sidecar keeps the record; the in-memory timer does not survive.
	parkCompletion(t, app1, "c_sweep", sideCompletion("c_side", "turn:t_1"))
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = app1.Shutdown(shutdownCtx)
	cancel()

	// The restart: a fresh app over the same tree runs the boot sweep.
	// The second call lands inside the first's batch window — the armed
	// timer owns the wake, so nothing is scheduled twice.
	app2 := sweepApp(t, dir, secrets, srv.URL)
	if err := app2.CompletionSweep(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app2.CompletionSweep(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the swept wake reading the completion", func() bool {
		return len(app2.PendingCompletions("c_sweep")) == 0
	})
	if reminder := completionReminder(t, app2, "c_sweep"); !strings.Contains(reminder, "sidekick c_side") {
		t.Fatalf("the sweep's delivery carried no sidekick reminder: %q", reminder)
	}
	if n := recordsInHistory(t, app2, "c_sweep"); n != 1 {
		t.Fatalf("the sweep wrote %d completion records, want exactly one", n)
	}
	// The wake writes the completion to history before it asks the provider,
	// so the count is read once its turn is over.
	waitFor(t, "the wake turn asking the provider", func() bool { return calls.Load() > turnCalls })
	waitIdle(t, app2, "c_sweep")
	if got := calls.Load() - turnCalls; got != 1 {
		t.Fatalf("provider calls after the sweep = %d, want exactly the one wake turn", got)
	}
	// A sweep after the delivery finds the sidecar empty — still one turn.
	if err := app2.CompletionSweep(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if got := calls.Load() - turnCalls; got != 1 {
		t.Fatalf("a post-delivery sweep spent %d turns, want none", got-1)
	}
	// Nothing is left armed: the timer fired and released itself, and the
	// wake's in-flight mark cleared with it.
	app2.mu.Lock()
	timers := len(app2.completionTimers)
	queued := app2.wakeQueued["c_sweep"]
	app2.mu.Unlock()
	if timers != 0 || queued {
		t.Fatalf("leftover wake state: timers=%d queued=%v", timers, queued)
	}
}

// The gates a live arrival meets hold at boot too: a quiet-only record,
// a non-side source, and a room whose last turn failed all stay pending
// with no turn spent — the sweep schedules the offer, never the bypass.
func TestCompletionSweepLeavesGatedRoomsPending(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	handler := func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if fail.Load() {
			http.Error(w, "upstream unavailable", http.StatusInternalServerError)
			return
		}
		okHandler(w, r)
	}
	srv := httptest.NewServer(http.HandlerFunc(handler))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	secrets := sweepSecrets(t, dir)
	app := sweepApp(t, dir, secrets, srv.URL)
	ctx := t.Context()

	if _, err := app.Send(ctx, "c_quiet", "gw1", "m1", "work", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(ctx, "c_session", "gw1", "m1", "work", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(ctx, "c_failed", "gw1", "m1", "work", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, app, "c_quiet")
	waitIdle(t, app, "c_session")
	waitIdle(t, app, "c_failed")

	// c_failed's last turn dies upstream: the recorded failure holds its
	// wake exactly as it would for a live arrival. The flag stays up
	// across the send's bounded retries.
	fail.Store(true)
	if _, err := app.Send(ctx, "c_failed", "gw1", "m1", "again", nil, appjob.SendOptions{}, nil); err == nil {
		t.Fatal("the failing send did not fail")
	}
	fail.Store(false)
	waitIdle(t, app, "c_failed")
	before := calls.Load()

	quiet := sideCompletion("c_side", "turn:t_q")
	quiet.Quiet = true
	parkCompletion(t, app, "c_quiet", quiet)
	parkCompletion(t, app, "c_session", dservice.Completion{
		Source: "session", ID: "s_1", Occurrence: "exit:9",
		Status: "exited", Detail: "exit code 9",
	})
	parkCompletion(t, app, "c_failed", sideCompletion("c_side", "turn:t_f"))

	if err := app.CompletionSweep(ctx); err != nil {
		t.Fatal(err)
	}
	// The batch window plus margin: every armed timer has fired by now.
	time.Sleep(400 * time.Millisecond)
	waitIdle(t, app, "c_quiet")
	waitIdle(t, app, "c_session")
	waitIdle(t, app, "c_failed")
	if got := calls.Load(); got != before {
		t.Fatalf("the sweep spent %d provider calls on gated rooms, want none", got-before)
	}
	for _, convID := range []string{"c_quiet", "c_session", "c_failed"} {
		if pending := app.PendingCompletions(convID); len(pending) != 1 {
			t.Fatalf("%s pending = %+v, want the parked record kept", convID, pending)
		}
	}
}

// A busy lead keeps its parked finish pending through the sweep: the
// armed timer fires while the turn still runs, the wake gate refuses,
// and the room going idle is what finally spends the one delivery.
func TestCompletionSweepBusyLeadDeliversOnIdle(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	var once atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "busywork") && once.CompareAndSwap(false, true) {
			close(entered)
			<-release
		}
		okHandler(w, r)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	secrets := sweepSecrets(t, dir)
	app := sweepApp(t, dir, secrets, srv.URL)
	ctx := t.Context()

	// The lead's turn is live and parked inside the provider call.
	sent := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, "c_busy", "gw1", "m1", "busywork", nil, appjob.SendOptions{}, nil)
		sent <- err
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the busy turn never reached the provider")
	}

	parkCompletion(t, app, "c_busy", sideCompletion("c_side", "turn:t_b"))
	if err := app.CompletionSweep(ctx); err != nil {
		t.Fatal(err)
	}
	// The batch window closes while the turn still runs: the wake gate
	// sees a busy room and spends nothing.
	time.Sleep(300 * time.Millisecond)
	if pending := app.PendingCompletions("c_busy"); len(pending) != 1 {
		t.Fatalf("busy-room pending = %+v mid-turn, want the record kept", pending)
	}
	close(release)
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	waitIdle(t, app, "c_busy")
	// The idle release retries the wake: the parked finish is read once.
	waitFor(t, "the idle wake reading the completion", func() bool {
		return len(app.PendingCompletions("c_busy")) == 0
	})
	if reminder := completionReminder(t, app, "c_busy"); !strings.Contains(reminder, "sidekick c_side") {
		t.Fatalf("the idle delivery carried no sidekick reminder: %q", reminder)
	}
	if n := recordsInHistory(t, app, "c_busy"); n != 1 {
		t.Fatalf("the busy-room sweep wrote %d completion records, want exactly one", n)
	}
}
