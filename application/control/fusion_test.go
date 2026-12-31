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
	// busy answers RoomBusy; nil is a room whose worker is always idle.
	busy func(convID string) bool
	// boxes holds the running turns' input mailboxes a test installs,
	// keyed by room — the fake's stand-in for the worker's Running() job.
	// Nil keeps the legacy room-level arrival path.
	boxes *steerBoxes
}

func (s roomSidekicks) RoomBusy(convID string) bool { return s.busy != nil && s.busy(convID) }

// FusionSteering answers the room's installed turn mailbox, nil when the
// test never opened one — the same answer the real app gives with no
// steerable turn running.
func (s roomSidekicks) FusionSteering(convID string) *appjob.SteeringInput {
	if s.boxes == nil {
		return nil
	}
	return s.boxes.get(convID)
}

// steerBoxes are the per-room steering mailboxes tests submit into
// directly — a pointer so the copy UseFusions stores sees the same map
// the test holds.
type steerBoxes struct {
	mu sync.Mutex
	m  map[string]*appjob.SteeringInput
}

// get answers the room's mailbox without creating one; mailbox creates.
func (b *steerBoxes) get(convID string) *appjob.SteeringInput {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.m[convID]
}

// mailbox answers the room's running turn mailbox, creating it on first
// use so a test can accept a steer into it before the wait begins.
func (b *steerBoxes) mailbox(convID string) *appjob.SteeringInput {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.m == nil {
		b.m = map[string]*appjob.SteeringInput{}
	}
	box := b.m[convID]
	if box == nil {
		box = appjob.NewSteeringInput()
		b.m[convID] = box
	}
	return box
}

type arrivalCount struct {
	mu sync.Mutex
	n  map[string]valueobject.InputArrival
	// q is the queued-only latest, mirroring ConversationApp.queued.
	q map[string]valueobject.InputArrival
}

func (s roomSidekicks) LastArrival(convID string) valueobject.InputArrival {
	if s.arrivals == nil {
		return valueobject.InputArrival{}
	}
	s.arrivals.mu.Lock()
	defer s.arrivals.mu.Unlock()
	return s.arrivals.n[convID]
}

// LastQueuedArrival answers the room's newest queued input alone, like the
// real app's — a later steer echo cannot overwrite it.
func (s roomSidekicks) LastQueuedArrival(convID string) valueobject.InputArrival {
	if s.arrivals == nil {
		return valueobject.InputArrival{}
	}
	s.arrivals.mu.Lock()
	defer s.arrivals.mu.Unlock()
	return s.arrivals.q[convID]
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
	if via == "queued" {
		// The queue keeps its own sequence, like the real app's.
		arrival.Seq = s.arrivals.q[convID].Seq + 1
		s.arrivals.q[convID] = arrival
	}
	s.arrivals.mu.Unlock()
}

func (s roomSidekicks) SideRoom(ctx context.Context, leadID string, role enum.RoomRole) (drepo.ConversationInfo, bool, error) {
	rows, _ := s.rooms.List(ctx)
	for _, r := range rows {
		if r.Role() == role && r.Marks.Parent() == leadID {
			return r, true, nil
		}
	}
	return drepo.ConversationInfo{}, false, nil
}

// Clear stands in for the conversation app's room clear: the room's
// messages go, its count drops to zero, and the call is recorded. A staged
// clearErr fails the call instead, leaving the room untouched.
func (s roomSidekicks) Clear(_ context.Context, convID string) error {
	s.rooms.mu.Lock()
	defer s.rooms.mu.Unlock()
	if s.rooms.clearErr != nil {
		return s.rooms.clearErr
	}
	s.rooms.msgs[convID] = nil
	for i := range s.rooms.infos {
		if s.rooms.infos[i].ID == convID {
			s.rooms.infos[i].MessageCount = 0
		}
	}
	s.rooms.clears = append(s.rooms.clears, convID)
	return nil
}

