package job

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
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
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	appserviceagent "github.com/jahrulnr/nusashell/infrastructure/service/agent"
)

// The sidekick settlement's report pointer is read from the store on every
// turn exit, so a handoff turn that breaks off names the same reply the
// lead's wait reads — the partial text it managed to write, never an empty
// pointer that lets the completion deliver the run a second time.

// sidekickHandoff is the lead's first brief, as the fusion writes it.
func sidekickHandoff() *valueobject.Handoff {
	h := valueobject.NewHandoff(enum.HandoffFirst, "c_lead", "lead", "Lead thread")
	return &h
}

// sidekickAgentDeps wires a real ACP runtime against the scripted fake agent
// binary, plus the conversation/provider repos and local environment a Send
// needs. promptLog, when set, is the file the agent appends its prompt
// arrivals to — exported to the agent through an env reference, the way a
// configured credential reaches it.
func sidekickAgentDeps(t *testing.T, promptLog string) Deps {
	t.Helper()
	d := hydrationDeps(t, nil)
	localWorkspace(t, &d)
	a, err := aggregate.NewAgent("fake", "Fake", liveFake(t), nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if promptLog != "" {
		t.Setenv("NS_TEST_SIDEKICK_PROMPT_LOG", promptLog)
		if err := a.SetEnv(map[string]string{"FAKE_ACP_PROMPT_LOG": "env:NS_TEST_SIDEKICK_PROMPT_LOG"}); err != nil {
			t.Fatal(err)
		}
	}
	agents := repoagent.New(t.TempDir(), nil)
	if err := agents.Save(t.Context(), &a); err != nil {
		t.Fatal(err)
	}
	rt := appserviceagent.New(appserviceagent.Options{ClientName: "nusashell-sidekick", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	d.Agents = agents
	d.AgentRuntime = rt
	return d
}

// sendSidekick opens a fresh sidekick room on convID and runs one handoff
// turn through the real Send job, exactly as the fusion's first brief does.
func sendSidekick(t *testing.T, d Deps, surface *factSurface, convID, agent, message string) *Send {
	t.Helper()
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(),
		Message: message,
		Opts: SendOptions{Agent: agent,
			Workspace: t.TempDir(),
			Handoff:   sidekickHandoff(),
			Origin:    valueobject.TurnOrigin{Kind: enum.TurnOriginConversation}, Marks: valueobject.RoomMarks{SidekickOf: "c_lead"}}}
	j.Result = make(chan error, 1)
	j.Bind(convID, nil)
	return j
}

// storedClosing finds the last assistant line with closing text in the
// room's stored history and its global sequence — the pair the fact must
// name.
func storedClosing(t *testing.T, d Deps, convID string) (entity.Message, int) {
	t.Helper()
	hist, err := d.Convs.LoadAt(t.Context(), convID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(hist) - 1; i >= 0; i-- {
		if hist[i].Role() == enum.RoleAssistant && hist[i].Closing() != "" {
			return hist[i], i
		}
	}
	t.Fatalf("stored history of %s holds no assistant closing", convID)
	return entity.Message{}, -1
}

// wantSidekickReport asserts the published fact marked this turn as the
// handoff's and named the stored reply — id and sequence together.
func wantSidekickReport(t *testing.T, surface *factSurface, convID string, d Deps) {
	t.Helper()
	fact := surface.last(t)
	if fact.HandoffTurnID == "" {
		t.Fatal("the handoff turn published no HandoffTurnID")
	}
	msg, seq := storedClosing(t, d, convID)
	if fact.HandoffReportID != msg.ID() {
		t.Fatalf("HandoffReportID = %q, want the stored report %q", fact.HandoffReportID, msg.ID())
	}
	if fact.HandoffReportSeq == nil || *fact.HandoffReportSeq != seq {
		t.Fatalf("HandoffReportSeq = %v, want %d — the report's global seq", fact.HandoffReportSeq, seq)
	}
}

// A handoff turn whose agent wrote partial text and then failed upstream
// reports that partial: the same reply the lead's wait returned.
func TestSidekickReportAgentUpstreamFailureKeepsPartialReport(t *testing.T) {
	d := sidekickAgentDeps(t, "")
	surface := &factSurface{turnID: "t_fail"}
	d.TurnSurface = surface
	j := sendSidekick(t, d, surface, "c_side", "fake", "run the fail-after-text-test scenario")
	if err := j.Execute(t.Context()); err == nil {
		t.Fatal("a turn whose agent failed upstream succeeded")
	}
	wantSidekickReport(t, surface, "c_side", d)
}

// A handoff turn the owner stops mid-answer reports the partial reply the
// agent had already streamed — persisted before the deferred read runs.
func TestSidekickReportAgentOwnerStopKeepsPartialReport(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "prompts.jsonl")
	d := sidekickAgentDeps(t, logPath)
	surface := &factSurface{turnID: "t_stop"}
	d.TurnSurface = surface
	j := sendSidekick(t, d, surface, "c_side", "fake", "do the steer-hold work")
	done := make(chan error, 1)
	go func() { done <- j.Execute(t.Context()) }()
	waitPromptLog(t, logPath)
	// The agent chunks "working " before it waits on the cancel — give the
	// chunk a beat to reach the room, then stop the turn like the owner.
	time.Sleep(200 * time.Millisecond)
	j.Interrupt()
	if err := <-done; err == nil {
		t.Fatal("an owner-stopped turn succeeded")
	}
	wantSidekickReport(t, surface, "c_side", d)
}

// A handoff turn that fails before the agent writes anything reports no
// written report — the fact keeps the turn mark but names no reply, so the
// completion is the only delivery and it says so.
func TestSidekickReportAgentFailureBeforeTextNamesNoReport(t *testing.T) {
	d := sidekickAgentDeps(t, "")
	surface := &factSurface{turnID: "t_silent"}
	d.TurnSurface = surface
	j := sendSidekick(t, d, surface, "c_side", "fake", "run the prompt-fails scenario")
	if err := j.Execute(t.Context()); err == nil {
		t.Fatal("a turn whose agent failed before any text succeeded")
	}
	fact := surface.last(t)
	if fact.HandoffTurnID == "" {
		t.Fatal("the handoff turn published no HandoffTurnID")
	}
	if fact.HandoffReportSeq != nil || fact.HandoffReportID != "" {
		t.Fatalf("report = seq %v id %q; a turn that wrote nothing must name no report", fact.HandoffReportSeq, fact.HandoffReportID)
	}
}

// localWorkspace gives the deps' local environment a real workspace store,
// so a send may bind Opts.Workspace the way production does.
func localWorkspace(t *testing.T, d *Deps) {
	t.Helper()
	bundle, ok := d.Environments[enum.EnvironmentLocal].(EnvironmentBundle)
	if !ok {
		t.Fatal("local environment is not a bundle")
	}
	if bundle.WorkspaceStore == nil {
		bundle.WorkspaceStore = repoworkspace.NewLocal()
		d.Environments[enum.EnvironmentLocal] = bundle
	}
}

// streamFailSvc streams one delta — the reply the owner watched arrive —
// then fails the call the way an upstream death mid-body does. The journal
// turns the watched text into the room's interrupted partial.
type streamFailSvc struct {
	text string
	err  error
}

func (s *streamFailSvc) Send(_ context.Context, _ *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, onEvent event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	if onEvent != nil {
		onEvent(event.NewDeltaEvent(s.text))
	}
	return tr, s.err
}

// silentFailSvc fails before anything client-visible — no delta, no append.
type silentFailSvc struct{ err error }

func (s *silentFailSvc) Send(context.Context, *aggregate.Conversation, *aggregate.Provider, string, string, entity.Model, event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	return tr, s.err
}

func swapTextService(t *testing.T, d *Deps, svc dservice.TextModelService) {
	t.Helper()
	bundle, ok := d.Environments[enum.EnvironmentLocal].(EnvironmentBundle)
	if !ok {
		t.Fatal("local environment is not a bundle")
	}
	bundle.Services[enum.StyleCompletion] = svc
}

// A model sidekick whose turn streamed text then failed upstream reports
// the journaled partial — the same store read the wait performs.
func TestSidekickReportModelUpstreamFailureKeepsPartialReport(t *testing.T) {
	svc := &streamFailSvc{text: "partial model report", err: apperror.New(502, "upstream died", errors.New("boom"))}
	d := hydrationDeps(t, svc)
	localWorkspace(t, &d)
	surface := &factSurface{turnID: "t_model_fail"}
	d.TurnSurface = surface
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), Message: "do the work",
		ProviderID: "gw1", ModelID: "m1",
		Opts: SendOptions{Workspace: t.TempDir(),
			Handoff: sidekickHandoff(),
			Origin:  valueobject.TurnOrigin{Kind: enum.TurnOriginConversation}, Marks: valueobject.RoomMarks{SidekickOf: "c_lead"}}}
	j.Result = make(chan error, 1)
	j.Bind("c_side", nil)
	if err := j.Execute(t.Context()); err == nil {
		t.Fatal("a turn whose model failed upstream succeeded")
	}
	wantSidekickReport(t, surface, "c_side", d)
}

