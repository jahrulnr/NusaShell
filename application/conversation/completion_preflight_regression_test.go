package appconversation

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appcontact "github.com/jahrulnr/nusashell/application/contact"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// preflightPauseRepo pauses the first Load after enabling, so a test can
// land a completion while a Send worker is already active but has not yet
// made its first provider call.
type preflightPauseRepo struct {
	drepo.Conversation
	enabled atomic.Bool
	entered chan struct{}
	proceed chan struct{}
}

func (r *preflightPauseRepo) Load(ctx context.Context, id string) (*aggregate.Conversation, error) {
	if r.enabled.CompareAndSwap(true, false) {
		close(r.entered)
		select {
		case <-r.proceed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return r.Conversation.Load(ctx, id)
}

// completionRecordLines counts the harness reminder lines a turn persisted
// for delivered completions — the durable record a non-wake spend leaves.
// recordsInHistory counts only the wake turn's own system line, so it stays
// zero when an ordinary send or an owner steer carries the finish.
func completionRecordLines(t *testing.T, app *ConversationApp, convID string) int {
	t.Helper()
	conv, err := app.deps.Convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeHarness &&
			strings.Contains(m.Content(), `Context record "completions"`) {
			n++
		}
	}
	return n
}

// A completion that arrives while a Send worker is in preflight — before
// its first provider call — must stay pending when that call fails; the
// failed turn never rendered it, so it must not be acknowledged.
func TestCompletionArrivingDuringLivePreflightStaysPending(t *testing.T) {
	wrap := &preflightPauseRepo{entered: make(chan struct{}), proceed: make(chan struct{})}
	var fail atomic.Bool
	app, _ := fixtureWith(t, func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "upstream down", 500)
			return
		}
		okHandler(w, r)
	}, func(c drepo.Conversation) drepo.Conversation {
		wrap.Conversation = c
		return wrap
	})
	id := "c_preflight_live"
	ctx := t.Context()
	if _, err := app.Send(ctx, id, "gw1", "m1", "seed", nil, ownerWebOpts(), nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, app, id)
	fail.Store(true)
	wrap.enabled.Store(true)
	done := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, id, "gw1", "m1", "work", nil, ownerWebOpts(), nil)
		done <- err
	}()
	select {
	case <-wrap.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("never entered preflight")
	}
	if !app.RoomBusy(id) {
		t.Error("room unexpectedly idle after the job started")
	}
	app.OnCompletion(id, dservice.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1", Status: "completed", Detail: "reportSeq 9"})
	close(wrap.proceed)
	if err := <-done; err == nil {
		t.Fatal("wanted provider 500")
	}
	if n := len(app.PendingCompletions(id)); n != 1 {
		t.Errorf("completion arriving while worker was active got spent before the first failed call: pending=%d", n)
	}
}

