package job

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

// memFusions is the fusion store the turns read, held in memory.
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

// fusionWith makes a fusion over the two sides, stored in fusions.
func fusionWith(t *testing.T, fusions *memFusions, lead, sidekick valueobject.FusionSide) *aggregate.Fusion {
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

// providerSide is the model the hydration deps serve (gw1 / m1) as a side.
func providerSide(t *testing.T, effort enum.Effort) valueobject.FusionSide {
	t.Helper()
	b, _ := valueobject.NewHarnessBinding("gw1", "m1")
	s, err := valueobject.NewFusionSide(b, effort, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// sendInRoom runs one user turn on convID with the provider model m1.
func sendInRoom(t *testing.T, d Deps, convID string, opts SendOptions) error {
	t.Helper()
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), ProviderID: "gw1", ModelID: "m1", Message: "hi", Opts: opts}
	j.Result = make(chan error, 1)
	j.Bind(convID, nil)
	if err := j.Execute(t.Context()); err != nil {
		return err
	}
	return <-j.Result
}

// A lead room runs its fusion's lead side: the side's effort, not the room's.
func TestFusionLeadRunsItsSideEffortAndIgnoresTheRoomsEffort(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	d.Fusions = &memFusions{m: map[string]*aggregate.Fusion{}}
	fusionWith(t, d.Fusions.(*memFusions), providerSide(t, enum.EffortLow), providerSide(t, enum.Effort("")))
	conv := seedRoom(t, d.Convs, "room", "hi")
	if err := conv.SetFusion("fusion_t"); err != nil {
		t.Fatal(err)
	}
	conv.SetEffort(enum.EffortHigh)
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if err := sendInRoom(t, d, "room", SendOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(spy.efforts) != 1 || spy.efforts[0] != enum.EffortLow {
		t.Fatalf("efforts = %v, want the lead side's low (the room's high is ignored)", spy.efforts)
	}
}

// A sidekick room runs the sidekick side of the fusion its lead leads.
func TestSidekickRoomRunsTheSidekickSide(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	d.Fusions = &memFusions{m: map[string]*aggregate.Fusion{}}
	fusionWith(t, d.Fusions.(*memFusions), providerSide(t, enum.EffortLow), providerSide(t, enum.EffortMax))
	lead := seedRoom(t, d.Convs, "lead", "plan")
	if err := lead.SetFusion("fusion_t"); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), lead); err != nil {
		t.Fatal(err)
	}
	side := seedRoom(t, d.Convs, "room", "do it")
	if err := side.SetSidekickOf("lead"); err != nil {
		t.Fatal(err)
	}
	side.SetEffort(enum.EffortMinimal)
	if err := d.Convs.Save(t.Context(), side); err != nil {
		t.Fatal(err)
	}
	if err := sendInRoom(t, d, "room", SendOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(spy.efforts) != 1 || spy.efforts[0] != enum.EffortMax {
		t.Fatalf("sidekick efforts = %v, want the sidekick side's max", spy.efforts)
	}
}

// An edit to the fusion reaches the next turn; the rooms are not rewritten.
func TestFusionEditReachesTheNextTurnWithoutTouchingTheRoom(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	f := fusionWith(t, fusions, providerSide(t, enum.EffortLow), providerSide(t, enum.Effort("")))
	conv := seedRoom(t, d.Convs, "room", "hi")
	if err := conv.SetFusion("fusion_t"); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	before, err := d.Convs.Info(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if err := sendInRoom(t, d, "room", SendOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := f.SetPair(providerSide(t, enum.EffortHigh), providerSide(t, enum.Effort(""))); err != nil {
		t.Fatal(err)
	}
	if err := sendInRoom(t, d, "room", SendOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(spy.efforts) != 2 || spy.efforts[0] != enum.EffortLow || spy.efforts[1] != enum.EffortHigh {
		t.Fatalf("efforts = %v, want low then the edited high", spy.efforts)
	}
	after, err := d.Convs.Info(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if after.FusionID != before.FusionID || after.Effort != before.Effort {
		t.Fatalf("the room was rewritten by the edit: before %+v after %+v", before, after)
	}
}

// A deleted fusion leaves its room running its own picks again.
func TestDeletedFusionReturnsTheRoomToItsOwnPicks(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	detachedAt := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	resets := &sidekickResetSpy{info: drepo.ConversationInfo{ID: "side", SidekickDetachedAt: detachedAt}}
	d.Sidekicks = resets
	fusionWith(t, fusions, providerSide(t, enum.EffortLow), providerSide(t, enum.Effort("")))
	conv := seedRoom(t, d.Convs, "room", "hi")
	if err := conv.SetFusion("fusion_t"); err != nil {
		t.Fatal(err)
	}
	conv.SetEffort(enum.EffortHigh)
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if err := fusions.Delete(t.Context(), "fusion_t"); err != nil {
		t.Fatal(err)
	}
	if err := sendInRoom(t, d, "room", SendOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(spy.efforts) != 1 || spy.efforts[0] != enum.EffortHigh {
		t.Fatalf("efforts = %v, want the room's high once the fusion is gone", spy.efforts)
	}
	if len(resets.leads) != 1 || resets.leads[0] != "room" {
		t.Fatalf("deleted fusion sidekick detaches = %v, want the room once", resets.leads)
	}
	reloaded, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	retained := reloaded.RetainedSidekick()
	if reloaded.FusionID() != "" || retained.ID() != "side" || !retained.ExpiresAt().Equal(valueobject.SidekickRetentionDeadline(detachedAt)) {
		t.Fatalf("reloaded fusion=%q retained=%+v, want fusion cleared and pointer persisted", reloaded.FusionID(), retained)
	}
}

// sidekickResetSpy records the leads whose sidekicks a fusion change detached.
type sidekickResetSpy struct {
	leads []string
	info  drepo.ConversationInfo
	err   error
}

func (s *sidekickResetSpy) ResetSidekick(_ context.Context, leadID string) error {
	s.leads = append(s.leads, leadID)
	return s.err
}

func (s *sidekickResetSpy) DetachSidekick(_ context.Context, leadID string) (drepo.ConversationInfo, error) {
	s.leads = append(s.leads, leadID)
	return s.info, s.err
}

// A parked fusion change ends the sidekick the old fusion opened; re-picking
// the same fusion keeps its context.

func TestParkedFusionChangeSurvivesPreModelFailure(t *testing.T) {
	spy := &selectionSpy{fail: errors.New("upstream exploded")}
	d := hydrationDeps(t, spy)
	conv := seedRoom(t, d.Convs, "room", "hi")
	if err := conv.SetFusion("fusion_old"); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	d.Sidekicks = &sidekickResetSpy{info: drepo.ConversationInfo{
		ID:                 "side-old",
		SidekickOf:         "room",
		SidekickDetachedAt: time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC),
	}}
	next := "fusion_new"
	if err := d.Convs.SavePendingSelection(t.Context(), "room", drepo.PendingSelection{Fusion: &next}); err != nil {
		t.Fatal(err)
	}

	err := send(t, d, spy, SendOptions{})
	if err == nil || !strings.Contains(err.Error(), "upstream exploded") {
		t.Fatalf("send err=%v, want the pre-save model failure", err)
	}
	reloaded, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.FusionID() != next {
		t.Fatalf("parked fusion = %q, want durable %q", reloaded.FusionID(), next)
	}
	retained := reloaded.RetainedSidekick()
	if retained.ID() != "side-old" || retained.ExpiresAt().IsZero() {
		t.Fatalf("retained pointer after failed turn = %+v", retained)
	}
	got, ok, err := d.Convs.PendingSelection(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatalf("consumed selection still parked: %+v", got)
	}
}

func TestPendingFusionChangeResetsOnlyAChangedFusionSidekick(t *testing.T) {
	for _, tc := range []struct {
		name   string
		before string
		next   string
		resets int
	}{
		{name: "changed", before: "fusion_old", next: "fusion_new", resets: 1},
		{name: "removed", before: "fusion_old", next: "", resets: 1},
		{name: "same", before: "fusion_same", next: "fusion_same", resets: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conv := seedRoom(t, repoconversation.NewConversationRepository(t.TempDir()), "lead", "hi")
			if err := conv.SetFusion(tc.before); err != nil {
				t.Fatal(err)
			}
			detachedAt := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
			reset := &sidekickResetSpy{info: drepo.ConversationInfo{ID: "side", SidekickDetachedAt: detachedAt}}
			next := tc.next
			err := ApplyPendingSelection(t.Context(), Deps{Credentials: testCredentials{}, Sidekicks: reset}, conv, drepo.PendingSelection{Fusion: &next}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(reset.leads) != tc.resets {
				t.Fatalf("resets = %v, want %d", reset.leads, tc.resets)
			}
			if tc.resets == 1 && reset.leads[0] != "lead" {
				t.Fatalf("reset lead = %q", reset.leads[0])
			}
			retained := conv.RetainedSidekick()
			if tc.resets == 0 {
				if !retained.IsZero() {
					t.Fatalf("same-fusion retained pointer = %+v, want none", retained)
				}
			} else if retained.ID() != "side" || !retained.ExpiresAt().Equal(valueobject.SidekickRetentionDeadline(detachedAt)) {
				t.Fatalf("retained pointer = %+v, want side through the detach deadline", retained)
			}
		})
	}
}

// Without the lifecycle dependency the pick fails rather than silently keeping
// a sidekick of the old fusion.
func TestPendingFusionChangeRequiresSidekickLifecycle(t *testing.T) {
	conv := seedRoom(t, repoconversation.NewConversationRepository(t.TempDir()), "lead", "hi")
	if err := conv.SetFusion("fusion_old"); err != nil {
		t.Fatal(err)
	}
	next := "fusion_new"
	err := ApplyPendingSelection(t.Context(), Deps{Credentials: testCredentials{}}, conv, drepo.PendingSelection{Fusion: &next}, nil)
	if err == nil || !strings.Contains(err.Error(), "old sidekick") {
		t.Fatalf("err = %v, want the reset failure", err)
	}
}

// optionsSpy records the session options each agent prompt is given.
type optionsSpy struct {
	dservice.AgentRuntime
	mu      sync.Mutex
	picks   []valueobject.ConfigSelections
	prompts []dservice.AgentPrompt
}

func (s *optionsSpy) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}

func (s *optionsSpy) Prompt(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, _ dservice.Approver) error {
	s.mu.Lock()
	s.picks = append(s.picks, p.Options)
	captured := p
	captured.ExtraFolders = append([]string(nil), p.ExtraFolders...)
	captured.RoomFolders = append([]string(nil), p.RoomFolders...)
	s.prompts = append(s.prompts, captured)
	s.mu.Unlock()
	m, err := entity.NewMessage(enum.RoleAssistant, "agent reply")
	if err != nil {
		return err
	}
	m.SetFinishReason(enum.FinishReasonStop)
	p.Conversation.Append(m)
	return nil
}

func (s *optionsSpy) Steer(context.Context, string, valueobject.UserInput, *entity.Message, func()) bool {
	return false
}

// agentFusionSetup registers an agent whose defaults are ask and low effort,
// and a runtime that records the options each prompt receives.
func agentFusionSetup(t *testing.T, d *Deps) *optionsSpy {
	t.Helper()
	agentDef, err := aggregate.NewAgent("claude", "Claude", "claude", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := agentDef.SetDefaults(valueobject.ConfigSelections{{ID: "mode", Value: "ask"}, {ID: "effort", Value: "low"}}); err != nil {
		t.Fatal(err)
	}
	agents := repoagent.New(t.TempDir(), nil)
	if err := agents.Save(t.Context(), &agentDef); err != nil {
		t.Fatal(err)
	}
	spy := &optionsSpy{}
	d.Agents = agents
	d.AgentRuntime = spy
	return spy
}

// An agent lead runs its side's options over the agent's defaults; the room's
// own picks are not applied.
func TestAgentLeadRunsItsSideOptionsOverAgentDefaults(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	runtime := agentFusionSetup(t, &d)
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	agentRuntime, _ := valueobject.NewAgentBinding("claude", "")
	lead, err := valueobject.NewFusionSide(agentRuntime, "", valueobject.ConfigSelections{{ID: "mode", Value: "plan"}})
	if err != nil {
		t.Fatal(err)
	}
	fusionWith(t, fusions, lead, providerSide(t, enum.Effort("")))
	conv := seedRoom(t, d.Convs, "room", "hi")
	if err := conv.BindAgent("claude"); err != nil {
		t.Fatal(err)
	}
	if err := conv.SetAgentOption("mode", "bypassPermissions"); err != nil {
		t.Fatal(err)
	}
	if err := conv.SetFusion("fusion_t"); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if err := sendAgent(t, d, "room"); err != nil {
		t.Fatal(err)
	}
	got := runtime.picks
	if len(got) != 1 {
		t.Fatalf("prompts = %d", len(got))
	}
	if v, _ := got[0].Value("mode"); v != "plan" {
		t.Fatalf("mode = %q, want the side's plan (the room's bypassPermissions is not applied)", v)
	}
	if v, _ := got[0].Value("effort"); v != "low" {
		t.Fatalf("effort = %q, want the agent default kept", v)
	}
}

// A sidekick room runs its fusion's sidekick side as a lead runs its own: the
// side's options over the agent's defaults, and the room's own picks not applied.
func TestSidekickRunsItsFusionsSideOptionsOverAgentDefaults(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	runtime := agentFusionSetup(t, &d)
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	agentRuntime, _ := valueobject.NewAgentBinding("claude", "")
	sidekick, err := valueobject.NewFusionSide(agentRuntime, "", valueobject.ConfigSelections{{ID: "mode", Value: "bypassPermissions"}})
	if err != nil {
		t.Fatal(err)
	}
	fusionWith(t, fusions, providerSide(t, enum.EffortLow), sidekick)
	lead := seedRoom(t, d.Convs, "lead", "plan")
	if err := lead.SetFusion("fusion_t"); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), lead); err != nil {
		t.Fatal(err)
	}
	side := seedRoom(t, d.Convs, "room", "do it")
	if err := side.BindAgent("claude"); err != nil {
		t.Fatal(err)
	}
	if err := side.SetAgentOption("mode", "plan"); err != nil {
		t.Fatal(err)
	}
	if err := side.SetAgentOption("effort", "high"); err != nil {
		t.Fatal(err)
	}
	if err := side.SetSidekickOf("lead"); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), side); err != nil {
		t.Fatal(err)
	}
	if err := sendAgent(t, d, "room"); err != nil {
		t.Fatal(err)
	}
	got := runtime.picks
	if len(got) != 1 {
		t.Fatalf("prompts = %d", len(got))
	}
	if v, _ := got[0].Value("mode"); v != "bypassPermissions" {
		t.Fatalf("mode = %q, want the sidekick side's bypassPermissions (the room's plan is not applied)", v)
	}
	if v, _ := got[0].Value("effort"); v != "low" {
		t.Fatalf("effort = %q, want the agent default kept (the room's high is not applied)", v)
	}
}

// sendAgent runs one user turn on an agent room.
func sendAgent(t *testing.T, d Deps, convID string) error {
	t.Helper()
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), Message: "hi", Opts: SendOptions{Agent: "claude"}}
	j.Result = make(chan error, 1)
	j.Bind(convID, nil)
	if err := j.Execute(t.Context()); err != nil {
		return err
	}
	return <-j.Result
}