// The continuation case the bug lived on: a resume of the same handoff that
// writes nothing still names the partial reply the wait already returned —
// the report belongs to the handoff, not to this turn's own boundary.
func TestSidekickReportResumeNamesTheHandoffsPartial(t *testing.T) {
	svc := &streamFailSvc{text: "partial model report", err: apperror.New(502, "upstream died", errors.New("boom"))}
	d := hydrationDeps(t, svc)
	localWorkspace(t, &d)
	surface := &factSurface{turnID: "t_send"}
	d.TurnSurface = surface
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), Message: "do the work",
		ProviderID: "gw1", ModelID: "m1",
		Opts: SendOptions{Workspace: t.TempDir(),
			Handoff: sidekickHandoff(),
			Origin:  valueobject.TurnOrigin{Kind: enum.TurnOriginConversation}, Marks: valueobject.RoomMarks{SidekickOf: "c_lead"}}}
	j.Result = make(chan error, 1)
	j.Bind("c_side", nil)
	if err := j.Execute(t.Context()); err == nil {
		t.Fatal("the failing send succeeded")
	}
	partial, partialSeq := storedClosing(t, d, "c_side")

	// The resume runs the same room with a service that fails before any
	// text: the continuation writes nothing, and the fact must still name
	// the handoff's partial — not an empty pointer.
	swapTextService(t, &d, &silentFailSvc{err: apperror.New(502, "upstream died again", errors.New("boom"))})
	surface2 := &factSurface{turnID: "t_resume"}
	d.TurnSurface = surface2
	r := &Resume{Deps: d, Ctx: t.Context(), ProviderID: "gw1", ModelID: "m1"}
	r.Result = make(chan error, 1)
	r.Bind("c_side", nil)
	if err := r.Execute(t.Context()); err == nil {
		t.Fatal("a resume whose model failed before any text succeeded")
	}
	fact := surface2.last(t)
	if fact.HandoffTurnID == "" {
		t.Fatal("the resume published no HandoffTurnID")
	}
	if fact.HandoffReportID != partial.ID() {
		t.Fatalf("HandoffReportID = %q, want the handoff's partial %q", fact.HandoffReportID, partial.ID())
	}
	if fact.HandoffReportSeq == nil || *fact.HandoffReportSeq != partialSeq {
		t.Fatalf("HandoffReportSeq = %v, want %d — the partial's global seq", fact.HandoffReportSeq, partialSeq)
	}
}

