package appcontrol

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type fakeFusions struct {
	drepo.Fusion
	f *aggregate.Fusion
}

func (f fakeFusions) Get(_ context.Context, id string) (*aggregate.Fusion, error) {
	if f.f == nil || f.f.ID() != id {
		return nil, apperror.NewNotFoundError("fusion "+id, nil)
	}
	return f.f, nil
}

// roomSidekicks finds a sidekick the way the conversation app does: the one
// room whose sidekickOf names the lead, and keeps each room's latest arrival.
type roomSidekicks struct {
	rooms    *fakeRooms
	arrivals *arrivalCount
}

type arrivalCount struct {
	mu sync.Mutex
	n  map[string]valueobject.InputArrival
}

func (s roomSidekicks) LastArrival(convID string) valueobject.InputArrival {
	if s.arrivals == nil {
		return valueobject.InputArrival{}
	}
	s.arrivals.mu.Lock()
	defer s.arrivals.mu.Unlock()
	return s.arrivals.n[convID]
}

// arrive stands in for the owner's queued message reaching the lead.
func (s roomSidekicks) arrive(convID string) {
	s.arriveInput(convID, valueobject.UserInput{Text: "owner input"}, "queued")
}

func (s roomSidekicks) arriveInput(convID string, in valueobject.UserInput, via string) {
	s.arrivals.mu.Lock()
	arrival := valueobject.NewInputArrival(in, via)
	arrival.Seq = s.arrivals.n[convID].Seq + 1
	s.arrivals.n[convID] = arrival
	s.arrivals.mu.Unlock()
}

func (s roomSidekicks) Sidekick(ctx context.Context, leadID string) (drepo.ConversationInfo, bool, error) {
	rows, _ := s.rooms.List(ctx)
	for _, r := range rows {
		if r.SidekickOf == leadID {
			return r, true, nil
		}
	}
	return drepo.ConversationInfo{}, false, nil
}

// setupFusion makes c_self the lead of a fusion whose sidekick is the agent
// codex on model gpt-x.
func setupFusion(t *testing.T, steers Steers) (*App, *fakeRooms, *fakeTurns) {
	app, rooms, turns, _ := setupFusionRooms(t, steers)
	return app, rooms, turns
}

func setupFusionRooms(t *testing.T, steers Steers) (*App, *fakeRooms, *fakeTurns, roomSidekicks) {
	t.Helper()
	app, rooms, turns := setupSteer(t, nil, nil, steers)
	f, err := aggregate.NewFusion("fusion_pair", "Pair", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	leadRuntime, _ := valueobject.NewHarnessBinding("prov", "m1")
	lead, _ := valueobject.NewFusionSide(leadRuntime, "", nil)
	sideRuntime, _ := valueobject.NewAgentBinding("codex", "gpt-x")
	side, _ := valueobject.NewFusionSide(sideRuntime, "", nil)
	if err := f.SetPair(lead, side); err != nil {
		t.Fatal(err)
	}
	rooms.mu.Lock()
	rooms.infos[0].FusionID = f.ID()
	rooms.infos[0].ProjectID = "p1"
	rooms.mu.Unlock()
	sidekicks := roomSidekicks{rooms: rooms, arrivals: &arrivalCount{n: map[string]valueobject.InputArrival{}}}
	app.UseFusions(fakeFusions{f: f}, sidekicks)
	return app, rooms, turns, sidekicks
}

func TestFirstHandoffOpensTheSidekickAndReturnsItsReport(t *testing.T) {
	app, _, turns := setupFusion(t, &fakeSteers{})
	out, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "add the endpoint"})
	if err != nil {
		t.Fatal(err)
	}
	r := <-turns.runs
	if r.agent != "codex" || r.model != "gpt-x" || r.opts.SidekickOf != "c_self" || r.project != "p1" {
		t.Fatalf("sidekick opened as %+v", r)
	}
	// The line is the brief alone; its handoff record frames it for the model.
	if r.text != "add the endpoint" || r.opts.Handoff == nil || r.opts.Handoff.Kind != enum.HandoffFirst {
		t.Fatalf("first brief = %q handoff = %+v", r.text, r.opts.Handoff)
	}
	if r.relay != nil {
		t.Fatalf("a brief is the sidekick's task, not relayed data: %+v", r.relay)
	}
	if out["status"] != "completed" || out["delivery"] != "opened" || !strings.Contains(out["report"].(string), "add the endpoint") {
		t.Fatalf("report = %v", out)
	}
}