// An automatic completion wake that fails in preflight with a public
// 4xx/5xx before its turn starts must leave the occurrence held for the
// owner — a restart must not schedule the same failing wake again.
func TestCompletionWakePreflightFailureStaysHeldAcrossRestart(t *testing.T) {
	root := t.TempDir()
	app, _ := fixtureAt(t, root, okHandler, nil)
	id := "c_wake_preflight"
	ctx := t.Context()
	if _, err := app.Send(ctx, id, "gw1", "m1", "seed", nil, ownerWebOpts(), nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, app, id)
	giveSide(t, app, id)
	conv, err := app.deps.Convs.Load(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("gw_missing_preflight")
	if err := app.deps.Convs.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}
	c := dservice.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1", Status: "completed", Detail: "reportSeq 9"}
	app.OnCompletion(id, c)
	waitFor(t, "first automatic wake fails", func() bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return app.wakeFailed[id][c.Key()]
	})
	info, err := app.deps.Convs.Info(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !info.CompletionWakeHeld() {
		t.Errorf("failed wake left terminal=%q, hold=false", info.Terminal)
	}
	sx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := app.Shutdown(sx); err != nil {
		t.Fatal(err)
	}
	app2, _ := fixtureAt(t, root, okHandler, nil)
	if err := app2.CompletionSweep(ctx); err != nil {
		t.Fatal(err)
	}
	// The sweep arms a batch timer (~100ms) whose wake must read the held
	// room and spend nothing. Give the window plus margin, then prove no
	// second failure was recorded and the record still waits for the owner.
	time.Sleep(500 * time.Millisecond)
	app2.mu.Lock()
	retried := app2.wakeFailed[id][c.Key()]
	app2.mu.Unlock()
	if retried {
		t.Error("restart re-ran the exact failed completion wake without owner input")
	}
	if pending := app2.PendingCompletions(id); len(pending) != 1 {
		t.Errorf("pending after restart sweep = %d, want the held record kept", len(pending))
	}
	info, err = app2.deps.Convs.Info(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !info.CompletionWakeHeld() {
		t.Errorf("reopened room lost the hold: terminal %q", info.Terminal)
	}
}

// A channel sender refused at contact authorization is not the room's
// failure: the 403 must not settle a preflight outcome, so no durable hold
// lands and parked completions still wake normally afterwards.
func TestSenderRefusedPreflightRecordsNoOutcome(t *testing.T) {
	app, _ := fixtureAt(t, t.TempDir(), okHandler, nil)
	contacts := &refusedSenderContacts{}
	contacts.off.Store(true)
	WithContacts(contacts)(app)
	ctx := t.Context()
	id := "c_sender_refused"
	if _, err := app.Send(ctx, id, "gw1", "m1", "seed", nil, ownerWebOpts(), nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, app, id)

	// Baseline: a parked completion wakes and drains on a healthy room.
	app.OnCompletion(id, dservice.Completion{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
		Status: "completed", Detail: "conversationId c_side, reportSeq 9",
	})
	waitFor(t, "baseline completion wake", func() bool {
		return len(app.PendingCompletions(id)) == 0
	})

	opts := appjob.SendOptions{
		Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: "telegram"},
		Chat: &valueobject.ChatSource{Channel: "telegram", Sender: "Refused", Actor: &valueobject.ChannelActor{
			ChatID: "u1-chat", Identities: []valueobject.ContactIdentity{
				{Channel: "telegram", ExternalID: "u1"},
			},
		}},
	}
	if _, err := app.Send(ctx, id, "gw1", "m1", "held words", nil, opts, nil); err == nil {
		t.Fatal("the refused sender's send did not fail")
	} else if ae := apperror.As(err); ae.Code() != appcontact.CodeSenderRefused {
		t.Fatalf("send error = %v, want sender_refused", err)
	}
	waitIdle(t, app, id)

	info, err := app.deps.Convs.Info(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if info.CompletionWakeHeld() {
		t.Errorf("sender refusal settled a room failure: terminal %q failure %+v", info.Terminal, info.Failure)
	}
	if info.Failure != nil {
		t.Errorf("sender refusal recorded a turn failure: %+v", info.Failure)
	}

	// The room still spends wakes: a fresh completion delivers normally.
	app.OnCompletion(id, dservice.Completion{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_2",
		Status: "completed", Detail: "conversationId c_side, reportSeq 10",
	})
	waitFor(t, "completion wake after the refusal", func() bool {
		return len(app.PendingCompletions(id)) == 0
	})
}

// A finish already pending when a job begins is inside its start capture:
// the turn renders and acknowledges it at the first boundary like any
// other pending record. A quiet record is the deterministic vehicle — it
// parks for the next turn without spending a wake of its own.
func TestCompletionPendingAtJobStartIsDelivered(t *testing.T) {
	app, _ := fixtureAt(t, t.TempDir(), okHandler, nil)
	ctx := t.Context()
	id := "c_start_pending"
	if _, err := app.Send(ctx, id, "gw1", "m1", "seed", nil, ownerWebOpts(), nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, app, id)
	app.OnCompletion(id, dservice.Completion{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_0",
		Status: "completed", Detail: "conversationId c_side, reportSeq 0", Quiet: true,
	})
	time.Sleep(300 * time.Millisecond)
	if _, err := app.Send(ctx, id, "gw1", "m1", "work", nil, ownerWebOpts(), nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, app, id)
	if pending := app.PendingCompletions(id); len(pending) != 0 {
		t.Fatalf("pending after the turn = %+v, want the start-pending record delivered", pending)
	}
	if n := completionRecordLines(t, app, id); n != 1 {
		t.Fatalf("completion reminder lines = %d, want exactly 1", n)
	}
}

// recordComesAfterAnswer checks that the turn asked for with text was over
// when a completion was first read: looking at the pending list instead would
// race the wake, which may be quicker than the test.
func recordComesAfterAnswer(t *testing.T, app *ConversationApp, convID, text string) {
	t.Helper()
	conv, err := app.deps.Convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	asked, answered := false, false
	for _, m := range conv.Messages() {
		switch {
		case m.Role() == enum.RoleUser && m.Content() == text:
			asked = true
		case asked && m.Role() == enum.RoleAssistant:
			answered = true
		case m.UserType() == enum.LLMUserTypeSystem && strings.Contains(m.Content(), "Background completions"):
			if !answered {
				t.Fatal("the turn read a completion that arrived after it began")
			}
			return
		}
	}
	t.Fatal("no turn read the completion")
}

// The same preflight arrival on a successful turn: the finish postdates
// the job-start capture, so the turn must not spend it even though it
// ends 2xx — the wake a successful end triggers delivers it once.
func TestCompletionArrivingDuringPreflightWaitsForWakeOnSuccess(t *testing.T) {
	wrap := &preflightPauseRepo{entered: make(chan struct{}), proceed: make(chan struct{})}
	app, _ := fixtureWith(t, okHandler, func(c drepo.Conversation) drepo.Conversation {
		wrap.Conversation = c
		return wrap
	})
	id := "c_preflight_ok"
	ctx := t.Context()
	if _, err := app.Send(ctx, id, "gw1", "m1", "seed", nil, ownerWebOpts(), nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, app, id)
	wrap.enabled.Store(true)
	done := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, id, "gw1", "m1", "work", nil, ownerWebOpts(), nil)
		done <- err
	}()
	select {
	case <-wrap.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("never entered preflight")
	}
	app.OnCompletion(id, dservice.Completion{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
		Status: "completed", Detail: "conversationId c_side, reportSeq 9",
	})
	close(wrap.proceed)
	if err := <-done; err != nil {
		t.Fatalf("the turn failed: %v", err)
	}
	waitIdle(t, app, id)
	waitFor(t, "the wake reading the late arrival", func() bool {
		return len(app.PendingCompletions(id)) == 0
	})
	recordComesAfterAnswer(t, app, id, "work")
	if n := recordsInHistory(t, app, id); n != 1 {
		t.Fatalf("completion reminders = %d, want exactly 1", n)
	}
}