// A resume that writes its own closing names that one — the report pointer
// follows the latest handoff's last closing reply, whoever wrote it.
func TestSidekickReportResumeWithOwnReportNamesIt(t *testing.T) {
	svc := &streamFailSvc{text: "partial model report", err: apperror.New(502, "upstream died", errors.New("boom"))}
	d := hydrationDeps(t, svc)
	localWorkspace(t, &d)
	surface := &factSurface{turnID: "t_send"}
	d.TurnSurface = surface
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), Message: "do the work",
		ProviderID: "gw1", ModelID: "m1",
		Opts: SendOptions{Workspace: t.TempDir(),
			Handoff: sidekickHandoff(),
			Origin:  valueobject.TurnOrigin{Kind: enum.TurnOriginConversation}, Marks: valueobject.RoomMarks{SidekickOf: "c_lead"}}}
	j.Result = make(chan error, 1)
	j.Bind("c_side", nil)
	if err := j.Execute(t.Context()); err == nil {
		t.Fatal("the failing send succeeded")
	}

	swapTextService(t, &d, doneSvc{})
	surface2 := &factSurface{turnID: "t_resume"}
	d.TurnSurface = surface2
	r := &Resume{Deps: d, Ctx: t.Context(), ProviderID: "gw1", ModelID: "m1"}
	r.Result = make(chan error, 1)
	r.Bind("c_side", nil)
	if err := r.Execute(t.Context()); err != nil {
		t.Fatalf("the resume failed: %v", err)
	}
	wantSidekickReport(t, surface2, "c_side", d)
}

// waitPromptLog blocks until the fake agent logged a prompt arrival — the
// deterministic signal that the turn's text is on the wire.
func waitPromptLog(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		raw, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(raw), `"event":"prompt"`) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the agent never saw the prompt")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