// setupFusion makes c_self the lead of a fusion whose sidekick is the agent
// codex on model gpt-x.
func setupFusion(t *testing.T, steers Steers) (*App, *fakeRooms, *fakeTurns) {
	app, rooms, turns, _ := setupFusionRooms(t, steers)
	return app, rooms, turns
}

func setupFusionRooms(t *testing.T, steers Steers) (*App, *fakeRooms, *fakeTurns, roomSidekicks) {
	app, rooms, turns, sidekicks, _ := setupFusionAggregate(t, steers)
	return app, rooms, turns, sidekicks
}

// setupFusionAggregate is setupFusionRooms plus the fusion aggregate the
// fake store serves, so a test can edit its wait settings mid-scenario.
func setupFusionAggregate(t *testing.T, steers Steers) (*App, *fakeRooms, *fakeTurns, roomSidekicks, *aggregate.Fusion) {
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
	sidekicks := roomSidekicks{rooms: rooms, arrivals: &arrivalCount{n: map[string]valueobject.InputArrival{}, q: map[string]valueobject.InputArrival{}}, boxes: &steerBoxes{}}
	app.UseFusions(fakeFusions{f: f}, sidekicks)
	return app, rooms, turns, sidekicks, f
}

func TestFirstHandoffOpensTheSidekickAndReturnsItsReport(t *testing.T) {
	app, _, turns := setupFusion(t, &fakeSteers{})
	out, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "add the endpoint"}, false)
	if err != nil {
		t.Fatal(err)
	}
	r := <-turns.runs
	if r.agent != "codex" || r.model != "gpt-x" || r.opts.Marks.SidekickOf != "c_self" || r.project != "p1" {
		t.Fatalf("sidekick opened as %+v", r)
	}
	// The sidekick room asks for its lead's label, suffixed.
	if r.opts.LabelBase != "otter-sidekick" {
		t.Fatalf("sidekick label base = %q, want otter-sidekick", r.opts.LabelBase)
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

// A lead with no handle yet still names its sidekick's role: the base is
// "sidekick" alone, never a suffix on nothing.
func TestSidekickLabelFallsBackToTheRoleWithoutALeadLabel(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{})
	rooms.mu.Lock()
	rooms.infos[0].Label = ""
	rooms.mu.Unlock()
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "add the endpoint"}, false); err != nil {
		t.Fatal(err)
	}
	r := <-turns.runs
	if r.opts.LabelBase != "sidekick" {
		t.Fatalf("sidekick label base = %q, want sidekick", r.opts.LabelBase)
	}
}

func TestLaterHandoffContinuesTheSameSidekick(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{})
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	out, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "two"}, false)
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
		if i.Marks.SidekickOf == "c_self" {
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
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	time.AfterFunc(700*time.Millisecond, func() { side.arrive("c_self") })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	out, err := app.HandOff(ctx, "c_self", enum.RoomSidekick, HandoffInput{Message: "stop at the API"}, false)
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
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	time.AfterFunc(700*time.Millisecond, func() {
		side.arriveInput("c_self", valueobject.UserInput{Text: "owner steered this", InputID: "req-steer"}, "steer")
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	out, err := app.AwaitHandoff(ctx, "c_self", enum.RoomSidekick, false)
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
	wantNext := `New input from owner was steered into your running turn before or while you waited ("owner steered this") — it usually already shows in your turn. Answer it if you have not yet, then call sidekick_wait; or sidekick to redirect, sidekick_stop to stop.`
	if out["next"] != wantNext {
		t.Fatalf("next = %q, want %q", out["next"], wantNext)
	}
}

// Two inputs can land inside one poll: the release names the latest and the
// count, and queued input is instructions the lead has not already seen.
func TestHandoffWaitReleaseNamesLatestQueuedInputAndCount(t *testing.T) {
	app, _, turns, side := setupFusionRooms(t, &fakeSteers{})
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false); err != nil {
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
	out, err := app.AwaitHandoff(ctx, "c_self", enum.RoomSidekick, false)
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
	_, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "x"}, false)
	if apperror.As(err).StatusCode() != 400 {
		t.Fatalf("err = %v, want 400", err)
	}
}

