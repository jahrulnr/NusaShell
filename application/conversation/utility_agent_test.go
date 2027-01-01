package appconversation

import (
	"context"
	"sync"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// utilityAgentRuntime is the AgentRuntime slice a utility one-shot touches:
// Prompt, the mode probe RestrictMode runs, and the two cleanup calls.
type utilityAgentRuntime struct {
	dservice.AgentRuntime
	mu        sync.Mutex
	prompt    dservice.AgentPrompt
	prompts   int
	options   int
	promptErr error
	// finished is the report Prompt emits before it returns, failure included.
	finished *event.TurnEvent
	// block holds Prompt until its context ends, for the time-limit case.
	block    bool
	answer   string
	model    string
	finish   enum.FinishReason
	discards int
	deleted  []string
}

func (r *utilityAgentRuntime) Prompt(ctx context.Context, p dservice.AgentPrompt, onEvent event.TurnEventHandler, approve dservice.Approver) error {
	r.mu.Lock()
	r.prompt = p
	r.prompts++
	err := r.promptErr
	answer, model, finish, block := r.answer, r.model, r.finish, r.block
	r.mu.Unlock()
	p.Conversation.SetAgentSession("sess-utility")
	if r.finished != nil {
		onEvent(*r.finished)
	}
	if approve != nil {
		req, rerr := valueobject.NewApprovalRequest("apr_1", "call", "Run", "", enum.ToolActionExecute, []valueobject.ApprovalOption{
			{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce},
			{ID: "reject", Name: "Reject", Choice: enum.ApprovalRejectOnce},
		})
		if rerr != nil {
			return rerr
		}
		if _, rerr = approve(context.Background(), req); rerr != nil {
			return rerr
		}
	}
	if err != nil {
		return err
	}
	if block {
		<-ctx.Done()
		return ctx.Err()
	}
	if answer == "" {
		answer = "utility answer"
	}
	msg, merr := entity.NewMessage(enum.RoleAssistant, answer)
	if merr != nil {
		return merr
	}
	if finish != "" {
		msg.SetFinishReason(finish)
	}
	msg.SetAuthor(valueobject.Author{AgentID: p.Agent.ID(), ModelID: model})
	p.Conversation.Append(msg)
	return nil
}

func (r *utilityAgentRuntime) Options(context.Context, *aggregate.Agent, string, string) ([]dservice.AgentOption, dservice.OptionsState, dservice.OptionsSource, error) {
	r.mu.Lock()
	r.options++
	r.mu.Unlock()
	return []dservice.AgentOption{{
		ID: "mode", Name: "Mode", Type: "select",
		Choices: []dservice.OptionChoice{{Value: "accept-edits", Name: "Code"}, {Value: "plan", Name: "Plan"}},
	}}, dservice.OptionsReady, dservice.OptionsSourceAgentDefault, nil
}

func (r *utilityAgentRuntime) Discard(context.Context, *aggregate.Agent, string, string) {
	r.mu.Lock()
	r.discards++
	r.mu.Unlock()
}

func (r *utilityAgentRuntime) DeleteCommands(_ context.Context, convID string) {
	r.mu.Lock()
	r.deleted = append(r.deleted, convID)
	r.mu.Unlock()
}

func (r *utilityAgentRuntime) Shutdown(context.Context) error { return nil }

func (r *utilityAgentRuntime) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}

func (r *utilityAgentRuntime) snapshot() (int, int, int, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.prompts, r.options, r.discards, append([]string{}, r.deleted...)
}

