package appconversation

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type memFusions struct {
	mu sync.Mutex
	m  map[string]*aggregate.Fusion
}

func (s *memFusions) List(context.Context) ([]*aggregate.Fusion, error) { return nil, nil }

func (s *memFusions) Get(_ context.Context, id string) (*aggregate.Fusion, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.m[id]
	if !ok {
		return nil, apperror.NewNotFoundError("fusion "+id, nil)
	}
	return f, nil
}

func (s *memFusions) Save(_ context.Context, f *aggregate.Fusion, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[f.ID()] = f
	return nil
}

func (s *memFusions) Delete(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, id)
	return nil
}

var _ drepo.Fusion = (*memFusions)(nil)

func fusionPair(t *testing.T, fusions *memFusions, lead, sidekick valueobject.FusionSide) *aggregate.Fusion {
	t.Helper()
	f, err := aggregate.NewFusion("fusion_t", "Pair", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetPair(lead, sidekick); err != nil {
		t.Fatal(err)
	}
	fusions.m[f.ID()] = f
	return f
}

func harnessSide(t *testing.T, model string) valueobject.FusionSide {
	t.Helper()
	b, err := valueobject.NewHarnessBinding("gw1", model)
	if err != nil {
		t.Fatal(err)
	}
	s, err := valueobject.NewFusionSide(b, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func addFixtureModel(t *testing.T, app *ConversationApp, id string) {
	t.Helper()
	prov, err := app.deps.Providers.Load(t.Context(), "gw1")
	if err != nil {
		t.Fatal(err)
	}
	m, err := entity.NewModel(id)
	if err != nil {
		t.Fatal(err)
	}
	models := append([]entity.Model{}, prov.Models()...)
	models = append(models, m)
	prov.SetModels(models)
	if err := app.deps.Providers.Save(t.Context(), prov); err != nil {
		t.Fatal(err)
	}
}

func seedLeadAndSidekick(t *testing.T, app *ConversationApp, leadID, sideID, provider, model string) {
	t.Helper()
	lead, err := aggregate.NewConversation(leadID)
	if err != nil {
		t.Fatal(err)
	}
	lead.SetProviderID(provider)
	lead.SetModelID(model)
	if err := lead.SetFusion("fusion_t"); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), lead); err != nil {
		t.Fatal(err)
	}
	side, err := aggregate.NewConversation(sideID)
	if err != nil {
		t.Fatal(err)
	}
	side.SetProviderID(provider)
	side.SetModelID(model)
	if err := side.SetSideOf(enum.RoomSidekick, leadID); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), side); err != nil {
		t.Fatal(err)
	}
}

// Case 9: after a fusion edit, Info of the idle sidekick answers the new
// runtime while the store's own record still says the old one.
func TestIdleSidekickInfoReportsTheEditedFusionRuntime(t *testing.T) {
	app, _ := fixture(t, okHandler)
	addFixtureModel(t, app, "m2")
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	app.deps.Fusions = fusions
	f := fusionPair(t, fusions, harnessSide(t, "m1"), harnessSide(t, "m1"))
	seedLeadAndSidekick(t, app, "lead", "side", "gw1", "m1")

	if err := f.SetPair(harnessSide(t, "m1"), harnessSide(t, "m2")); err != nil {
		t.Fatal(err)
	}

	info, err := app.Info(t.Context(), "side")
	if err != nil {
		t.Fatal(err)
	}
	if info.Runtime != enum.RuntimeHarness || info.ProviderID != "gw1" || info.ModelID != "m2" || info.AgentID != "" {
		t.Fatalf("Info = runtime %q agent %q provider %q model %q, want harness gw1/m2", info.Runtime, info.AgentID, info.ProviderID, info.ModelID)
	}
	if info.SideFusionID != "fusion_t" {
		t.Fatalf("SideFusionID = %q, want fusion_t", info.SideFusionID)
	}
	stored, err := app.deps.Convs.Info(t.Context(), "side")
	if err != nil {
		t.Fatal(err)
	}
	if stored.ProviderID != "gw1" || stored.ModelID != "m1" {
		t.Fatalf("store = %s/%s, want the last turn's gw1/m1", stored.ProviderID, stored.ModelID)
	}
}

