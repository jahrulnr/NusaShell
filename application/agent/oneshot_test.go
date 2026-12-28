package appagent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
)

// oneShotRuntime is an AgentRuntime that records the prompt it was given,
// answers the approval requests a test raises, and appends a canned reply.
type oneShotRuntime struct {
	dservice.AgentRuntime
	mu         sync.Mutex
	prompt     dservice.AgentPrompt
	prompts    int
	offered    []dservice.AgentOption
	optionsErr error
	promptErr  error
	answer     string
	parts      []entity.MessagePart
	model      string
	telemetry  *valueobject.AgentTurnTelemetry
	usage      valueobject.Usage
	cost       *float64
	session    string
	approvals  []string
	discards   [][2]string
	deleted    []string
}

func (r *oneShotRuntime) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}

func (r *oneShotRuntime) Prompt(_ context.Context, p dservice.AgentPrompt, onEvent event.TurnEventHandler, approve dservice.Approver) error {
	r.mu.Lock()
	r.prompt = p
	r.prompts++
	session := r.session
	if session == "" {
		session = "sess-one-shot"
	}
	r.mu.Unlock()
	p.Conversation.SetAgentSession(session)
	if approve != nil {
		for _, action := range []enum.ToolAction{enum.ToolActionRead, enum.ToolActionExecute} {
			req, err := valueobject.NewApprovalRequest("apr_"+action.String(), "call", action.String(), "", action, []valueobject.ApprovalOption{
				{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce},
				{ID: "reject", Name: "Reject", Choice: enum.ApprovalRejectOnce},
			})
			if err != nil {
				return err
			}
			id, err := approve(context.Background(), req)
			if err != nil {
				return err
			}
			r.mu.Lock()
			r.approvals = append(r.approvals, action.String()+":"+id)
			r.mu.Unlock()
		}
	}
	r.mu.Lock()
	promptErr, text, model := r.promptErr, r.answer, r.model
	r.mu.Unlock()
	if promptErr != nil {
		return promptErr
	}
	if text == "" {
		text = "  the answer  "
	}
	msg, err := entity.NewMessage(enum.RoleAssistant, text)
	if err != nil {
		return err
	}
	msg.SetAuthor(valueobject.Author{AgentID: p.Agent.ID(), ModelID: model})
	if r.parts != nil {
		msg.SetParts(r.parts)
	}
	p.Conversation.Append(msg)
	r.mu.Lock()
	telemetry := r.telemetry
	r.mu.Unlock()
	if onEvent != nil && telemetry != nil {
		onEvent(event.NewAgentFinishedEvent(enum.FinishReasonStop, r.usage, *telemetry, r.cost))
	}
	return nil
}

func (r *oneShotRuntime) Options(context.Context, *aggregate.Agent, string, string) ([]dservice.AgentOption, dservice.OptionsState, dservice.OptionsSource, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]dservice.AgentOption{}, r.offered...), dservice.OptionsReady, dservice.OptionsSourceAgentDefault, r.optionsErr
}

func (r *oneShotRuntime) Discard(_ context.Context, _ *aggregate.Agent, convID, sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.discards = append(r.discards, [2]string{convID, sessionID})
}

func (r *oneShotRuntime) DeleteCommands(_ context.Context, convID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deleted = append(r.deleted, convID)
}

func (r *oneShotRuntime) snapshot() (dservice.AgentPrompt, []string, [][2]string, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.prompt, append([]string{}, r.approvals...), append([][2]string{}, r.discards...), append([]string{}, r.deleted...)
}