// sendFresh runs the first send a room gets — convID does not exist yet —
// with whatever provider pick the caller staged ("" = none).
func sendFresh(t *testing.T, d Deps, convID, providerID, modelID string, opts SendOptions) error {
	t.Helper()
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), ProviderID: providerID, ModelID: modelID, Message: "hi", Opts: opts}
	j.Result = make(chan error, 1)
	j.Bind(convID, nil)
	if err := j.Execute(t.Context()); err != nil {
		return err
	}
	return <-j.Result
}

// A fresh room's first send resolves its fusion: the lead's runtime becomes
// the room's, the fusion id is what the room stores, the lead side's effort
// runs the turn, and no sidekick room appears — pairing is the lead's tool
// call, not the send's.
func TestFreshSendBindsTheFusionLeadRuntime(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	fusionWith(t, fusions, providerSide(t, enum.EffortLow), providerSide(t, enum.Effort("")))
	if err := sendFresh(t, d, "room", "", "", SendOptions{Fusion: "fusion_t"}); err != nil {
		t.Fatal(err)
	}
	info, err := d.Convs.Info(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if info.FusionID != "fusion_t" || info.ProviderID != "gw1" || info.ModelID != "m1" {
		t.Fatalf("room = %+v, want fusion_t on gw1/m1", info)
	}
	if len(spy.efforts) != 1 || spy.efforts[0] != enum.EffortLow {
		t.Fatalf("efforts = %v, want the lead side's low on the first turn", spy.efforts)
	}
	rooms, err := d.Convs.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 1 || rooms[0].SidekickOf != "" {
		t.Fatalf("rooms = %+v, want the one lead room and no sidekick", rooms)
	}
}

// The fusion's own definition wins over a stale runtime pick in the same
// payload: the room binds the lead's gw1/m1, not the gone provider.
func TestFreshSendFusionWinsOverStaleRuntimePick(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	fusionWith(t, fusions, providerSide(t, enum.EffortLow), providerSide(t, enum.Effort("")))
	if err := sendFresh(t, d, "room", "gone", "gone", SendOptions{Fusion: "fusion_t"}); err != nil {
		t.Fatal(err)
	}
	info, err := d.Convs.Info(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if info.FusionID != "fusion_t" || info.ProviderID != "gw1" || info.ModelID != "m1" {
		t.Fatalf("room = %+v, want the fusion lead's gw1/m1", info)
	}
}

// A fusion that no longer exists is no fusion: the send falls back to the
// explicit runtime pick and stores no dangling fusion id.
func TestFreshSendMissingFusionFallsBackToTheRuntimePick(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	d.Fusions = &memFusions{m: map[string]*aggregate.Fusion{}}
	if err := sendFresh(t, d, "room", "gw1", "m1", SendOptions{Fusion: "fusion_t"}); err != nil {
		t.Fatal(err)
	}
	info, err := d.Convs.Info(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if info.FusionID != "" || info.ProviderID != "gw1" || info.ModelID != "m1" {
		t.Fatalf("room = %+v, want no fusion on gw1/m1", info)
	}
}

// Missing fusion and no runtime pick leaves nothing to run on: the send
// fails as a client error and no room is saved.
func TestFreshSendMissingFusionWithoutRuntimeIsRefused(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	d.Fusions = &memFusions{m: map[string]*aggregate.Fusion{}}
	err := sendFresh(t, d, "room", "", "", SendOptions{Fusion: "fusion_t"})
	if err == nil {
		t.Fatal("the send should fail without a runtime")
	}
	if code := apperror.As(err).StatusCode(); code < 400 || code >= 500 {
		t.Fatalf("status = %d, want a client error", code)
	}
	if _, err := d.Convs.Info(t.Context(), "room"); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("Info err = %v, want no room saved", err)
	}
}

// The agent branch of the same resolution: a fresh send whose fusion leads
// with an agent binds that agent — a stale explicit agent pick in the same
// payload does not re-bind the room afterwards — and the turn runs the
// lead side's session options.
func TestFreshSendBindsAnAgentFusionLead(t *testing.T) {
	d := hydrationDeps(t, &selectionSpy{})
	runtime := agentFusionSetup(t, &d)
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	agentRuntime, _ := valueobject.NewAgentBinding("claude", "")
	lead, err := valueobject.NewFusionSide(agentRuntime, "", valueobject.ConfigSelections{{ID: "mode", Value: "plan"}})
	if err != nil {
		t.Fatal(err)
	}
	fusionWith(t, fusions, lead, providerSide(t, enum.Effort("")))
	if err := sendFresh(t, d, "room", "", "", SendOptions{Fusion: "fusion_t", Agent: "gone"}); err != nil {
		t.Fatal(err)
	}
	info, err := d.Convs.Info(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if info.FusionID != "fusion_t" || info.AgentID != "claude" {
		t.Fatalf("room = %+v, want fusion_t on agent claude (the stale pick lost)", info)
	}
	got := runtime.picks
	if len(got) != 1 {
		t.Fatalf("prompts = %d", len(got))
	}
	if v, _ := got[0].Value("mode"); v != "plan" {
		t.Fatalf("mode = %q, want the lead side's plan", v)
	}
}

// A pre-created room that never bound — the resident/watch rooms Ensure
// saves before their first event — resolves its fusion on the first send
// when an internal caller opts in: the lead's runtime and the fusion id
// persist with the turn's ordinary save.
func TestPrecreatedUnboundRoomResolvesFusionOnFirstBinding(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	fusionWith(t, fusions, providerSide(t, enum.EffortLow), providerSide(t, enum.Effort("")))
	seedRoom(t, d.Convs, "room", "hi")
	if err := sendFresh(t, d, "room", "", "", SendOptions{Fusion: "fusion_t", FusionFirstBinding: true}); err != nil {
		t.Fatal(err)
	}
	info, err := d.Convs.Info(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if info.FusionID != "fusion_t" || info.ProviderID != "gw1" || info.ModelID != "m1" {
		t.Fatalf("room = %+v, want fusion_t on gw1/m1", info)
	}
	if len(spy.efforts) != 1 || spy.efforts[0] != enum.EffortLow {
		t.Fatalf("efforts = %v, want the lead side's low", spy.efforts)
	}
}

// Without the internal opt-in the same send is an ordinary client error:
// a public fusionId stays a new-room pick, and the stored room keeps no
// fusion.
func TestPrecreatedUnboundRoomKeepsFusionUnresolvedWithoutOptIn(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	fusionWith(t, fusions, providerSide(t, enum.EffortLow), providerSide(t, enum.Effort("")))
	seedRoom(t, d.Convs, "room", "hi")
	err := sendFresh(t, d, "room", "", "", SendOptions{Fusion: "fusion_t"})
	if err == nil {
		t.Fatal("the send should fail without a runtime")
	}
	if code := apperror.As(err).StatusCode(); code < 400 || code >= 500 {
		t.Fatalf("status = %d, want a client error", code)
	}
	info, err := d.Convs.Info(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if info.FusionID != "" || info.ProviderID != "" || info.ModelID != "" {
		t.Fatalf("room = %+v, want still unbound with no fusion", info)
	}
}

// A room that already runs keeps its binding even when an internal caller
// marks the send FusionFirstBinding: the job re-checks the loaded room, so
// the fusion id never lands on a bound room.
func TestBoundRoomIgnoresFusionFirstBinding(t *testing.T) {
	spy := &selectionSpy{}
	d := hydrationDeps(t, spy)
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	fusionWith(t, fusions, providerSide(t, enum.EffortLow), providerSide(t, enum.Effort("")))
	conv := seedRoom(t, d.Convs, "room", "hi")
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if err := sendFresh(t, d, "room", "", "", SendOptions{Fusion: "fusion_t", FusionFirstBinding: true}); err != nil {
		t.Fatal(err)
	}
	info, err := d.Convs.Info(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if info.FusionID != "" || info.ProviderID != "gw1" || info.ModelID != "m1" {
		t.Fatalf("room = %+v, want still gw1/m1 with no fusion", info)
	}
}

// A pre-created room whose first binding is an agent-led fusion hands the
// in-memory fusion id to the MCP server picker: storage still shows the
// room unbound when servers are chosen — the binding's save lands with the
// turn — while the turn itself already leads the fusion.
func TestPrecreatedAgentFusionFirstBindingHandsFusionToMCPServers(t *testing.T) {
	d := hydrationDeps(t, &selectionSpy{})
	agentFusionSetup(t, &d)
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	agentRuntime, _ := valueobject.NewAgentBinding("claude", "")
	lead, err := valueobject.NewFusionSide(agentRuntime, "", valueobject.ConfigSelections{{ID: "mode", Value: "plan"}})
	if err != nil {
		t.Fatal(err)
	}
	fusionWith(t, fusions, lead, providerSide(t, enum.Effort("")))
	seedRoom(t, d.Convs, "room", "hi")

	var gotFusionID, storedAtCall string
	d.MCPServers = func(ctx context.Context, convID, fusionID string) ([]dservice.MCPServer, func()) {
		gotFusionID = fusionID
		if info, err := d.Convs.Info(ctx, convID); err == nil {
			storedAtCall = info.FusionID
		}
		return nil, nil
	}
	if err := sendFresh(t, d, "room", "", "", SendOptions{Fusion: "fusion_t", FusionFirstBinding: true}); err != nil {
		t.Fatal(err)
	}
	if gotFusionID != "fusion_t" {
		t.Fatalf("MCPServers fusionID = %q, want the in-memory fusion_t", gotFusionID)
	}
	if storedAtCall != "" {
		t.Fatalf("stored FusionID at server pick = %q, want the room still unbound", storedAtCall)
	}
	info, err := d.Convs.Info(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if info.FusionID != "fusion_t" || info.AgentID != "claude" {
		t.Fatalf("room = %+v, want fusion_t on agent claude", info)
	}
}

func agentLeadFusionSetup(t *testing.T, leadModel string) (Deps, *bindSpy) {
	t.Helper()
	d := hydrationDeps(t, &selectionSpy{})
	spy := saveAgents(t, &d, "claude", "cursor")
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	fusionWith(t, fusions, agentSide(t, "claude", leadModel, nil), agentSide(t, "cursor", "grok-4.7", nil))
	return d, spy
}

func assertAgentFusionLeadRoom(t *testing.T, d Deps, spy *bindSpy, convID, wantModel string) {
	t.Helper()
	info, err := d.Convs.Info(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	if info.AgentID != "claude" {
		t.Fatalf("stored AgentID = %q, want claude", info.AgentID)
	}
	if info.ProviderID != "" {
		t.Fatalf("stored ProviderID = %q, want empty", info.ProviderID)
	}
	if info.ModelID != wantModel {
		t.Fatalf("stored ModelID = %q, want %q", info.ModelID, wantModel)
	}
	for i, m := range spy.models {
		if m != wantModel {
			t.Errorf("turn %d ran model %q, want %q", i+1, m, wantModel)
		}
	}
}

// A fresh agent-led fusion keeps the lead model on the first and second turn,
// however the room starts.
func TestFreshAgentFusionLeadKeepsModelAcrossOrigins(t *testing.T) {
	disp := valueobject.NewAutomationDispatch("au_1", "nightly")
	automationWorkspace := t.TempDir()
	bd := valueobject.NewBoardDispatch("tk_1", "#1", "brief", "p_1", valueobject.BoardActor{})
	rel := valueobject.Relay{ID: "c_lead"}
	for name, opts := range map[string]SendOptions{
		"web":          {Fusion: "fusion_t", Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}},
		"automation":   {Fusion: "fusion_t", Dispatch: &disp, AutomationWorkspace: automationWorkspace, Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation}},
		"board":        {Fusion: "fusion_t", Dispatch: &bd, Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginBoard}},
		"conversation": {Fusion: "fusion_t", Relay: &rel, Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginConversation}},
	} {
		t.Run(name, func(t *testing.T) {
			d, spy := agentLeadFusionSetup(t, "sonnet")
			bundle := d.Environments[enum.EnvironmentLocal].(EnvironmentBundle)
			bundle.WorkspaceStore = repoworkspace.NewLocal()
			d.Environments[enum.EnvironmentLocal] = bundle
			convID := "room-" + name
			if err := sendFresh(t, d, convID, "", "", opts); err != nil {
				t.Fatal(err)
			}
			if err := sendAgent(t, d, convID); err != nil {
				t.Fatal(err)
			}
			assertAgentFusionLeadRoom(t, d, spy, convID, "sonnet")
		})
	}
}

// A fresh agent-led fusion whose lead names no model keeps the room empty.
func TestFreshAgentFusionLeadWithNoModel(t *testing.T) {
	d, spy := agentLeadFusionSetup(t, "")
	if err := sendFresh(t, d, "room", "", "", SendOptions{Fusion: "fusion_t"}); err != nil {
		t.Fatal(err)
	}
	assertAgentFusionLeadRoom(t, d, spy, "room", "")
}

// Bracketed member ids pass through verbatim on bind and on every turn.
func TestFreshAgentFusionLeadKeepsBracketModelIDVerbatim(t *testing.T) {
	const want = "grok-4.7[effort=high]"
	d, spy := agentLeadFusionSetup(t, want)
	if err := sendFresh(t, d, "room", "", "", SendOptions{Fusion: "fusion_t"}); err != nil {
		t.Fatal(err)
	}
	if err := sendAgent(t, d, "room"); err != nil {
		t.Fatal(err)
	}
	assertAgentFusionLeadRoom(t, d, spy, "room", want)
}

// An agent room without a fusion keeps an explicit first-send model on later turns.
func TestFreshAgentRoomWithoutFusionKeepsExplicitModel(t *testing.T) {
	d := hydrationDeps(t, &selectionSpy{})
	spy := saveAgents(t, &d, "claude")
	d.Fusions = &memFusions{m: map[string]*aggregate.Fusion{}}
	if err := sendFresh(t, d, "room", "", "opus", SendOptions{Agent: "claude"}); err != nil {
		t.Fatal(err)
	}
	if err := sendAgent(t, d, "room"); err != nil {
		t.Fatal(err)
	}
	assertAgentFusionLeadRoom(t, d, spy, "room", "opus")
}

type boomAgentRuntime struct {
	dservice.AgentRuntime
}

func (boomAgentRuntime) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}

func (boomAgentRuntime) Prompt(context.Context, dservice.AgentPrompt, event.TurnEventHandler, dservice.Approver) error {
	return errors.New("transient upstream failure")
}

func (boomAgentRuntime) Steer(context.Context, string, valueobject.UserInput, *entity.Message, func()) bool {
	return false
}

// A failed first turn after a fresh bind still leaves the fusion lead model stored.
func TestFreshAgentFusionLeadKeepsModelWhenFirstTurnFails(t *testing.T) {
	d, _ := agentLeadFusionSetup(t, "sonnet")
	d.AgentRuntime = boomAgentRuntime{}
	if err := sendFresh(t, d, "room", "", "", SendOptions{Fusion: "fusion_t"}); err == nil {
		t.Fatal("want the runtime error")
	}
	info, err := d.Convs.Info(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if info.ModelID != "sonnet" {
		t.Fatalf("stored ModelID = %q, want sonnet after the failed turn", info.ModelID)
	}
}

// A refused fusion lead model stays today's path: visible refusal, empty store.
func TestFreshAgentFusionLeadRefusedModelUnchanged(t *testing.T) {
	rt := &refuseThenRun{}
	d := hydrationDeps(t, &selectionSpy{})
	saveAgents(t, &d, "claude")
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	d.Fusions = fusions
	fusionWith(t, fusions, agentSide(t, "claude", "grok-4.7-high", nil), providerSide(t, enum.Effort("")))
	d.AgentRuntime = rt

	err := sendFresh(t, d, "room", "", "", SendOptions{Fusion: "fusion_t", Agent: "claude"})
	if apperror.As(err).StatusCode() != 400 {
		t.Fatalf("send = %v, want the model refusal", err)
	}
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if conv.ModelID() == "grok-4.7-high" {
		t.Fatal("the refused model was stored")
	}
	seen := false
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleAssistant && strings.Contains(m.Content(), "grok-4.7-high") {
			seen = true
		}
	}
	if !seen {
		t.Fatal("want an assistant line naming the refused model")
	}
}

type failSaveConvs struct {
	drepo.Conversation
	err error
}

func (c failSaveConvs) Save(context.Context, *aggregate.Conversation) error { return c.err }

// When the detach committed but the lead write does not, reconciliation says
// so distinctly instead of presenting a clean retryable no-op.
func TestDeletedFusionReconcileReportsDetachThenLeadSaveFailure(t *testing.T) {
	base := repoconversation.NewConversationRepository(t.TempDir())
	conv := seedRoom(t, base, "lead", "hi")
	if err := conv.SetFusion("fusion_gone"); err != nil {
		t.Fatal(err)
	}
	if err := base.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	detachedAt := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	sidekicks := &sidekickResetSpy{info: drepo.ConversationInfo{ID: "side", SidekickDetachedAt: detachedAt}}
	d := Deps{
		Credentials: testCredentials{},
		Convs:       failSaveConvs{Conversation: base, err: errors.New("sqlite locked")},
		Fusions:     &memFusions{m: map[string]*aggregate.Fusion{}},
		Sidekicks:   sidekicks,
	}
	err := d.reconcileDeletedFusion(t.Context(), conv)
	if err == nil || !strings.Contains(err.Error(), "old sidekick detached but the lead state could not be saved") {
		t.Fatalf("reconcile err=%v, want distinct partial mutation", err)
	}
	if len(sidekicks.leads) != 1 || sidekicks.leads[0] != "lead" {
		t.Fatalf("detaches = %v, want lead once before the failed save", sidekicks.leads)
	}
}