func TestLaterHandoffContinuesTheSameSidekick(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{})
	if _, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "one"}); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	out, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "two"})
	if err != nil {
		t.Fatal(err)
	}
	second := <-turns.runs
	if second.conv != first.conv {
		t.Fatalf("a second sidekick was opened: %s then %s", first.conv, second.conv)
	}
	if second.text != "two" || second.opts.Handoff == nil || second.opts.Handoff.Kind != enum.HandoffNext {
		t.Fatalf("continuing brief = %q handoff = %+v", second.text, second.opts.Handoff)
	}
	if out["delivery"] != "turn" && out["delivery"] != "continued" {
		t.Fatalf("delivery = %v", out["delivery"])
	}
	if report, _ := out["report"].(string); !strings.Contains(report, "two") {
		t.Fatalf("the report must be the reply to the latest brief, got %q", report)
	}
	n := 0
	for _, i := range rooms.infos {
		if i.SidekickOf == "c_self" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("sidekick rooms = %d, want exactly one", n)
	}
}

// A brief sent while the sidekick works joins that work, and the lead waits
// on it like any handoff — here until the owner writes to the lead.
func TestHandoffToABusySidekickIsAnUpdate(t *testing.T) {
	steers := &fakeSteers{taken: true}
	app, _, turns, side := setupFusionRooms(t, steers)
	if _, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "one"}); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	time.AfterFunc(700*time.Millisecond, func() { side.arrive("c_self") })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	out, err := app.Sidekick(ctx, "c_self", HandoffInput{Message: "stop at the API"})
	if err != nil {
		t.Fatal(err)
	}
	if out["delivery"] != "update" || out["status"] != "running" || out["released"] != "new_input" {
		t.Fatalf("out = %v", out)
	}
	// An update is the lead's words, recorded as its handoff — never folded as
	// an owner line.
	if len(steers.inputs) != 1 || steers.inputs[0].Text != "stop at the API" || steers.inputs[0].Handoff == nil ||
		steers.inputs[0].Handoff.Kind != enum.HandoffUpdate || !steers.inputs[0].Recorded() {
		t.Fatalf("steered = %+v", steers.inputs)
	}
}

// A steered input usually already appeared in the lead's running turn: the
// release names it as a steer, with its submitting id and preview, so the
// lead does not treat it as unseen queued work.
func TestHandoffWaitReleaseNamesASteeredInput(t *testing.T) {
	app, _, turns, side := setupFusionRooms(t, &fakeSteers{})
	if _, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "one"}); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	time.AfterFunc(700*time.Millisecond, func() {
		side.arriveInput("c_self", valueobject.UserInput{Text: "owner steered this", InputID: "req-steer"}, "steer")
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	out, err := app.SidekickWait(ctx, "c_self")
	if err != nil {
		t.Fatal(err)
	}
	if out["released"] != "new_input" || out["status"] != "running" {
		t.Fatalf("out = %v", out)
	}
	input, ok := out["input"].(map[string]any)
	if !ok {
		t.Fatalf("input release facts missing: %v", out)
	}
	if input["source"] != "owner" || input["via"] != "steer" || input["inputId"] != "req-steer" ||
		input["preview"] != "owner steered this" || input["count"] != uint64(1) {
		t.Fatalf("input = %v", input)
	}
	wantNext := `New input from owner was steered into your running turn while you waited ("owner steered this") — it usually already shows in your turn. Answer it if you have not yet, then call sidekick_wait; or sidekick to redirect, sidekick_stop to stop.`
	if out["next"] != wantNext {
		t.Fatalf("next = %q, want %q", out["next"], wantNext)
	}
}

// Two inputs can land inside one poll: the release names the latest and the
// count, and queued input is instructions the lead has not already seen.
func TestHandoffWaitReleaseNamesLatestQueuedInputAndCount(t *testing.T) {
	app, _, turns, side := setupFusionRooms(t, &fakeSteers{})
	if _, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "one"}); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	time.AfterFunc(700*time.Millisecond, func() {
		side.arriveInput("c_self", valueobject.UserInput{Text: "first queued"}, "queued")
		side.arriveInput("c_self", valueobject.UserInput{Text: "second queued", InputID: "acc-2"}, "queued")
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	out, err := app.SidekickWait(ctx, "c_self")
	if err != nil {
		t.Fatal(err)
	}
	input, ok := out["input"].(map[string]any)
	if !ok {
		t.Fatalf("input release facts missing: %v", out)
	}
	if input["source"] != "owner" || input["via"] != "queued" || input["inputId"] != "acc-2" ||
		input["preview"] != "second queued" || input["count"] != uint64(2) {
		t.Fatalf("input = %v", input)
	}
	wantNext := `New input from owner is queued behind your turn ("second queued") (2 inputs arrived; this is the latest.) — it starts once this turn ends. If it changes the work, redirect with sidekick or stop with sidekick_stop; otherwise call sidekick_wait.`
	if out["next"] != wantNext {
		t.Fatalf("next = %q, want %q", out["next"], wantNext)
	}
}

func TestOnlyAFusionLeadHandsOff(t *testing.T) {
	app, _, _ := setup(t)
	app.UseFusions(fakeFusions{}, roomSidekicks{})
	_, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "x"})
	if apperror.As(err).StatusCode() != 400 {
		t.Fatalf("err = %v, want 400", err)
	}
}