func oneShotFixture(t *testing.T) (*oneShotRuntime, *repoagent.Repository) {
	t.Helper()
	repo := repoagent.New(t.TempDir(), nil)
	agent, err := aggregate.NewAgent("util", "Util", "/bin/true", nil, enum.ApprovalPolicyAutoAll)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.SetDefaults(valueobject.ConfigSelections{{ID: "mode", Value: "accept-edits"}, {ID: "model", Value: "fake-fast"}}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(context.Background(), &agent); err != nil {
		t.Fatal(err)
	}
	return &oneShotRuntime{
		model: "fake-smart",
		offered: []dservice.AgentOption{{
			ID: "mode", Name: "Session Mode", Type: "select", Choices: []dservice.OptionChoice{
				{Value: "accept-edits", Name: "Code"}, {Value: "Read-Only", Name: "Read only"},
			},
		}},
	}, repo
}

func TestOneShotRunsATrowlessThrowawaySession(t *testing.T) {
	rt, repo := oneShotFixture(t)
	res, err := OneShot(t.Context(), repo, rt, OneShotRequest{
		AgentID: "util", Model: "fake-explicit", RestrictMode: true,
		Workspace: "/tmp/util-ws", Instructions: "be brief", User: "name this",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.AgentID != "util" || res.Model != "fake-smart" || res.Text != "the answer" {
		t.Fatalf("result = %+v", res)
	}
	got, approvals, discards, deleted := rt.snapshot()
	if got.Instructions != "be brief" {
		t.Fatalf("instructions = %q", got.Instructions)
	}
	if len(got.Inputs) == 0 || got.Inputs[0].Content() != "name this" || got.Workspace != "/tmp/util-ws" || got.Model != "fake-explicit" {
		t.Fatalf("prompt = %+v", got)
	}
	if got.Persona != "" || got.ProjectInstructions != "" || got.Transcript != nil || len(got.MCPServers) != 0 || len(got.ExtraFolders) != 0 {
		t.Fatalf("one-shot leaked room state: %+v", got)
	}
	// Agent defaults merge under the call's picks; RestrictMode pins the
	// most restrictive offered mode over the configured accept-edits.
	mode, ok := got.Options.Value("mode")
	if !ok || mode != "Read-Only" {
		t.Fatalf("mode = %q/%v in %v, want the pinned Read-Only", mode, ok, got.Options)
	}
	if m, ok := got.Options.Value("model"); !ok || m != "fake-fast" {
		t.Fatalf("agent default model pick lost: %v", got.Options)
	}
	if len(approvals) != 2 || approvals[0] != "read:allow" || approvals[1] != "execute:reject" {
		t.Fatalf("approvals = %v; only side-effect-free actions may be allowed", approvals)
	}
	convID := got.Conversation.ID()
	if len(discards) != 1 || discards[0] != [2]string{convID, "sess-one-shot"} {
		t.Fatalf("discards = %v for %s", discards, convID)
	}
	if len(deleted) != 1 || deleted[0] != convID {
		t.Fatalf("command reports dropped = %v for %s", deleted, convID)
	}
}

// The result's model is the one the finished event reports the agent
// served with; the reply author's model stands in when it reports none
// (the fixture above answers "fake-smart" with no event).
func TestOneShotModelIsTheServedModel(t *testing.T) {
	rt, repo := oneShotFixture(t)
	rt.telemetry = &valueobject.AgentTurnTelemetry{Model: "claude-opus-5-6"}
	res, err := OneShot(t.Context(), repo, rt, OneShotRequest{AgentID: "util", User: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Model != "claude-opus-5-6" {
		t.Fatalf("model = %q, want the served claude-opus-5-6", res.Model)
	}
}

func TestOneShotKeepsAPickedMode(t *testing.T) {
	rt, repo := oneShotFixture(t)
	_, err := OneShot(t.Context(), repo, rt, OneShotRequest{
		AgentID: "util", RestrictMode: true,
		Options: valueobject.ConfigSelections{{ID: "mode", Value: "accept-edits"}},
		User:    "hi",
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _, _, _ := rt.snapshot()
	if mode, _ := got.Options.Value("mode"); mode != "accept-edits" {
		t.Fatalf("mode = %q, want the caller's pick kept", mode)
	}
}

func TestOneShotDiscardsWhenPromptFails(t *testing.T) {
	rt, repo := oneShotFixture(t)
	boom := errors.New("prompt boom")
	rt.promptErr = boom
	_, err := OneShot(t.Context(), repo, rt, OneShotRequest{AgentID: "util", User: "hi"})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want prompt failure", err)
	}
	got, _, discards, deleted := rt.snapshot()
	convID := got.Conversation.ID()
	if len(discards) != 1 || discards[0][0] != convID || len(deleted) != 1 || deleted[0] != convID {
		t.Fatalf("cleanup after failure: discards %v deleted %v for %s", discards, deleted, convID)
	}
}

func TestOneShotRejectsBlankAnswer(t *testing.T) {
	rt, repo := oneShotFixture(t)
	rt.answer = " \n\t "
	_, err := OneShot(t.Context(), repo, rt, OneShotRequest{AgentID: "util", User: "hi"})
	if apperror.As(err).StatusCode() != 502 {
		t.Fatalf("blank answer err = %v, want 502", err)
	}
}

func TestOneShotMissingAgentPropagates(t *testing.T) {
	rt, repo := oneShotFixture(t)
	_, err := OneShot(t.Context(), repo, rt, OneShotRequest{AgentID: "missing", User: "hi"})
	if err == nil || apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing agent err = %v, want the store's 404", err)
	}
	if rt.prompts != 0 {
		t.Fatal("a missing agent must never reach Prompt")
	}
}

func TestOneShotWithoutRuntimeIs503(t *testing.T) {
	_, repo := oneShotFixture(t)
	if _, err := OneShot(t.Context(), repo, nil, OneShotRequest{AgentID: "util", User: "hi"}); apperror.As(err).StatusCode() != 503 {
		t.Fatalf("nil runtime err = %v, want 503", err)
	}
}

func TestOneShotApproveRejectsNonSideEffectFree(t *testing.T) {
	for _, action := range []enum.ToolAction{enum.ToolActionEdit, enum.ToolActionDelete, enum.ToolActionMove, enum.ToolActionExecute, enum.ToolActionSwitchMode, enum.ToolActionOther} {
		req, err := valueobject.NewApprovalRequest("apr", "call", "t", "", action, []valueobject.ApprovalOption{
			{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce},
			{ID: "reject", Name: "Reject", Choice: enum.ApprovalRejectOnce},
		})
		if err != nil {
			t.Fatal(err)
		}
		id, err := oneShotApprove(t.Context(), req)
		if err != nil || id != "reject" || strings.Contains(id, "allow") {
			t.Fatalf("%s answered %q err=%v, want reject", action, id, err)
		}
	}
	for _, action := range []enum.ToolAction{enum.ToolActionRead, enum.ToolActionSearch, enum.ToolActionFetch, enum.ToolActionThink} {
		req, err := valueobject.NewApprovalRequest("apr", "call", "t", "", action, []valueobject.ApprovalOption{
			{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce},
			{ID: "reject", Name: "Reject", Choice: enum.ApprovalRejectOnce},
		})
		if err != nil {
			t.Fatal(err)
		}
		id, err := oneShotApprove(t.Context(), req)
		if err != nil || id != "allow" {
			t.Fatalf("%s answered %q err=%v, want allow", action, id, err)
		}
	}
}

// A read-only one-shot — a fusion critic's agent review — reaches Prompt with
// ReadOnly set, keeps the side's option picks for the runtime to drop, and
// answers the usage and cost the agent reported.
func TestOneShotReadOnlyCarriesUsageAndCost(t *testing.T) {
	rt, repo := oneShotFixture(t)
	usage, err := valueobject.NewUsage(10, 20, 30, 40)
	if err != nil {
		t.Fatal(err)
	}
	cost := 0.0025
	rt.usage, rt.cost, rt.telemetry = usage, &cost, &valueobject.AgentTurnTelemetry{Model: "fake-smart"}
	res, err := OneShot(t.Context(), repo, rt, OneShotRequest{
		AgentID: "util", Model: "fake-explicit", ReadOnly: true,
		Options:   valueobject.ConfigSelections{{ID: "mode", Value: "bypass"}},
		Workspace: "/tmp/critic-ws", Instructions: "you are the critic", User: "Checkpoint: plan\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Usage != usage || res.CostUSD == nil || *res.CostUSD != cost {
		t.Fatalf("result usage=%+v cost=%v, want the reported usage and cost", res.Usage, res.CostUSD)
	}
	got, _, _, _ := rt.snapshot()
	if !got.ReadOnly {
		t.Fatal("ReadOnly never reached the prompt")
	}
	if len(got.MCPServers) != 0 || got.Transcript != nil || got.Persona != "" || got.ProjectInstructions != "" || got.ContactBrief != "" {
		t.Fatalf("a read-only one-shot carried room state: %+v", got)
	}
	if mode, _ := got.Options.Value("mode"); mode != "bypass" {
		t.Fatalf("the side's option pick was rewritten before the runtime saw it: %v", got.Options)
	}
}

// An agent talks between its tool calls. What it writes after one starts a new
// paragraph, so a heading there is still a heading; text a thought merely
// interrupts stays one sentence.
func TestOneShotSeparatesTheTextAroundAToolCall(t *testing.T) {
	rt, repo := oneShotFixture(t)
	rt.answer = "Reading the plan.### [major] Wrong total"
	rt.parts = []entity.MessagePart{
		{Kind: entity.MessagePartText, Text: "Reading "},
		{Kind: entity.MessagePartReasoning, Text: "hm"},
		{Kind: entity.MessagePartText, Text: "the plan."},
		{Kind: entity.MessagePartToolCall, ToolCallID: "a"},
		{Kind: entity.MessagePartToolCall, ToolCallID: "b"},
		{Kind: entity.MessagePartText, Text: "### [major] Wrong total\n"},
	}
	res, err := OneShot(t.Context(), repo, rt, OneShotRequest{AgentID: "util", User: "review"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "Reading the plan.\n\n### [major] Wrong total"; res.Text != want {
		t.Fatalf("text = %q, want %q", res.Text, want)
	}
}
