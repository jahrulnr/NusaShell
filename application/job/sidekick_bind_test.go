package job

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
)

func addProviderModel(t *testing.T, d Deps, id string) {
	t.Helper()
	prov, err := d.Providers.Load(t.Context(), "gw1")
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
	if err := d.Providers.Save(t.Context(), prov); err != nil {
		t.Fatal(err)
	}
}

func providerSideModel(t *testing.T, model string, effort enum.Effort) valueobject.FusionSide {
	t.Helper()
	b, err := valueobject.NewHarnessBinding("gw1", model)
	if err != nil {
		t.Fatal(err)
	}
	s, err := valueobject.NewFusionSide(b, effort, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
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

func seedLead(t *testing.T, d Deps, leadID string) {
	t.Helper()
	lead := seedRoom(t, d.Convs, leadID, "plan")
	if err := lead.SetFusion("fusion_t"); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), lead); err != nil {
		t.Fatal(err)
	}
}

func seedProviderSidekick(t *testing.T, d Deps, leadID, sideID, model string) *aggregate.Conversation {
	t.Helper()
	seedLead(t, d, leadID)
	side := seedRoom(t, d.Convs, sideID, "do it")
	side.SetProviderID("gw1")
	side.SetModelID(model)
	if err := side.SetSideOf(enum.RoomSidekick, leadID); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), side); err != nil {
		t.Fatal(err)
	}
	return side
}

func seedAgentSidekick(t *testing.T, d Deps, leadID, sideID, agent, model, session string) *aggregate.Conversation {
	t.Helper()
	seedLead(t, d, leadID)
	side := seedRoom(t, d.Convs, sideID, "do it")
	if err := side.BindAgent(agent); err != nil {
		t.Fatal(err)
	}
	if model != "" {
		side.SetModelID(model)
	}
	if session != "" {
		side.SetAgentSession(session)
	}
	if err := side.SetSideOf(enum.RoomSidekick, leadID); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), side); err != nil {
		t.Fatal(err)
	}
	return side
}

func saveAgents(t *testing.T, d *Deps, ids ...string) *bindSpy {
	t.Helper()
	agents := repoagent.New(t.TempDir(), nil)
	for _, id := range ids {
		a, err := aggregate.NewAgent(id, id, id, nil, enum.ApprovalPolicyAsk)
		if err != nil {
			t.Fatal(err)
		}
		if err := agents.Save(t.Context(), &a); err != nil {
			t.Fatal(err)
		}
	}
	spy := &bindSpy{}
	d.Agents = agents
	d.AgentRuntime = spy
	return spy
}

// bindSpy records the agent, model, and options each prompt ran with, and
// the sessions the room asked to retire.
type bindSpy struct {
	dservice.AgentRuntime
	mu      sync.Mutex
	agents  []string
	models  []string
	picks   []valueobject.ConfigSelections
	retired []string
}

func (s *bindSpy) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}

func (s *bindSpy) Prompt(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, _ dservice.Approver) error {
	s.mu.Lock()
	s.agents = append(s.agents, p.Agent.ID())
	s.models = append(s.models, p.Model)
	s.picks = append(s.picks, p.Options)
	s.mu.Unlock()
	p.Conversation.SetAgentSession("sess-" + p.Agent.ID())
	m, err := entity.NewMessage(enum.RoleAssistant, "agent reply")
	if err != nil {
		return err
	}
	m.SetFinishReason(enum.FinishReasonStop)
	p.Conversation.Append(m)
	return nil
}

func (s *bindSpy) Steer(context.Context, string, valueobject.UserInput, *entity.Message, string, func()) bool {
	return false
}

func (s *bindSpy) Discard(_ context.Context, agent *aggregate.Agent, _, sessionID string) {
	s.mu.Lock()
	s.retired = append(s.retired, agent.ID()+"/"+sessionID)
	s.mu.Unlock()
}