// utilityAgentFixture wires a conversation app whose deps carry the agent
// repo/runtime and the telemetry sink, plus the utility role set to the
// agent — the provider path is covered by the guarantee tests.
func utilityAgentFixture(t *testing.T, rt *utilityAgentRuntime) (*ConversationApp, *fakeModelCalls, drepo.Agent) {
	t.Helper()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	agents := repoagent.New(t.TempDir(), secrets)
	agent, err := aggregate.NewAgent("util-agent", "Util Agent", "/bin/true", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := agents.Save(t.Context(), &agent); err != nil {
		t.Fatal(err)
	}
	providers := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	calls := &fakeModelCalls{}
	app := New(
		repoconversation.NewConversationRepository(t.TempDir()),
		providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{}},
		config.NewConfig(),
		nil,
		"",
		nil,
		nil,
		WithAgents(agents, agents, rt),
		WithModelCalls(calls),
		WithUtilityWorkspace(t.TempDir()),
		WithCredentials(testCredentials{}),
	)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = app.Shutdown(ctx)
	})
	return app, calls, agents
}

// utilityText runs a task served by the utility role — the commit
// message — through the runner and answers its text.
func utilityText(ctx context.Context, app *ConversationApp, convID, user string) (string, error) {
	answer, err := app.RunText(ctx, TextCall{Task: enum.TextTaskCommitMessage, ConversationID: convID, User: user})
	return answer.Text, err
}

func agentRole() UtilityRole { return UtilityRole{Agent: "util-agent", AgentModel: "util-model"} }