// A brief handed to the queue starts its turn a moment later, and the room is
// idle in between: the report must be the reply to that brief, never the one
// before it.
func TestHandoffReportWaitsForTheBriefToLand(t *testing.T) {
	app, _, turns := setupFusion(t, &fakeSteers{})
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false); err != nil {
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
	out, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "two"}, false)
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
	out, err := app.HandOff(ctx, "c_self", enum.RoomSidekick, HandoffInput{Message: "add the endpoint"}, false)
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
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false); err != nil {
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
	out, err := app.AwaitHandoff(waitCtx, "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["status"] != "running" || out["released"] != "waiting_on_owner" || !strings.Contains(out["next"].(string), "Run tests") {
		t.Fatalf("out = %v", out)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer cancel()
	if _, err := app.AwaitHandoff(ctx, "c_self", enum.RoomSidekick, false); err != context.DeadlineExceeded {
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

// A question the side asks ends the lead's wait once, carrying what the
// lead needs to answer it; the lead's answer is recorded as the lead's, and a
// second answer to the same question is refused. Before this, a side's
// question parked the lead forever (#28); #547 gave the critic the same
// answer path the sidekick has.
func TestHandoffWaitEndsForAQuestionAndTheLeadAnswersIt(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, rooms, turns, _, _ := setupSidesFusion(t, &fakeSteers{})
			if _, err := sideHandoff(app, role, "one"); err != nil {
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
			out, err := app.AwaitHandoff(waitCtx, "c_self", role, false)
			if err != nil {
				t.Fatal(err)
			}
			view, _ := out["question"].(map[string]any)
			if out["status"] != "running" || out["released"] != "waiting_on_question" || view["id"] != "eli_1" ||
				view["message"] != "Which store?" || view["schema"] == nil || !strings.Contains(out["next"].(string), dservice.SideToolsOf(role).Answer) {
				t.Fatalf("out = %v", out)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
			defer cancel()
			if _, err := app.AwaitHandoff(ctx, "c_self", role, false); err != context.DeadlineExceeded {
				t.Fatalf("a question already told ended the wait again: %v", err)
			}
			res, err := app.AnswerSide(t.Context(), "c_self", role, AnswerInput{ID: "eli_1", Action: "accept", Content: []byte(`{"store":"sqlite"}`)})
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
			_, err = app.AnswerSide(t.Context(), "c_self", role, AnswerInput{ID: "eli_1", Action: "decline"})
			if code := apperror.As(err).StatusCode(); code != 409 {
				t.Fatalf("a second answer = %v, want 409", err)
			}
		})
	}
}

// A new question after one already told ends the wait again, and a handoff
// that lands while a told question is still open re-tells it at once: the
// brief cannot land until the question is answered, so waiting would only
// run the question into its deadline.
func TestNewQuestionAndHandoffReleaseTheWait(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{taken: true})
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	rooms.mu.Lock()
	rooms.questions = map[string][]valueobject.Elicitation{first.conv: {sidekickQuestion(t, "eli_1")}}
	rooms.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if out, err := app.AwaitHandoff(ctx, "c_self", enum.RoomSidekick, false); err != nil || out["released"] != "waiting_on_question" {
		t.Fatalf("first question: %v %v", out, err)
	}
	rooms.mu.Lock()
	rooms.questions[first.conv] = append(rooms.questions[first.conv], sidekickQuestion(t, "eli_2"))
	rooms.mu.Unlock()
	out, err := app.AwaitHandoff(ctx, "c_self", enum.RoomSidekick, false)
	if view, _ := out["question"].(map[string]any); err != nil || view["id"] != "eli_2" {
		t.Fatalf("second question: %v %v", out, err)
	}
	out, err = app.HandOff(ctx, "c_self", enum.RoomSidekick, HandoffInput{Message: "use sqlite"}, false)
	if view, _ := out["question"].(map[string]any); err != nil || out["delivery"] != "update" || out["released"] != "waiting_on_question" || view["id"] != "eli_1" {
		t.Fatalf("handoff over an open question: %v %v", out, err)
	}
}

// Only questions are the lead's to answer: an id that names no open question
// — a permission's, say — is refused, and nothing is recorded. #547: both
// side roles take this path.
func TestSideAnswerRefusesWhatIsNotAnOpenQuestion(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, rooms, turns, _, _ := setupSidesFusion(t, &fakeSteers{})
			if _, err := sideHandoff(app, role, "one"); err != nil {
				t.Fatal(err)
			}
			<-turns.runs
			_, err := app.AnswerSide(t.Context(), "c_self", role, AnswerInput{ID: "apr_1", Action: "accept"})
			if apperror.As(err).StatusCode() != 404 {
				t.Fatalf("answer to a permission id = %v, want 404", err)
			}
			if _, err := app.AnswerSide(t.Context(), "c_self", role, AnswerInput{Action: "accept"}); apperror.As(err).StatusCode() != 400 {
				t.Fatalf("answer without an id = %v, want 400", err)
			}
			rooms.mu.Lock()
			defer rooms.mu.Unlock()
			if len(rooms.answers) != 0 {
				t.Fatalf("recorded = %v", rooms.answers)
			}
		})
	}
}

