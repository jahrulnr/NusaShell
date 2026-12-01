package appcontrol

import (
	"context"
	"strings"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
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
// room whose sidekickOf names the lead.
type roomSidekicks struct{ rooms *fakeRooms }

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
	t.Helper()
	app, rooms, turns := setupSteer(t, nil, nil, steers)
	f, err := aggregate.NewFusion("fusion_pair", "Pair", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	lead, _ := valueobject.NewHarnessBinding("prov", "m1")
	side, _ := valueobject.NewAgentBinding("codex", "gpt-x")
	if err := f.SetPair(lead, side, ""); err != nil {
		t.Fatal(err)
	}
	rooms.mu.Lock()
	rooms.infos[0].FusionID = f.ID()
	rooms.infos[0].ProjectID = "p1"
	rooms.mu.Unlock()
	app.UseFusions(fakeFusions{f: f}, roomSidekicks{rooms})
	return app, rooms, turns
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

func TestHandoffToABusySidekickIsAnUpdate(t *testing.T) {
	steers := &fakeSteers{taken: true}
	app, _, turns := setupFusion(t, steers)
	if _, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "one"}); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	out, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "stop at the API", Block: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	if out["delivery"] != "update" || out["status"] != "running" {
		t.Fatalf("out = %v", out)
	}
	// An update is the lead's words, recorded as its handoff — never folded as
	// an owner line.
	if len(steers.inputs) != 1 || steers.inputs[0].Text != "stop at the API" || steers.inputs[0].Handoff == nil ||
		steers.inputs[0].Handoff.Kind != enum.HandoffUpdate || !steers.inputs[0].Recorded() {
		t.Fatalf("steered = %+v", steers.inputs)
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
