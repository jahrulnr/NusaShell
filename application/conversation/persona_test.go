package appconversation

import (
	"context"
	"strings"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// memPersonas is a persona store holding whatever the test puts in it.
type memPersonas map[string]*aggregate.Persona

func (m memPersonas) List(context.Context) ([]*aggregate.Persona, error) { return nil, nil }
func (m memPersonas) Get(_ context.Context, id string) (*aggregate.Persona, error) {
	if p, ok := m[id]; ok {
		return p, nil
	}
	return nil, apperror.NewNotFoundError("persona "+id, nil)
}
func (m memPersonas) Save(context.Context, *aggregate.Persona, time.Time) error { return nil }
func (m memPersonas) Delete(context.Context, string) error                      { return nil }

func withPersonaStore(t *testing.T, app *ConversationApp) {
	t.Helper()
	def, _ := aggregate.NewPersona(aggregate.DefaultPersonaID, "Default", time.Time{})
	review, _ := aggregate.NewPersona("persona_review", "Reviewer", time.Now())
	_ = review.SetInstructions("Review every change twice.")
	if err := review.SetDefaults(*agentBinding(t, "fake", "swe-2-1"), "", "", valueobject.ConfigSelections{{ID: "mode", Value: "build"}, {ID: "strict", Value: "true"}}); err != nil {
		t.Fatal(err)
	}
	app.deps.Personas = memPersonas{def.ID(): def, review.ID(): review}
}

// An idle room switches persona at once and takes the model it suggests with
// its session options; the agent is told the persona with the next prompt.
func TestIdlePersonaSwitchBringsItsModel(t *testing.T) {
	app, rt, _ := agentFixture(t, enum.ApprovalPolicyAutoAll)
	withPersonaStore(t, app)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_persona", "", "", "look", nil, appjob.SendOptions{Agent: "fake"}, nil); err != nil {
		t.Fatal(err)
	}
	id := "persona_review"
	if parked, err := app.Annotate(ctx, "c_persona", Annotation{Persona: &id}); err != nil || parked {
		t.Fatalf("idle switch = parked %v, %v", parked, err)
	}
	info, err := app.deps.Convs.Info(ctx, "c_persona")
	if err != nil || info.PersonaID != id || info.ModelID != "swe-2-1" {
		t.Fatalf("record = persona %q model %q, %v", info.PersonaID, info.ModelID, err)
	}
	if mode, _ := info.AgentOptions.Value("mode"); mode != "build" {
		t.Fatalf("record options = %v, want the persona's mode", info.AgentOptions)
	}
	if strict, _ := info.AgentOptions.Value("strict"); strict != "true" {
		t.Fatalf("record options = %v, want the persona's strict pick", info.AgentOptions)
	}
	if _, err := app.Send(ctx, "c_persona", "", "", "again", nil, appjob.SendOptions{Agent: "fake"}, nil); err != nil {
		t.Fatal(err)
	}
	prompts := rt.Prompts()
	if got := prompts[len(prompts)-1].Persona; !strings.Contains(got, "Review every change twice.") {
		t.Fatalf("agent prompt persona = %q", got)
	}
}

// A switch while a turn runs waits for the next turn, model and all.
func TestPersonaSwitchWaitsForTheNextTurn(t *testing.T) {
	app, rt, _ := agentFixture(t, enum.ApprovalPolicyAutoAll)
	withPersonaStore(t, app)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_pp", "", "", "look", nil, appjob.SendOptions{Agent: "fake"}, nil); err != nil {
		t.Fatal(err)
	}
	release := busyTurn(t, app, rt, "c_pp")
	defer release()
	id := "persona_review"
	parked, err := pickWhileBusy(t, "a turn ran", func() (bool, error) {
		return app.Annotate(ctx, "c_pp", Annotation{Persona: &id})
	})
	if err != nil || !parked {
		t.Fatalf("switch = parked %v, %v", parked, err)
	}
	sel, ok, _ := app.Pending(ctx, "c_pp")
	if !ok || sel.Persona == nil || *sel.Persona != id || sel.AgentModel() != "swe-2-1" || sel.Options["mode"] != "build" {
		t.Fatalf("pending = %+v", sel)
	}
	release()
	waitIdle(t, app, "c_pp")
	if _, err := app.Send(ctx, "c_pp", "", "", "again", nil, appjob.SendOptions{Agent: "fake"}, nil); err != nil {
		t.Fatal(err)
	}
	info, _ := app.deps.Convs.Info(ctx, "c_pp")
	if mode, _ := info.AgentOptions.Value("mode"); info.PersonaID != id || mode != "build" {
		t.Fatalf("record persona = %q options %v after the next turn", info.PersonaID, info.AgentOptions)
	}
}

// A persona that suggests an agent cannot move an ssh room onto it: the
// suggestion drops like any binding the room cannot run, and the switch
// lands with the room's own provider and model untouched.
func TestSSHRoomPersonaAgentSuggestionKeepsModel(t *testing.T) {
	app, _, _ := agentFixture(t, enum.ApprovalPolicyAutoAll)
	withPersonaStore(t, app)
	ctx := t.Context()
	conv, err := aggregate.NewConversation("c_ssh")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetEnvironment(enum.EnvironmentSSH, "ssh_1"); err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	if err := app.deps.Convs.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}
	id := "persona_review"
	parked, err := app.Annotate(ctx, "c_ssh", Annotation{Persona: &id})
	if err != nil || parked {
		t.Fatalf("switch = parked %v, %v", parked, err)
	}
	info, err := app.deps.Convs.Info(ctx, "c_ssh")
	if err != nil {
		t.Fatal(err)
	}
	if info.PersonaID != id || info.ProviderID != "gw1" || info.ModelID != "m1" || info.AgentID != "" {
		t.Fatalf("room = persona %q agent %q provider %q model %q, want persona_review on gw1/m1",
			info.PersonaID, info.AgentID, info.ProviderID, info.ModelID)
	}
}

func TestUnknownPersonaIsRefused(t *testing.T) {
	app, _, _ := agentFixture(t, enum.ApprovalPolicyAutoAll)
	withPersonaStore(t, app)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_np", "", "", "look", nil, appjob.SendOptions{Agent: "fake"}, nil); err != nil {
		t.Fatal(err)
	}
	id := "persona_nope"
	if _, err := app.Annotate(ctx, "c_np", Annotation{Persona: &id}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("unknown persona = %v, want 400", err)
	}
}