func (s *bindSpy) retiredSessions(t *testing.T, want int) []string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		got := append([]string{}, s.retired...)
		s.mu.Unlock()
		if len(got) >= want || time.Now().After(deadline) {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func sendNamed(t *testing.T, d Deps, convID, providerID, modelID string, opts SendOptions) error {
	t.Helper()
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), ProviderID: providerID, ModelID: modelID, Message: "hi", Opts: opts}
	j.Result = make(chan error, 1)
	j.Bind(convID, nil)
	if err := j.Execute(t.Context()); err != nil {
		return err
	}
	return <-j.Result
}

func editRoom(t *testing.T, d Deps, convID, msgID, providerID, modelID string) error {
	t.Helper()
	j := &Edit{Deps: d, Ctx: t.Context(), MsgID: msgID, Input: valueobject.UserInput{Text: "edited"}, ProviderID: providerID, ModelID: modelID}
	j.Result = make(chan error, 1)
	j.Bind(convID, nil)
	if err := j.Execute(t.Context()); err != nil {
		return err
	}
	return <-j.Result
}

func resumeRoom(t *testing.T, d Deps, convID, providerID, modelID string) error {
	t.Helper()
	j := &Resume{Deps: d, Ctx: t.Context(), ProviderID: providerID, ModelID: modelID}
	j.Result = make(chan error, 1)
	j.Bind(convID, nil)
	if err := j.Execute(t.Context()); err != nil {
		return err
	}
	return <-j.Result
}