func agentSide(t *testing.T, agent, model string, options valueobject.ConfigSelections) valueobject.FusionSide {
	t.Helper()
	b, err := valueobject.NewAgentBinding(agent, model)
	if err != nil {
		t.Fatal(err)
	}
	s, err := valueobject.NewFusionSide(b, "", options)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func seedAgentLeadAndSidekick(t *testing.T, app *ConversationApp, leadID, sideID, agent string) {
	t.Helper()
	lead, err := aggregate.NewConversation(leadID)
	if err != nil {
		t.Fatal(err)
	}
	if err := lead.BindAgent(agent); err != nil {
		t.Fatal(err)
	}
	if err := lead.SetFusion("fusion_t"); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), lead); err != nil {
		t.Fatal(err)
	}
	side, err := aggregate.NewConversation(sideID)
	if err != nil {
		t.Fatal(err)
	}
	if err := side.BindAgent(agent); err != nil {
		t.Fatal(err)
	}
	if err := side.SetSideOf(enum.RoomSidekick, leadID); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), side); err != nil {
		t.Fatal(err)
	}
}

// Case 10: AgentOptions of the sidekick reports the side's xhigh as current
// when the agent's own current is medium and the room stored no pick.
func TestSidekickAgentOptionsReportTheFusionPick(t *testing.T) {
	app, rt, _ := agentFixture(t, enum.ApprovalPolicyAutoAll)
	rt.options = []dservice.AgentOption{{
		ID: "reasoning_effort", Name: "Reasoning", Type: "select", Current: "medium",
		Choices: []dservice.OptionChoice{{Value: "medium", Name: "Medium"}, {Value: "xhigh", Name: "Extra high"}},
	}}
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	app.deps.Fusions = fusions
	fusionPair(t, fusions, harnessSide(t, "m1"), agentSide(t, "fake", "", valueobject.ConfigSelections{{ID: "reasoning_effort", Value: "xhigh"}}))
	seedAgentLeadAndSidekick(t, app, "lead", "side", "fake")

	opts, _, _, err := app.AgentOptions(t.Context(), "side")
	if err != nil {
		t.Fatal(err)
	}
	if len(opts) == 0 || opts[0].ID != "reasoning_effort" || opts[0].Current != "xhigh" {
		t.Fatalf("options = %+v, want the side's xhigh as current", opts)
	}
}

func assertFusionOwned(t *testing.T, err error) {
	t.Helper()
	ae := apperror.As(err)
	if ae.StatusCode() != 409 || ae.Code() != "fusion_owned" {
		t.Fatalf("err = %v (%d/%s), want 409 fusion_owned", err, ae.StatusCode(), ae.Code())
	}
}

// Case 11: Annotate with a runtime, effort, upstream, or option on the
// sidekick is 409 fusion_owned and leaves neither a stored change nor a
// parked pick. A persona switch works and does not move the model. With the
// fusion deleted, a runtime pick is accepted.
func TestSidekickAnnotateRefusesFusionOwnedPicks(t *testing.T) {
	app, _ := fixture(t, okHandler)
	addFixtureModel(t, app, "m2")
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	app.deps.Fusions = fusions
	fusionPair(t, fusions, harnessSide(t, "m1"), harnessSide(t, "m1"))
	seedLeadAndSidekick(t, app, "lead", "side", "gw1", "m1")
	def, _ := aggregate.NewPersona(aggregate.DefaultPersonaID, "Default", time.Time{})
	review, _ := aggregate.NewPersona("persona_review", "Reviewer", time.Now())
	binding, err := valueobject.NewHarnessBinding("gw1", "m2")
	if err != nil {
		t.Fatal(err)
	}
	if err := review.SetDefaults(binding, enum.EffortHigh, "", nil); err != nil {
		t.Fatal(err)
	}
	app.deps.Personas = memPersonas{def.ID(): def, review.ID(): review}

	effort := enum.EffortHigh
	upstream := "pin"
	runtime := harnessBinding(t, "gw1", "m2")
	for _, a := range []Annotation{
		{Runtime: runtime},
		{Effort: &effort},
		{Upstream: &upstream},
		{AgentOptions: valueobject.ConfigSelections{{ID: "mode", Value: "build"}}},
	} {
		_, err := app.Annotate(t.Context(), "side", a)
		assertFusionOwned(t, err)
	}
	stored, err := app.deps.Convs.Info(t.Context(), "side")
	if err != nil {
		t.Fatal(err)
	}
	if stored.ProviderID != "gw1" || stored.ModelID != "m1" || stored.Effort != "" || stored.Upstream != "" {
		t.Fatalf("store = %+v, want the original binding untouched", stored)
	}
	if _, ok, err := app.deps.Convs.PendingSelection(t.Context(), "side"); err != nil || ok {
		t.Fatalf("pending = %v %v, want none parked", ok, err)
	}

	persona := "persona_review"
	if _, err := app.Annotate(t.Context(), "side", Annotation{Persona: &persona}); err != nil {
		t.Fatal(err)
	}
	after, err := app.deps.Convs.Info(t.Context(), "side")
	if err != nil {
		t.Fatal(err)
	}
	if after.PersonaID != persona {
		t.Fatalf("persona = %q, want %q", after.PersonaID, persona)
	}
	if after.ProviderID != "gw1" || after.ModelID != "m1" {
		t.Fatalf("persona switch moved the model to %s/%s", after.ProviderID, after.ModelID)
	}

	if err := fusions.Delete(t.Context(), "fusion_t"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Annotate(t.Context(), "side", Annotation{Runtime: runtime}); err != nil {
		t.Fatal(err)
	}
	picked, err := app.deps.Convs.Info(t.Context(), "side")
	if err != nil {
		t.Fatal(err)
	}
	if picked.ModelID != "m2" {
		t.Fatalf("deleted fusion pick stored model %q, want m2", picked.ModelID)
	}

	if _, err := app.Annotate(t.Context(), "missing", Annotation{Runtime: runtime}); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing room err = %v, want 404", err)
	}
}