func TestUtilityAgentAnswersAndRecords(t *testing.T) {
	rt := &utilityAgentRuntime{model: "agent-model-1"}
	app, calls, _ := utilityAgentFixture(t, rt)
	app.UseUtility(func() UtilityRole { return agentRole() })

	got, err := utilityText(t.Context(), app, "room-1", "user text")
	if err != nil {
		t.Fatal(err)
	}
	if got != "utility answer" {
		t.Fatalf("Utility = %q", got)
	}
	prompts, options, discards, deleted := rt.snapshot()
	if prompts != 1 || options != 1 {
		t.Fatalf("prompts=%d options-probes=%d, want one each (RestrictMode pins a mode)", prompts, options)
	}
	if discards != 1 || len(deleted) != 1 {
		t.Fatalf("cleanup: discards=%d deletes=%v", discards, deleted)
	}
	if rt.prompt.Workspace == "" || rt.prompt.Instructions != prompt.SystemPrompt("commit-message") || rt.prompt.Model != "util-model" {
		t.Fatalf("prompt wiring = %+v", rt.prompt)
	}
	if mode, _ := rt.prompt.Options.Value("mode"); mode != "plan" {
		t.Fatalf("mode = %q, want the pinned plan", mode)
	}
	rows := calls.recorded()
	if len(rows) != 1 {
		t.Fatalf("model_calls rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.Runtime != enum.RuntimeAgent || row.RuntimeID != "util-agent" || row.Model != "agent-model-1" ||
		row.Purpose != enum.CallPurposeCommitMessage || row.ConversationID != "room-1" || row.Failed {
		t.Fatalf("recorded call = %+v", row)
	}
}

func TestUtilityAgentBusyIs409(t *testing.T) {
	rt := &utilityAgentRuntime{}
	app, calls, _ := utilityAgentFixture(t, rt)
	app.UseUtility(func() UtilityRole { return agentRole() })

	utilityAgentSlot.Lock()
	defer utilityAgentSlot.Unlock()
	_, err := utilityText(t.Context(), app, "room-1", "user")
	if ae := apperror.As(err); ae.StatusCode() != 409 {
		t.Fatalf("busy Utility err = %v, want 409", err)
	}
	if prompts, _, _, _ := rt.snapshot(); prompts != 0 {
		t.Fatal("a busy slot must not start a session")
	}
	if rows := calls.recorded(); len(rows) != 0 {
		t.Fatalf("busy call recorded %d rows, want 0", len(rows))
	}
}

func TestUtilityWindowAgentIsUnknown(t *testing.T) {
	rt := &utilityAgentRuntime{}
	app, _, _ := utilityAgentFixture(t, rt)
	app.UseUtility(func() UtilityRole { return agentRole() })
	window, maxOut, err := app.UtilityWindow(t.Context())
	if err != nil || window != 0 || maxOut != 0 {
		t.Fatalf("agent UtilityWindow = (%d, %d, %v), want (0, 0, nil)", window, maxOut, err)
	}
}

func TestUtilityAgentMissingIsNotAFallback(t *testing.T) {
	rt := &utilityAgentRuntime{}
	app, calls, _ := utilityAgentFixture(t, rt)
	app.UseUtility(func() UtilityRole { return UtilityRole{Agent: "gone"} })

	_, err := utilityText(t.Context(), app, "room-1", "user")
	if ae := apperror.As(err); ae.StatusCode() != 409 {
		t.Fatalf("missing agent err = %v, want a bounded 409 — never a fallback", err)
	}
	if prompts, _, _, _ := rt.snapshot(); prompts != 0 {
		t.Fatal("a missing agent must never reach Prompt")
	}
	if rows := calls.recorded(); len(rows) != 1 || !rows[0].Failed {
		t.Fatalf("the failed call should still record one failed row, got %v", rows)
	}
}

func TestUtilityAgentWithoutRuntimeIs503(t *testing.T) {
	app, _ := fixture(t, okHandler)
	app.UseUtility(func() UtilityRole { return agentRole() })
	_, err := utilityText(t.Context(), app, "room", "user")
	if ae := apperror.As(err); ae.StatusCode() != 503 {
		t.Fatalf("no agent deps err = %v, want 503", err)
	}
}

func TestUtilityAgentFailureStillRecords(t *testing.T) {
	rt := &utilityAgentRuntime{promptErr: errUtilityBoom}
	app, calls, _ := utilityAgentFixture(t, rt)
	app.UseUtility(func() UtilityRole { return agentRole() })

	_, err := utilityText(t.Context(), app, "room-9", "user")
	if err == nil {
		t.Fatal("want the prompt failure")
	}
	prompts, _, discards, deleted := rt.snapshot()
	if prompts != 1 || discards != 1 || len(deleted) != 1 {
		t.Fatalf("cleanup after failure: prompts=%d discards=%d deletes=%v", prompts, discards, deleted)
	}
	rows := calls.recorded()
	if len(rows) != 1 || !rows[0].Failed || rows[0].Purpose != enum.CallPurposeCommitMessage {
		t.Fatalf("recorded = %+v, want one failed utility row", rows)
	}
}

var errUtilityBoom = apperror.New(500, "utility boom", nil)

// seedTitleRoom stores a room past its first exchange with the default
// title, the state AutoTitle names.
func seedTitleRoom(t *testing.T, app *ConversationApp, id string) {
	t.Helper()
	ctx := t.Context()
	conv, err := aggregate.NewConversation(id)
	if err != nil {
		t.Fatal(err)
	}
	user, err := entity.NewMessage(enum.RoleUser, "how do I deploy?")
	if err != nil {
		t.Fatal(err)
	}
	reply, err := entity.NewMessage(enum.RoleAssistant, "with the deploy script")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	conv.Append(reply)
	conv.SetTitle("how do I deploy?")
	if err := app.deps.Convs.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}
	for _, m := range conv.Messages() {
		if _, err := app.deps.Convs.AppendMessage(ctx, id, m); err != nil {
			t.Fatal(err)
		}
	}
}

func roomTitle(t *testing.T, app *ConversationApp, id string) string {
	t.Helper()
	conv, err := app.deps.Convs.Load(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return conv.Title()
}

func TestAutoTitleAgentNamesTheRoom(t *testing.T) {
	rt := &utilityAgentRuntime{answer: "Deploy questions", model: "title-model"}
	app, calls, _ := utilityAgentFixture(t, rt)
	app.UseUtility(func() UtilityRole { return agentRole() })
	seedTitleRoom(t, app, "c_title")

	if err := app.AutoTitle(t.Context(), "c_title"); err != nil {
		t.Fatal(err)
	}
	if got := roomTitle(t, app, "c_title"); got != "Deploy questions" {
		t.Fatalf("title = %q, want the agent's answer", got)
	}
	rows := calls.recorded()
	if len(rows) != 1 || rows[0].Purpose != enum.CallPurposeTitle || rows[0].RuntimeID != "util-agent" || rows[0].Model != "title-model" || rows[0].ConversationID != "c_title" {
		t.Fatalf("recorded = %+v, want one title row against the room", rows)
	}
}

func TestAutoTitleAgentBusyKeepsDefault(t *testing.T) {
	rt := &utilityAgentRuntime{}
	app, calls, _ := utilityAgentFixture(t, rt)
	app.UseUtility(func() UtilityRole { return agentRole() })
	seedTitleRoom(t, app, "c_busy")

	utilityAgentSlot.Lock()
	defer utilityAgentSlot.Unlock()
	if err := app.AutoTitle(t.Context(), "c_busy"); err != nil {
		t.Fatalf("a busy utility agent must skip silently, got %v", err)
	}
	if got := roomTitle(t, app, "c_busy"); got != "how do I deploy?" {
		t.Fatalf("title = %q, want the default kept", got)
	}
	if prompts, _, _, _ := rt.snapshot(); prompts != 0 {
		t.Fatal("a busy slot must not start a session")
	}
	if rows := calls.recorded(); len(rows) != 0 {
		t.Fatalf("skipped title recorded %d rows, want 0", len(rows))
	}
}

// An agent answer cut at its output limit is the same failure the provider
// path reports: a 502 that never falls into the cannot-serve 409, and the
// recorded row is marked failed with it.
func TestUtilityAgentLengthFinishIs502(t *testing.T) {
	rt := &utilityAgentRuntime{answer: "half an answer", finish: enum.FinishReasonLength}
	app, calls, _ := utilityAgentFixture(t, rt)
	app.UseUtility(func() UtilityRole { return agentRole() })

	got, err := utilityText(t.Context(), app, "room-1", "user")
	if ae := apperror.As(err); ae.StatusCode() != 502 {
		t.Fatalf("cut Utility = %v (answer %q), want 502", err, got)
	}
	rows := calls.recorded()
	if len(rows) != 1 {
		t.Fatalf("model_calls rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if !row.Failed || row.StatusCode != 502 || row.Purpose != enum.CallPurposeCommitMessage {
		t.Fatalf("recorded call = %+v, want one failed 502 utility row", row)
	}
}

// Utility calls carry no conversation of their own: an empty convID works
// on the agent path and the recorded row keeps it empty.
func TestUtilityAgentEmptyConversationID(t *testing.T) {
	rt := &utilityAgentRuntime{}
	app, calls, _ := utilityAgentFixture(t, rt)
	app.UseUtility(func() UtilityRole { return agentRole() })

	got, err := utilityText(t.Context(), app, "", "user")
	if err != nil {
		t.Fatal(err)
	}
	if got != "utility answer" {
		t.Fatalf("Utility answer = %q", got)
	}
	rows := calls.recorded()
	if len(rows) != 1 {
		t.Fatalf("model_calls rows = %d, want 1", len(rows))
	}
	if rows[0].ConversationID != "" {
		t.Fatalf("recorded conversation id = %q, want empty", rows[0].ConversationID)
	}
}

func TestAutoTitleAgentLeavesAgentTitleAlone(t *testing.T) {
	rt := &utilityAgentRuntime{}
	app, calls, _ := utilityAgentFixture(t, rt)
	app.UseUtility(func() UtilityRole { return agentRole() })
	seedTitleRoom(t, app, "c_named")
	mine := "Owner's name"
	if _, err := app.Annotate(t.Context(), "c_named", Annotation{Title: &mine}); err != nil {
		t.Fatal(err)
	}
	if err := app.AutoTitle(t.Context(), "c_named"); err != nil {
		t.Fatal(err)
	}
	if got := roomTitle(t, app, "c_named"); got != "Owner's name" {
		t.Fatalf("title = %q, want the owner's", got)
	}
	if prompts, _, _, _ := rt.snapshot(); prompts != 0 {
		t.Fatal("a renamed room must not spend a utility call")
	}
	if rows := calls.recorded(); len(rows) != 0 {
		t.Fatalf("renamed room recorded %d rows, want 0", len(rows))
	}
}