// Case 1: a provider sidekick stored on model A, whose fusion sidekick was
// edited to model B, runs B even when the send still names A, and the stored
// room reads B afterwards. History is kept.
func TestSidekickSendRunsTheEditedFusionModel(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	addProviderModel(t, d, "m2")
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	f := fusionWith(t, fusions, providerSide(t, enum.EffortLow), providerSideModel(t, "m1", enum.Effort("")))
	seedProviderSidekick(t, d, "lead", "room", "m1")

	if err := f.SetPair(providerSide(t, enum.EffortLow), providerSideModel(t, "m2", enum.Effort(""))); err != nil {
		t.Fatal(err)
	}

	before, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	kept := before.Messages()[0].Content()

	if err := sendInRoom(t, d, "room", SendOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(spy.models) != 1 || spy.models[0] != "m2" {
		t.Fatalf("models = %v, want the edited sidekick model m2 (the send still named m1)", spy.models)
	}
	info, err := d.Convs.Info(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if info.ProviderID != "gw1" || info.ModelID != "m2" {
		t.Fatalf("stored room = %s/%s, want gw1/m2", info.ProviderID, info.ModelID)
	}
	after, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Messages()) < 2 || after.Messages()[0].Content() != kept {
		t.Fatalf("history = %+v, want the original line kept", after.Messages())
	}
}

// Case 2: an agent sidekick stored on A with a session, whose fusion sidekick
// was edited to agent B model grok with reasoning_effort=xhigh, runs B.
func TestSidekickSendRunsTheEditedFusionAgent(t *testing.T) {
	d := hydrationDeps(t, &selectionSpy{})
	spy := saveAgents(t, &d, "agent-a", "agent-b")
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	f := fusionWith(t, fusions, providerSide(t, enum.EffortLow), agentSide(t, "agent-a", "old", nil))
	seedAgentSidekick(t, d, "lead", "room", "agent-a", "old", "sess-a")

	if err := f.SetPair(providerSide(t, enum.EffortLow), agentSide(t, "agent-b", "grok", valueobject.ConfigSelections{{ID: "reasoning_effort", Value: "xhigh"}})); err != nil {
		t.Fatal(err)
	}
	if err := sendNamed(t, d, "room", "", "", SendOptions{Agent: "agent-a"}); err != nil {
		t.Fatal(err)
	}
	if len(spy.agents) != 1 || spy.agents[0] != "agent-b" {
		t.Fatalf("agents = %v, want agent-b", spy.agents)
	}
	if spy.models[0] != "grok" {
		t.Fatalf("model = %q, want grok", spy.models[0])
	}
	if v, _ := spy.picks[0].Value("reasoning_effort"); v != "xhigh" {
		t.Fatalf("options = %v, want reasoning_effort=xhigh", spy.picks[0])
	}
	got := spy.retiredSessions(t, 1)
	if len(got) != 1 || got[0] != "agent-a/sess-a" {
		t.Fatalf("retired = %v, want agent-a's session", got)
	}
}

// Case 3: agent to provider, and provider to agent.
func TestSidekickSendSwitchesRuntimeKind(t *testing.T) {
	t.Run("agent to provider", func(t *testing.T) {
		spy := &selectionSpy{}
		d := hydrationDeps(t, spy)
		addProviderModel(t, d, "m2")
		saveAgents(t, &d, "agent-a")
		fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
		d.Fusions = fusions
		f := fusionWith(t, fusions, providerSide(t, enum.EffortLow), agentSide(t, "agent-a", "", nil))
		seedAgentSidekick(t, d, "lead", "room", "agent-a", "", "sess-a")
		if err := f.SetPair(providerSide(t, enum.EffortLow), providerSideModel(t, "m2", enum.Effort(""))); err != nil {
			t.Fatal(err)
		}
		if err := sendNamed(t, d, "room", "", "", SendOptions{Agent: "agent-a"}); err != nil {
			t.Fatal(err)
		}
		if len(spy.models) != 1 || spy.models[0] != "m2" {
			t.Fatalf("models = %v, want m2", spy.models)
		}
		info, err := d.Convs.Info(t.Context(), "room")
		if err != nil {
			t.Fatal(err)
		}
		if info.AgentID != "" || info.ProviderID != "gw1" || info.ModelID != "m2" {
			t.Fatalf("stored = %+v, want provider gw1/m2", info)
		}
	})
	t.Run("provider to agent", func(t *testing.T) {
		d := hydrationDeps(t, &selectionSpy{})
		spy := saveAgents(t, &d, "agent-b")
		fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
		d.Fusions = fusions
		f := fusionWith(t, fusions, providerSide(t, enum.EffortLow), providerSideModel(t, "m1", enum.Effort("")))
		seedProviderSidekick(t, d, "lead", "room", "m1")
		if err := f.SetPair(providerSide(t, enum.EffortLow), agentSide(t, "agent-b", "grok", nil)); err != nil {
			t.Fatal(err)
		}
		if err := sendInRoom(t, d, "room", SendOptions{}); err != nil {
			t.Fatal(err)
		}
		if len(spy.agents) != 1 || spy.agents[0] != "agent-b" || spy.models[0] != "grok" {
			t.Fatalf("prompt = %v %v, want agent-b grok", spy.agents, spy.models)
		}
		info, err := d.Convs.Info(t.Context(), "room")
		if err != nil {
			t.Fatal(err)
		}
		if info.AgentID != "agent-b" || info.ModelID != "grok" {
			t.Fatalf("stored = %+v, want agent-b/grok", info)
		}
	})
}

// Case 4: same agent, model x edited to empty: the turn asks for no model.
func TestSidekickSendClearsAnEmptiedAgentModel(t *testing.T) {
	d := hydrationDeps(t, &selectionSpy{})
	spy := saveAgents(t, &d, "agent-a")
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	f := fusionWith(t, fusions, providerSide(t, enum.EffortLow), agentSide(t, "agent-a", "x", nil))
	seedAgentSidekick(t, d, "lead", "room", "agent-a", "x", "sess-a")
	if err := f.SetPair(providerSide(t, enum.EffortLow), agentSide(t, "agent-a", "", nil)); err != nil {
		t.Fatal(err)
	}
	if err := sendNamed(t, d, "room", "", "x", SendOptions{Agent: "agent-a"}); err != nil {
		t.Fatal(err)
	}
	if len(spy.models) != 1 || spy.models[0] != "" {
		t.Fatalf("model = %v, want no model", spy.models)
	}
	info, err := d.Convs.Info(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if info.ModelID != "" {
		t.Fatalf("stored model = %q, want empty", info.ModelID)
	}
}

// Case 5: fusion deleted: the turn runs the room's own binding and honors
// the caller's picks.
func TestDeletedFusionLetsTheSidekickHonorCallerPicks(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	addProviderModel(t, d, "m2")
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	fusionWith(t, fusions, providerSide(t, enum.EffortLow), providerSideModel(t, "m1", enum.Effort("")))
	seedProviderSidekick(t, d, "lead", "room", "m1")
	if err := fusions.Delete(t.Context(), "fusion_t"); err != nil {
		t.Fatal(err)
	}
	if err := sendNamed(t, d, "room", "gw1", "m2", SendOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(spy.models) != 1 || spy.models[0] != "m2" {
		t.Fatalf("models = %v, want the caller's m2", spy.models)
	}
}

// Case 6: a lead room whose fusion's lead binding was edited still runs its
// stored binding.
func TestLeadKeepsItsStoredBindingAfterAFusionEdit(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	addProviderModel(t, d, "m2")
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	f := fusionWith(t, fusions, providerSideModel(t, "m1", enum.EffortLow), providerSide(t, enum.Effort("")))
	conv := seedRoom(t, d.Convs, "room", "hi")
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	if err := conv.SetFusion("fusion_t"); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if err := f.SetPair(providerSideModel(t, "m2", enum.EffortLow), providerSide(t, enum.Effort(""))); err != nil {
		t.Fatal(err)
	}
	if err := sendInRoom(t, d, "room", SendOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(spy.models) != 1 || spy.models[0] != "m1" {
		t.Fatalf("models = %v, want the lead's stored m1", spy.models)
	}
}

// Case 7: Resume and Edit after a fusion edit run B.
func TestSidekickEditAndResumeRunTheEditedFusionModel(t *testing.T) {
	for _, kind := range []string{"edit", "resume"} {
		t.Run(kind, func(t *testing.T) {
			spy := &selectionSpy{}
			d := hydrationDeps(t, spy)
			addProviderModel(t, d, "m2")
			fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
			d.Fusions = fusions
			f := fusionWith(t, fusions, providerSide(t, enum.EffortLow), providerSideModel(t, "m1", enum.Effort("")))
			side := seedProviderSidekick(t, d, "lead", "room", "m1")
			if err := f.SetPair(providerSide(t, enum.EffortLow), providerSideModel(t, "m2", enum.Effort(""))); err != nil {
				t.Fatal(err)
			}
			var err error
			switch kind {
			case "edit":
				err = editRoom(t, d, "room", side.Messages()[0].ID(), "gw1", "m1")
			case "resume":
				err = resumeRoom(t, d, "room", "gw1", "m1")
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(spy.models) != 1 || spy.models[0] != "m2" {
				t.Fatalf("%s models = %v, want m2", kind, spy.models)
			}
		})
	}
}

// Case 8: an agent sidekick send that carries an effort pick runs; it is not a 400.
func TestAgentSidekickSendIgnoresAnEffortPick(t *testing.T) {
	d := hydrationDeps(t, &selectionSpy{})
	spy := saveAgents(t, &d, "agent-a")
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	fusionWith(t, fusions, providerSide(t, enum.EffortLow), agentSide(t, "agent-a", "", nil))
	seedAgentSidekick(t, d, "lead", "room", "agent-a", "", "")
	err := sendNamed(t, d, "room", "", "", SendOptions{Agent: "agent-a", Effort: enum.EffortHigh})
	if err != nil {
		if apperror.As(err).StatusCode() == 400 {
			t.Fatalf("effort pick refused: %v", err)
		}
		t.Fatal(err)
	}
	if len(spy.agents) != 1 || spy.agents[0] != "agent-a" {
		t.Fatalf("agents = %v, want the turn to run", spy.agents)
	}
}