// A brief handed to the queue starts its turn a moment later, and the room is
// idle in between: the report must be the reply to that brief, never the one
// before it.
func TestHandoffReportWaitsForTheBriefToLand(t *testing.T) {
	app, _, turns := setupFusion(t, &fakeSteers{})
	if _, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "one"}); err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	q := app.queue.(*fakeQueue)
	q.mu.Lock()
	start := q.onIdle
	q.onIdle = func(convID, text string, attachments []valueobject.Attachment, opts appjob.SendOptions) {
		time.Sleep(1500 * time.Millisecond)
		start(convID, text, attachments, opts)
	}
	q.mu.Unlock()
	out, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "two"})
	if err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	if report, _ := out["report"].(string); !strings.Contains(report, "two") {
		t.Fatalf("the report answered an earlier brief: %q", report)
	}
}

// The wait has no clock and only new input ends it early: input that reached
// the lead before it handed off is not news, so it waits through it to the
// report.
func TestHandoffWaitIgnoresInputFromBeforeIt(t *testing.T) {
	app, _, turns, side := setupFusionRooms(t, &fakeSteers{})
	side.arrive("c_self")
	side.arrive("c_self")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	out, err := app.Sidekick(ctx, "c_self", HandoffInput{Message: "add the endpoint"})
	if err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	if out["status"] != "completed" || out["released"] != nil {
		t.Fatalf("out = %v, want the report", out)
	}
}

// A permission the sidekick newly asks the owner for ends the wait, so the
// lead can tell the owner; one that was already open when sidekick_wait
// started does not end it again.
func TestHandoffWaitEndsForANewPermissionOnly(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{})
	if _, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "one"}); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	req, err := valueobject.NewApprovalRequest("apr_1", "call-1", "Run tests", "", enum.ToolActionExecute,
		[]valueobject.ApprovalOption{{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce}})
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(700*time.Millisecond, func() {
		rooms.mu.Lock()
		rooms.approvals = map[string][]valueobject.ApprovalRequest{first.conv: {req}}
		rooms.mu.Unlock()
	})
	waitCtx, stopWait := context.WithTimeout(t.Context(), 5*time.Second)
	defer stopWait()
	out, err := app.SidekickWait(waitCtx, "c_self")
	if err != nil {
		t.Fatal(err)
	}
	if out["status"] != "running" || out["released"] != "waiting_on_owner" || !strings.Contains(out["next"].(string), "Run tests") {
		t.Fatalf("out = %v", out)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer cancel()
	if _, err := app.SidekickWait(ctx, "c_self"); err != context.DeadlineExceeded {
		t.Fatalf("a permission already open ended the wait again: %v", err)
	}
}

