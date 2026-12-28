package appconversation

import (
	"context"
	"encoding/json"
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
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// agentSide is an agent critic side, with the side's options carried along.
func agentCriticSide(t *testing.T) valueobject.FusionSide {
	t.Helper()
	b, err := valueobject.NewAgentBinding("util-agent", "critic-model")
	if err != nil {
		t.Fatal(err)
	}
	side, err := valueobject.NewFusionSide(b, "", valueobject.ConfigSelections{{ID: "mode", Value: "bypass"}})
	if err != nil {
		t.Fatal(err)
	}
	return side
}

// providerCriticSide is a provider-model critic side.
func providerCriticSide(t *testing.T) valueobject.FusionSide {
	t.Helper()
	b, err := valueobject.NewHarnessBinding("gw1", "m1")
	if err != nil {
		t.Fatal(err)
	}
	side, err := valueobject.NewFusionSide(b, enum.EffortHigh, nil)
	if err != nil {
		t.Fatal(err)
	}
	return side
}

// saveLead stores a lead room whose workspace is a fresh folder; the review
// reads in that folder.
func saveLead(t *testing.T, app *ConversationApp, id string, dir string) *aggregate.Conversation {
	t.Helper()
	conv, err := aggregate.NewConversation(id)
	if err != nil {
		t.Fatal(err)
	}
	if dir != "" {
		conv.SetWorkspace(dir)
	}
	if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	return conv
}

// An agent critic runs one read-only one-shot: the runtime sees ReadOnly, the
// side's picks, the critic prompt and the checkpoint message naming the
// lead's working folder, and the call records one critic row against the lead.
func TestCritiqueAgentRunsAReadOnlyOneShot(t *testing.T) {
	rt := &utilityAgentRuntime{answer: "No findings.", model: "agent-model-1"}
	app, calls, _ := utilityAgentFixture(t, rt)
	dir := t.TempDir()
	saveLead(t, app, "lead", dir)

	res, err := app.Critique(t.Context(), CritiqueRequest{
		LeadConversationID: "lead", Side: agentCriticSide(t), Checkpoint: "plan", Message: "check the plan",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res != "No findings." {
		t.Fatalf("review = %q", res)
	}
	p := rt.prompt
	if !p.ReadOnly {
		t.Fatal("the agent critic did not run read-only")
	}
	if p.Instructions != prompt.SystemPrompt("fusion-critic") {
		t.Fatal("the critic one-shot did not carry the fusion-critic prompt")
	}
	wantUser := "Checkpoint: plan\nWorking folder: " + dir + "\n\ncheck the plan"
	if len(p.Inputs) != 1 || p.Inputs[0].Content() != wantUser {
		t.Fatalf("user message = %q, want %q", p.Inputs[0].Content(), wantUser)
	}
	if p.Workspace != dir || p.Model != "critic-model" {
		t.Fatalf("workspace=%q model=%q", p.Workspace, p.Model)
	}
	if mode, _ := p.Options.Value("mode"); mode != "bypass" {
		t.Fatalf("the side's options never reached the runtime: %v", p.Options)
	}
	if len(p.MCPServers) != 0 || p.Transcript != nil {
		t.Fatalf("the critic one-shot carried room state: %+v", p)
	}
	rows := calls.recorded()
	if len(rows) != 1 {
		t.Fatalf("model_calls rows = %d, want one critic row", len(rows))
	}
	row := rows[0]
	if row.Purpose != enum.CallPurposeCritic || row.ConversationID != "lead" || row.Runtime != enum.RuntimeAgent ||
		row.RuntimeID != "util-agent" || row.Failed {
		t.Fatalf("row = %+v, want a critic row of the lead's room", row)
	}
}

// An agent critic on a thread that runs over SSH is refused 409 before any
// session opens: agents run only on this computer.
func TestCritiqueAgentRefusesAnSSHLead(t *testing.T) {
	rt := &utilityAgentRuntime{answer: "never"}
	app, calls, _ := utilityAgentFixture(t, rt)
	conv := saveLead(t, app, "lead", "")
	if err := conv.SetEnvironment(enum.EnvironmentSSH, "target_1"); err != nil {
		t.Fatal(err)
	}
	if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	_, err := app.Critique(t.Context(), CritiqueRequest{
		LeadConversationID: "lead", Side: agentCriticSide(t), Checkpoint: "plan", Message: "check",
	})
	ae := apperror.As(err)
	if ae.StatusCode() != 409 || !strings.Contains(ae.Error(), "the critic is an agent, and agents run on this computer only") {
		t.Fatalf("err = %v, want the 409 SSH refusal", err)
	}
	if rt.prompts != 0 {
		t.Fatalf("prompts = %d, want no session opened", rt.prompts)
	}
	if rows := calls.recorded(); len(rows) != 0 {
		t.Fatalf("rows = %+v, want none", rows)
	}
}

// A provider-model critic runs through the job use case: the review answers
// the provider's reply and records its leg under purpose critic with the
// lead's id.
func TestCritiqueProviderRunsThroughTheJob(t *testing.T) {
	var roomHits, utilHits atomic.Int32
	app, calls := guaranteeFixture(t, &roomHits, &utilHits)
	saveLead(t, app, "lead", t.TempDir())

	res, err := app.Critique(t.Context(), CritiqueRequest{
		LeadConversationID: "lead", Side: providerCriticSide(t), Checkpoint: "result", Message: "review the diff",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res != "pong" {
		t.Fatalf("review = %q, want the provider's answer", res)
	}
	if roomHits.Load() != 1 || utilHits.Load() != 0 {
		t.Fatalf("provider hits: room %d, utility %d — the critic calls the side's own provider", roomHits.Load(), utilHits.Load())
	}
	rows := calls.recorded()
	if len(rows) != 1 || rows[0].Purpose != enum.CallPurposeCritic || rows[0].ConversationID != "lead" ||
		rows[0].Runtime != enum.RuntimeHarness || rows[0].RuntimeID != "gw1" {
		t.Fatalf("rows = %+v, want one critic leg of the lead", rows)
	}
}

// footerFusions is the fusion store read path the context meter and the
// critic offering use.
type footerFusions struct{ f *aggregate.Fusion }

func (s *footerFusions) List(context.Context) ([]*aggregate.Fusion, error) { return nil, nil }
func (s *footerFusions) Get(_ context.Context, id string) (*aggregate.Fusion, error) {
	if s.f == nil || s.f.ID() != id {
		return nil, apperror.NewNotFoundError("fusion "+id, nil)
	}
	return s.f, nil
}
func (s *footerFusions) Save(context.Context, *aggregate.Fusion, time.Time) error { return nil }
func (s *footerFusions) Delete(context.Context, string) error                     { return nil }

// footerTool is a schema-only tool the context meter counts.
type footerTool struct{ schema valueobject.ToolSchema }

func (t footerTool) Schema() valueobject.ToolSchema { return t.schema }
func (t footerTool) Execute(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
	return dservice.ToolResult{}, nil
}

// The context meter counts the same tools a turn sends: a lead whose fusion
// has a critic counts the critic tool, and the same room without the critic
// counts one tool less.
func TestContextFooterCountsTheCriticToolOnlyWithACritic(t *testing.T) {
	prov, err := aggregate.NewProvider("gw1", "stub", "http://x", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetCredential(valueobject.NewAPIKeyCredential("sk"))
	m, _ := entity.NewModel("m1")
	m.SetContextWindow(200_000)
	prov.SetModels([]entity.Model{m})
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	providers := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	conv, err := aggregate.NewConversation("lead")
	if err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	if err := conv.SetFusion("fusion_pair"); err != nil {
		t.Fatal(err)
	}
	if err := convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	f, err := aggregate.NewFusion("fusion_pair", "Pair", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	leadBinding, _ := valueobject.NewHarnessBinding("gw1", "m1")
	leadSide, _ := valueobject.NewFusionSide(leadBinding, "", nil)
	sideBinding, _ := valueobject.NewAgentBinding("codex", "gpt-x")
	sideSide, _ := valueobject.NewFusionSide(sideBinding, "", nil)
	if err := f.SetPair(leadSide, sideSide); err != nil {
		t.Fatal(err)
	}
	criticBinding, _ := valueobject.NewHarnessBinding("gw1", "m2")
	criticSide, _ := valueobject.NewFusionSide(criticBinding, "high", nil)

	tools := map[string]dservice.Tool{}
	for _, name := range []string{"read_file", dservice.ToolSidekick, dservice.ToolSidekickWait, dservice.ToolSidekickStop, dservice.ToolSidekickAnswer, dservice.ToolCritic} {
		schema, err := valueobject.NewToolSchema(name, name, json.RawMessage(`{"type":"object"}`), true, enum.ToolPermissionAgent)
		if err != nil {
			t.Fatal(err)
		}
		tools[name] = footerTool{schema: schema}
	}
	fusions := &footerFusions{f: f}
	app := New(convs, providers, map[enum.Environment]appjob.EnvironmentDriver{
		enum.EnvironmentLocal: appjob.EnvironmentBundle{Tools: tools},
	}, config.NewConfig(), nil, "", nil, nil, WithCredentials(testCredentials{}), WithFusions(fusions))

	without, err := app.ContextFooterStats(t.Context(), "lead", "", "")
	if err != nil {
		t.Fatal(err)
	}
	f.SetCritic(criticSide)
	with, err := app.ContextFooterStats(t.Context(), "lead", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if with.Estimate <= without.Estimate {
		t.Fatalf("estimate without critic = %d, with critic = %d — the critic tool was not counted", without.Estimate, with.Estimate)
	}
}