// The agent runtime reads the same start capture: a finish landing while
// an agent send is in preflight stays pending through the successful turn
// and is delivered by the wake afterwards — once.
func TestCompletionArrivingDuringAgentPreflightWaitsForWake(t *testing.T) {
	wrap := &preflightPauseRepo{entered: make(chan struct{}), proceed: make(chan struct{})}
	app, _, _ := agentFixtureWrap(t, enum.ApprovalPolicyAutoAll, func(c drepo.Conversation) drepo.Conversation {
		wrap.Conversation = c
		return wrap
	})
	id := "c_agent_preflight"
	ctx := t.Context()
	if _, err := app.Send(ctx, id, "", "", "seed", nil, appjob.SendOptions{Agent: "fake"}, nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, app, id)
	wrap.enabled.Store(true)
	done := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, id, "", "", "work", nil, appjob.SendOptions{Agent: "fake"}, nil)
		done <- err
	}()
	select {
	case <-wrap.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("never entered preflight")
	}
	app.OnCompletion(id, dservice.Completion{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
		Status: "completed", Detail: "conversationId c_side, reportSeq 9",
	})
	close(wrap.proceed)
	if err := <-done; err != nil {
		t.Fatalf("the agent turn failed: %v", err)
	}
	waitIdle(t, app, id)
	waitFor(t, "the wake reading the late arrival", func() bool {
		return len(app.PendingCompletions(id)) == 0
	})
	recordComesAfterAnswer(t, app, id, "work")
	if n := recordsInHistory(t, app, id); n != 1 {
		t.Fatalf("completion reminders = %d, want exactly 1", n)
	}
}

// The start capture bounds only the prompt's own spend: an owner steer
// accepted mid-turn still reads live pending, so a finish that landed
// during preflight rides the steer's carry exactly once.
func TestOwnerSteerCarriesPreflightArrival(t *testing.T) {
	wrap := &preflightPauseRepo{entered: make(chan struct{}), proceed: make(chan struct{})}
	app, rt, _ := agentFixtureWrap(t, enum.ApprovalPolicyAutoAll, func(c drepo.Conversation) drepo.Conversation {
		wrap.Conversation = c
		return wrap
	})
	rt.mu.Lock()
	rt.steerable = true
	rt.steered = make(chan string, 1)
	rt.mu.Unlock()
	id := "c_steer_preflight"
	ctx := t.Context()
	if _, err := app.Send(ctx, id, "", "", "seed", nil, appjob.SendOptions{Agent: "fake"}, nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, app, id)
	wrap.enabled.Store(true)
	done := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, id, "", "", "wait for steer", nil, appjob.SendOptions{Agent: "fake"}, nil)
		done <- err
	}()
	select {
	case <-wrap.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("never entered preflight")
	}
	app.OnCompletion(id, dservice.Completion{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
		Status: "completed", Detail: "conversationId c_side, reportSeq 9",
	})
	close(wrap.proceed)
	// The prompt must be live on the wire before the steer can fold.
	waitFor(t, "the agent prompt live", func() bool {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		return len(rt.prompts) >= 2
	})
	taken, _, err := app.SteerInput(ctx, id, valueobject.UserInput{Text: "steer words", Origin: enum.TurnOriginWeb})
	if err != nil || !taken {
		t.Fatalf("owner steer not taken: taken=%v err=%v", taken, err)
	}
	if err := <-done; err != nil {
		t.Fatalf("the steered turn failed: %v", err)
	}
	waitIdle(t, app, id)
	if pending := app.PendingCompletions(id); len(pending) != 0 {
		t.Fatalf("pending after the steered turn = %+v, want the arrival carried once", pending)
	}
	if n := completionRecordLines(t, app, id); n != 1 {
		t.Fatalf("completion reminder lines = %d, want exactly 1", n)
	}
}