// A wait its caller abandons — an agent's MCP client dropping a long call —
// leaves the sidekick working. Only the owner stopping the lead's turn stops
// it, and only a turn that handed work off.
func TestOnlyTheOwnersStopOfAHandoffTurnStopsTheSidekick(t *testing.T) {
	app, _, turns := setupFusion(t, &fakeSteers{})
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(300*time.Millisecond, cancel)
	if _, err := app.AwaitHandoff(ctx, "c_self", enum.RoomSidekick, false); err != context.Canceled {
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
	if _, err := app.AwaitHandoff(ctx, "c_self", enum.RoomSidekick, false); err != context.Canceled {
		t.Fatalf("err = %v", err)
	}
	app.TurnEnded("c_self", apperror.New(408, "turn canceled", dservice.ErrServerRestarted))
	if got := turns.cancels(); len(got) != 0 {
		t.Fatalf("a restart stopped %v", got)
	}
	if _, err := app.AwaitHandoff(ctx, "c_self", enum.RoomSidekick, false); err != context.Canceled {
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
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "continue independently", Wait: &wait}, false); err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	app.TurnEnded("c_self", apperror.FromStatus(408, "provider request timed out", errors.New("upstream HTTP 408")))
	if got := turns.cancels(); len(got) != 0 {
		t.Fatalf("provider 408 canceled sidekick %v", got)
	}
}