// An agent-carrying fusion cannot lead a room on another machine: the
// annotate refuses with the coded error and the room keeps the fusion
// and runtime it had.
func TestSSHRoomAnnotateRefusesAgentFusion(t *testing.T) {
	app, _ := fixture(t, okHandler)
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	app.deps.Fusions = fusions
	fusionPair(t, fusions, harnessSide(t, "m1"), agentSide(t, "fake", "", nil))
	old, err := aggregate.NewFusion("fusion_old", "Old", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := old.SetPair(harnessSide(t, "m1"), harnessSide(t, "m1")); err != nil {
		t.Fatal(err)
	}
	fusions.m[old.ID()] = old

	conv, err := aggregate.NewConversation("c_ssh")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetEnvironment(enum.EnvironmentSSH, "ssh_1"); err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	if err := conv.SetFusion("fusion_old"); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	fusionID := "fusion_t"
	_, err = app.Annotate(t.Context(), "c_ssh", Annotation{Fusion: &fusionID})
	ae := apperror.As(err)
	if ae.StatusCode() != 400 || ae.Code() != "fusion_local_only" {
		t.Fatalf("err = %v, want 400 fusion_local_only", err)
	}
	info, err := app.deps.Convs.Info(t.Context(), "c_ssh")
	if err != nil {
		t.Fatal(err)
	}
	if info.FusionID != "fusion_old" || info.ProviderID != "gw1" || info.ModelID != "m1" || info.AgentID != "" {
		t.Fatalf("room = %+v, want fusion_old on gw1/m1 untouched", info)
	}
}

// Case 12: persistAcceptedLine judges the agent the next turn runs.
func TestPersistAcceptedLineJudgesTheFusionSidekickAgent(t *testing.T) {
	app, _, agents := agentFixtureWithRepo(t, config.NewConfig())
	other, err := aggregate.NewAgent("other", "Other", "other", nil, enum.ApprovalPolicyAutoAll)
	if err != nil {
		t.Fatal(err)
	}
	if err := agents.Save(t.Context(), &other); err != nil {
		t.Fatal(err)
	}
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	app.deps.Fusions = fusions
	fusionPair(t, fusions, agentSide(t, "fake", "", nil), agentSide(t, "other", "", nil))
	seedAgentLeadAndSidekick(t, app, "lead", "side", "fake")
	if err := agents.Delete(t.Context(), "fake"); err != nil {
		t.Fatal(err)
	}

	if _, err := app.persistAcceptedLine(t.Context(), "side", relayInput(), false, ""); err != nil {
		t.Fatalf("fusion names living agent other: %v", err)
	}

	f, err := fusions.Get(t.Context(), "fusion_t")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetPair(agentSide(t, "other", "", nil), agentSide(t, "ghost", "", nil)); err != nil {
		t.Fatal(err)
	}
	_, err = app.persistAcceptedLine(t.Context(), "side", relayInput(), false, "")
	assertAgentUnavailable(t, err)
}