func sidekickQuestion(t *testing.T, id string) valueobject.Elicitation {
	t.Helper()
	q, err := valueobject.NewElicitation(id, "form", "Which store?",
		[]byte(`{"type":"object","properties":{"store":{"type":"string","enum":["sqlite","postgres"]}},"required":["store"]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// A question the sidekick asks ends the lead's wait once, carrying what the
// lead needs to answer it; the lead's answer is recorded as the lead's, and a
// second answer to the same question is refused. Before this, a sidekick's
// question parked the lead forever (#28).
func TestHandoffWaitEndsForAQuestionAndTheLeadAnswersIt(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{})
	if _, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "one"}); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	q := sidekickQuestion(t, "eli_1")
	time.AfterFunc(700*time.Millisecond, func() {
		rooms.mu.Lock()
		rooms.questions = map[string][]valueobject.Elicitation{first.conv: {q}}
		rooms.mu.Unlock()
	})
	waitCtx, stopWait := context.WithTimeout(t.Context(), 5*time.Second)
	defer stopWait()
	out, err := app.SidekickWait(waitCtx, "c_self")
	if err != nil {
		t.Fatal(err)
	}
	view, _ := out["question"].(map[string]any)
	if out["status"] != "running" || out["released"] != "waiting_on_question" || view["id"] != "eli_1" ||
		view["message"] != "Which store?" || view["schema"] == nil || !strings.Contains(out["next"].(string), "sidekick_answer") {
		t.Fatalf("out = %v", out)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer cancel()
	if _, err := app.SidekickWait(ctx, "c_self"); err != context.DeadlineExceeded {
		t.Fatalf("a question already told ended the wait again: %v", err)
	}
	res, err := app.SidekickAnswer(t.Context(), "c_self", AnswerInput{ID: "eli_1", Action: "accept", Content: []byte(`{"store":"sqlite"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if res["answered"] != true || res["action"] != "accept" {
		t.Fatalf("answer result = %v", res)
	}
	rooms.mu.Lock()
	got := rooms.answers["eli_1"]
	rooms.mu.Unlock()
	if got.ResolvedBy != "lead" || string(got.Content) != `{"store":"sqlite"}` {
		t.Fatalf("recorded answer = %+v, want the lead's", got)
	}
	_, err = app.SidekickAnswer(t.Context(), "c_self", AnswerInput{ID: "eli_1", Action: "decline"})
	if code := apperror.As(err).StatusCode(); code != 409 {
		t.Fatalf("a second answer = %v, want 409", err)
	}
}

// A new question after one already told ends the wait again, and a handoff
// that lands while a told question is still open re-tells it at once: the
// brief cannot land until the question is answered, so waiting would only
// run the question into its deadline.
func TestNewQuestionAndHandoffReleaseTheWait(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{taken: true})
	if _, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "one"}); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	rooms.mu.Lock()
	rooms.questions = map[string][]valueobject.Elicitation{first.conv: {sidekickQuestion(t, "eli_1")}}
	rooms.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if out, err := app.SidekickWait(ctx, "c_self"); err != nil || out["released"] != "waiting_on_question" {
		t.Fatalf("first question: %v %v", out, err)
	}
	rooms.mu.Lock()
	rooms.questions[first.conv] = append(rooms.questions[first.conv], sidekickQuestion(t, "eli_2"))
	rooms.mu.Unlock()
	out, err := app.SidekickWait(ctx, "c_self")
	if view, _ := out["question"].(map[string]any); err != nil || view["id"] != "eli_2" {
		t.Fatalf("second question: %v %v", out, err)
	}
	out, err = app.Sidekick(ctx, "c_self", HandoffInput{Message: "use sqlite"})
	if view, _ := out["question"].(map[string]any); err != nil || out["delivery"] != "update" || out["released"] != "waiting_on_question" || view["id"] != "eli_1" {
		t.Fatalf("handoff over an open question: %v %v", out, err)
	}
}

// Only questions are the lead's to answer: an id that names no open question
// — a permission's, say — is refused, and nothing is recorded.
func TestSidekickAnswerRefusesWhatIsNotAnOpenQuestion(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{})
	if _, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "one"}); err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	_, err := app.SidekickAnswer(t.Context(), "c_self", AnswerInput{ID: "apr_1", Action: "accept"})
	if apperror.As(err).StatusCode() != 404 {
		t.Fatalf("answer to a permission id = %v, want 404", err)
	}
	if _, err := app.SidekickAnswer(t.Context(), "c_self", AnswerInput{Action: "accept"}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("answer without an id = %v, want 400", err)
	}
	rooms.mu.Lock()
	defer rooms.mu.Unlock()
	if len(rooms.answers) != 0 {
		t.Fatalf("recorded = %v", rooms.answers)
	}
}

// A wait its caller abandons — an agent's MCP client dropping a long call —
// leaves the sidekick working. Only the owner stopping the lead's turn stops
// it, and only a turn that handed work off.
func TestOnlyTheOwnersStopOfAHandoffTurnStopsTheSidekick(t *testing.T) {
	app, _, turns := setupFusion(t, &fakeSteers{})
	if _, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "one"}); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(300*time.Millisecond, cancel)
	if _, err := app.SidekickWait(ctx, "c_self"); err != context.Canceled {
		t.Fatalf("err = %v", err)
	}
	if got := turns.cancels(); len(got) != 0 {
		t.Fatalf("an abandoned wait stopped %v", got)
	}
	app.TurnEnded("c_self", nil)
	app.TurnEnded("c_self", apperror.New(408, "turn canceled", context.Canceled))
	if got := turns.cancels(); len(got) != 0 {
		t.Fatalf("a turn already settled stopped %v", got)
	}
	if _, err := app.SidekickWait(ctx, "c_self"); err != context.Canceled {
		t.Fatalf("err = %v", err)
	}
	app.TurnEnded("c_self", apperror.New(408, "turn canceled", dservice.ErrServerRestarted))
	if got := turns.cancels(); len(got) != 0 {
		t.Fatalf("a restart stopped %v", got)
	}
	if _, err := app.SidekickWait(ctx, "c_self"); err != context.Canceled {
		t.Fatalf("err = %v", err)
	}
	app.TurnEnded("c_self", apperror.New(408, "turn canceled", dservice.ErrInterruptedByUser))
	if got := turns.cancels(); len(got) != 1 || got[0] != first.conv {
		t.Fatalf("the owner's stop reached %v, want the sidekick %s", got, first.conv)
	}
}