// One wait call is bounded: when its window ends with the sidekick still
// working the call releases "wait_window" — status stays "running", the
// counts say how long it waited, and next sends the lead back to
// sidekick_wait. The sidekick keeps working; nothing is stopped. The window
// arrives as a parameter so a test need not wait out a real one.
func TestAwaitReportReleasesOnItsWindow(t *testing.T) {
	app, _, turns, _ := setupFusionRooms(t, &fakeSteers{})
	wait := false
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one", Wait: &wait}, false); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	window := 1200 * time.Millisecond
	out, err := app.awaitReport(ctx, "c_self", enum.RoomSidekick, first.conv, 0, window, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("wait_window release: %v", out)
	if out["released"] != "wait_window" || out["status"] != "running" {
		t.Fatalf("out = %v", out)
	}
	waited, _ := out["waitedSeconds"].(int)
	seconds, _ := out["windowSeconds"].(int)
	if want := int(window.Seconds()); seconds != want || waited < seconds {
		t.Fatalf("waitedSeconds = %d windowSeconds = %d, want window = %d and waited >= window", waited, seconds, want)
	}
	next, _ := out["next"].(string)
	if !strings.Contains(next, "sidekick_wait") || !strings.Contains(next, "end this turn and receive a completion") {
		t.Fatalf("next = %q", next)
	}
	if got := turns.cancels(); len(got) != 0 {
		t.Fatalf("a window release cancelled the sidekick %v", got)
	}
}

// A windowed wait releases on its window while the sidekick keeps working:
// the next wait on the same handoff still returns the report.
func TestAwaitReportWindowReleaseLeavesWorkRunning(t *testing.T) {
	app, rooms, turns, _ := setupFusionRooms(t, &fakeSteers{})
	gate := make(chan struct{})
	var gateOnce sync.Once
	unblock := func() { gateOnce.Do(func() { close(gate) }) }
	defer unblock()
	turns.mu.Lock()
	turns.gate = gate
	turns.mu.Unlock()
	wait := false
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "slow brief", Wait: &wait}, false); err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	side := sidekickRoom(t, rooms)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	out, err := app.awaitReport(ctx, "c_self", enum.RoomSidekick, side, 0, 50*time.Millisecond, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["released"] != "wait_window" || out["status"] != "running" {
		t.Fatalf("out = %v, want a wait_window release", out)
	}
	unblock()
	done, err := app.awaitReport(ctx, "c_self", enum.RoomSidekick, side, 0, 10*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	report, _ := done["report"].(string)
	if done["released"] != nil || done["status"] != "completed" || !strings.Contains(report, "slow brief") {
		t.Fatalf("wait after the release = %v, want the report", done)
	}
}

// unlimited lifts the window entirely: even a tiny injected window cannot
// release the wait while the sidekick works; the report still arrives.
func TestAwaitReportUnlimitedHasNoWindow(t *testing.T) {
	app, rooms, turns, _ := setupFusionRooms(t, &fakeSteers{})
	gate := make(chan struct{})
	var gateOnce sync.Once
	unblock := func() { gateOnce.Do(func() { close(gate) }) }
	defer unblock()
	turns.mu.Lock()
	turns.gate = gate
	turns.mu.Unlock()
	wait := false
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "slow brief", Wait: &wait}, false); err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	side := sidekickRoom(t, rooms)
	done := make(chan map[string]any, 1)
	go func() {
		out, err := app.awaitReport(t.Context(), "c_self", enum.RoomSidekick, side, 0, 50*time.Millisecond, true)
		if err != nil {
			t.Error(err)
		}
		done <- out
	}()
	// Well past the injected window: an unlimited wait must still be blocked
	// on the sidekick.
	time.Sleep(400 * time.Millisecond)
	select {
	case out := <-done:
		t.Fatalf("an unlimited wait released on its window: %v", out)
	default:
	}
	unblock()
	select {
	case out := <-done:
		report, _ := out["report"].(string)
		if out["released"] != nil || out["status"] != "completed" || !strings.Contains(report, "slow brief") {
			t.Fatalf("unlimited wait = %v, want the report", out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the unlimited wait never returned after the sidekick finished")
	}
}

// A wait whose client keeps the call alive with progress has no window when
// the fusion allows it: the sidekick working past any window still answers
// its report, never a wait_window release.
func TestKeepAliveWaitHasNoWindow(t *testing.T) {
	app, _, turns, _ := setupFusionRooms(t, &fakeSteers{})
	gate := make(chan struct{})
	turns.mu.Lock()
	turns.gate = gate
	turns.mu.Unlock()
	wait := false
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "slow brief", Wait: &wait}, false); err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	done := make(chan map[string]any, 1)
	go func() {
		out, err := app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, true)
		if err != nil {
			t.Error(err)
		}
		done <- out
	}()
	// Well past any window a default fusion computes: the wait must still be
	// blocked on the sidekick.
	time.Sleep(900 * time.Millisecond)
	select {
	case out := <-done:
		t.Fatalf("a keepAlive wait released while the sidekick worked: %v", out)
	default:
	}
	close(gate)
	select {
	case out := <-done:
		report, _ := out["report"].(string)
		if out["released"] != nil || out["status"] != "completed" || !strings.Contains(report, "slow brief") {
			t.Fatalf("keepAlive wait = %v, want the report", out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the keepAlive wait never returned after the sidekick finished")
	}
}

// A release that lands as the window expires still wins: new input steered
// to the lead is first seen on the tick the window would end, and the
// release checks run before the window does.
func TestAwaitReportEarlyReleaseBeatsTheWindow(t *testing.T) {
	app, _, turns, side := setupFusionRooms(t, &fakeSteers{})
	wait := false
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one", Wait: &wait}, false); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	time.AfterFunc(1100*time.Millisecond, func() { side.arrive("c_self") })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	out, err := app.awaitReport(ctx, "c_self", enum.RoomSidekick, first.conv, 0, 1200*time.Millisecond, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["released"] != "new_input" || out["status"] != "running" {
		t.Fatalf("out = %v, want new_input not wait_window", out)
	}
}