func TestProvider408DoesNotStopSidekickOnLeadTurnEnd(t *testing.T) {
	app, _, turns := setupFusion(t, &fakeSteers{})
	gate := make(chan struct{})
	defer close(gate)
	turns.mu.Lock()
	turns.gate = gate
	turns.mu.Unlock()
	wait := false
	if _, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "continue independently", Wait: &wait}); err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	app.TurnEnded("c_self", apperror.FromStatus(408, "provider request timed out", errors.New("upstream HTTP 408")))
	if got := turns.cancels(); len(got) != 0 {
		t.Fatalf("provider 408 canceled sidekick %v", got)
	}
}

// withWaitWindow shortens the fusion wait window for one test — it is a
// var precisely so a test need not wait out the real 4m30s.
func withWaitWindow(t *testing.T, d time.Duration) {
	t.Helper()
	prev := waitWindow
	waitWindow = d
	t.Cleanup(func() { waitWindow = prev })
}

// One wait call is bounded: when the window ends with the sidekick still
// working the call releases "wait_window" — status stays "running", the
// counts say how long it waited, and next sends the lead back to
// sidekick_wait. The sidekick keeps working; nothing is stopped.
func TestSidekickWaitReleasesOnWaitWindow(t *testing.T) {
	withWaitWindow(t, 1200*time.Millisecond)
	app, _, turns, _ := setupFusionRooms(t, &fakeSteers{})
	wait := false
	if _, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "one", Wait: &wait}); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	out, err := app.SidekickWait(ctx, "c_self")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("wait_window release: %v", out)
	if out["released"] != "wait_window" || out["status"] != "running" {
		t.Fatalf("out = %v", out)
	}
	waited, _ := out["waitedSeconds"].(int)
	window, _ := out["windowSeconds"].(int)
	if want := int(waitWindow.Seconds()); window != want || waited < window {
		t.Fatalf("waitedSeconds = %d windowSeconds = %d, want window = %d and waited >= window", waited, window, want)
	}
	next, _ := out["next"].(string)
	if !strings.Contains(next, "sidekick_wait") || !strings.Contains(next, "continues") {
		t.Fatalf("next = %q", next)
	}
}

// A release that lands inside the window still wins over it — new input
// arrives while the shortened window is still open, and even when it lands
// on the same poll tick the window would expire, the release is checked
// first.
func TestWaitWindowDoesNotPreemptEarlyRelease(t *testing.T) {
	withWaitWindow(t, 1200*time.Millisecond)
	app, _, turns, side := setupFusionRooms(t, &fakeSteers{})
	wait := false
	if _, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "one", Wait: &wait}); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	time.AfterFunc(900*time.Millisecond, func() { side.arrive("c_self") })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	out, err := app.SidekickWait(ctx, "c_self")
	if err != nil {
		t.Fatal(err)
	}
	if out["released"] != "new_input" || out["status"] != "running" {
		t.Fatalf("out = %v, want new_input not wait_window", out)
	}
}

// The window bounds only the busy wait: a sidekick that finishes inside it
// still answers its full report with no release code.
func TestSidekickWaitFinishesInsideTheWindow(t *testing.T) {
	withWaitWindow(t, 10*time.Second)
	app, _, turns := setupFusion(t, &fakeSteers{})
	out, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "one"})
	if err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	if out["released"] != nil || out["status"] != "completed" {
		t.Fatalf("first wait = %v", out)
	}
	out, err = app.SidekickWait(t.Context(), "c_self")
	if err != nil {
		t.Fatal(err)
	}
	if out["released"] != nil || out["status"] != "completed" || out["report"] == nil {
		t.Fatalf("wait inside window = %v", out)
	}
}