// A permission the sidekick newly raises on the window's last tick still
// releases waiting_on_owner, not wait_window.
func TestAwaitReportPermissionBeatsTheWindow(t *testing.T) {
	app, rooms, turns, _ := setupFusionRooms(t, &fakeSteers{})
	wait := false
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one", Wait: &wait}, false); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	side := sidekickRoom(t, rooms)
	req, err := valueobject.NewApprovalRequest("apr_1", "call-1", "Run tests", "", enum.ToolActionExecute,
		[]valueobject.ApprovalOption{{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce}})
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(1100*time.Millisecond, func() {
		rooms.mu.Lock()
		rooms.approvals = map[string][]valueobject.ApprovalRequest{side: {req}}
		rooms.mu.Unlock()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	out, err := app.awaitReport(ctx, "c_self", enum.RoomSidekick, first.conv, 0, 1200*time.Millisecond, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["released"] != "waiting_on_owner" || out["status"] != "running" {
		t.Fatalf("out = %v, want waiting_on_owner not wait_window", out)
	}
}

// A question the sidekick asks on the window's last tick still releases
// waiting_on_question, not wait_window.
func TestAwaitReportQuestionBeatsTheWindow(t *testing.T) {
	app, rooms, turns, _ := setupFusionRooms(t, &fakeSteers{})
	wait := false
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one", Wait: &wait}, false); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	side := sidekickRoom(t, rooms)
	q := sidekickQuestion(t, "eli_w")
	time.AfterFunc(1100*time.Millisecond, func() {
		rooms.mu.Lock()
		rooms.questions = map[string][]valueobject.Elicitation{side: {q}}
		rooms.mu.Unlock()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	out, err := app.awaitReport(ctx, "c_self", enum.RoomSidekick, first.conv, 0, 1200*time.Millisecond, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["released"] != "waiting_on_question" || out["status"] != "running" {
		t.Fatalf("out = %v, want waiting_on_question not wait_window", out)
	}
}

// The window a wait runs with is the fusion's target minutes less the fixed
// margin; unlimited needs both the fusion's setting and the caller's
// keep-alive.
func TestWaitWindowFromFusionSettings(t *testing.T) {
	f, err := aggregate.NewFusion("fusion_pair", "Pair", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name          string
		target        int
		unlimitedWith bool
		keepAlive     bool
		wantWindow    time.Duration
		wantUnlimited bool
	}{
		{"5m default with progress", 5, true, true, 270 * time.Second, true},
		{"5m without progress", 5, true, false, 270 * time.Second, false},
		{"30m with progress allowed", 30, true, true, 1770 * time.Second, true},
		{"30m with progress disallowed", 30, false, true, 1770 * time.Second, false},
		{"30m without progress, allowed", 30, true, false, 1770 * time.Second, false},
		{"30m without progress, disallowed", 30, false, false, 1770 * time.Second, false},
		{"1m keeps the full minute", 1, true, true, 60 * time.Second, true},
		{"2m keeps the full minutes", 2, true, false, 120 * time.Second, false},
		{"3m keeps the full minutes", 3, false, true, 180 * time.Second, false},
		{"4m keeps the full minutes", 4, true, true, 240 * time.Second, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := f.SetWaitSettings(tc.target, tc.unlimitedWith); err != nil {
				t.Fatal(err)
			}
			window, unlimited := waitWindow(f, tc.keepAlive)
			if window != tc.wantWindow || unlimited != tc.wantUnlimited {
				t.Fatalf("waitWindow = %v/%v, want %v/%v", window, unlimited, tc.wantWindow, tc.wantUnlimited)
			}
		})
	}
}

// The window and unlimited flag a wait runs with are snapshots of the
// fusion's settings taken when the call starts: an edit while the wait runs
// cannot reach it — the call keeps the window it was given — and the next
// call computes from the new values.
func TestWaitSettingsAreSnapshotPerCall(t *testing.T) {
	app, _, turns, _, f := setupFusionAggregate(t, &fakeSteers{})
	wait := false
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one", Wait: &wait}, false); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	// The in-flight wait carries the window it was called with.
	done := make(chan map[string]any, 1)
	go func() {
		out, err := app.awaitReport(ctx, "c_self", enum.RoomSidekick, first.conv, 0, 1200*time.Millisecond, false)
		if err != nil {
			t.Error(err)
		}
		done <- out
	}()
	// A later setting edit lands while the wait runs: were the wait to read
	// the fusion again it would go unlimited and never release — it still
	// releases on the window it started with.
	if err := f.SetWaitSettings(30, true); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-done:
		if out["released"] != "wait_window" || out["windowSeconds"] != 1 {
			t.Fatalf("in-flight wait = %v, want the snapshot's wait_window release", out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the in-flight wait did not release on the window it was called with")
	}
	// The next call reads the edited settings: 30 minutes → a 1770s window,
	// and progress-unlimited on.
	window, unlimited := waitWindow(f, true)
	if window != 1770*time.Second || !unlimited {
		t.Fatalf("next call's snapshot = %v/%v, want 1770s/true", window, unlimited)
	}
}

// The window bounds only the busy wait: a sidekick that finishes inside it
// still answers its full report with no release code.
func TestSidekickWaitFinishesInsideTheWindow(t *testing.T) {
	app, _, turns := setupFusion(t, &fakeSteers{})
	out, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false)
	if err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	if out["released"] != nil || out["status"] != "completed" {
		t.Fatalf("first wait = %v", out)
	}
	out, err = app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["released"] != nil || out["status"] != "completed" || out["report"] == nil {
		t.Fatalf("wait inside window = %v", out)
	}
}

func TestFirstHandoffActivatesAPreparedSidekickInsteadOfOpeningAnother(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{})
	rooms.mu.Lock()
	rooms.infos = append(rooms.infos, drepo.ConversationInfo{ID: "c_prepared",
		Title:        "Sidekick · Planner",
		SidePrepared: true,
		ProjectID:    "p1", Marks: valueobject.RoomMarks{SidekickOf: "c_self"}})
	rooms.mu.Unlock()

	out, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "use the prepared room"}, false)
	if err != nil {
		t.Fatal(err)
	}
	r := <-turns.runs
	if r.conv != "c_prepared" {
		t.Fatalf("first handoff ran %q, want the prepared room", r.conv)
	}
	if r.opts.Handoff == nil || r.opts.Handoff.Kind != enum.HandoffFirst || r.opts.Handoff.ID != "c_self" {
		t.Fatalf("prepared activation handoff = %+v", r.opts.Handoff)
	}
	if r.opts.Marks.SidekickOf != "" || r.opts.Agent != "" || r.provider != "" || r.model != "" {
		t.Fatalf("prepared activation must reuse the room and let its job bind the current side: %+v provider=%q model=%q", r.opts, r.provider, r.model)
	}
	if out["delivery"] != "opened" || out["status"] != "completed" {
		t.Fatalf("out = %v", out)
	}
	count := 0
	for _, info := range rooms.infos {
		if info.Marks.SidekickOf == "c_self" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("sidekick rows = %d, want exactly the prepared one", count)
	}
}
