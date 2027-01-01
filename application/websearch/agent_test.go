package appwebsearch

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"

	"github.com/jahrulnr/nusashell/application/setting"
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
	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
)

type discardRecord struct {
	conversationID, sessionID string
}

type searchRuntime struct {
	dservice.AgentRuntime
	mu             sync.Mutex
	prompt         dservice.AgentPrompt
	promptCalls    int
	optionsCalls   int
	offered        []dservice.AgentOption
	optionsErr     error
	promptErr      error
	answer         string
	model          string
	session        string
	discards       []discardRecord
	commandDeletes []string
	approvalAnswer []string
}

func (r *searchRuntime) Shutdown(context.Context) error { return nil }

func (r *searchRuntime) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}

func (r *searchRuntime) Prompt(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, approve dservice.Approver) error {
	r.mu.Lock()
	r.prompt = p
	r.promptCalls++
	session := r.session
	if session == "" {
		session = "sess-search"
	}
	r.mu.Unlock()
	p.Conversation.SetAgentSession(session)
	if approve != nil {
		for _, action := range []enum.ToolAction{enum.ToolActionFetch, enum.ToolActionExecute} {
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
			r.approvalAnswer = append(r.approvalAnswer, action.String()+":"+id)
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
		text = "  grounded answer  "
	}
	msg, err := entity.NewMessage(enum.RoleAssistant, text)
	if err != nil {
		return err
	}
	msg.SetAuthor(valueobject.Author{AgentID: p.Agent.ID(), ModelID: model})
	p.Conversation.Append(msg)
	return nil
}

func (r *searchRuntime) Options(context.Context, *aggregate.Agent, string, string) ([]dservice.AgentOption, dservice.OptionsState, dservice.OptionsSource, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.optionsCalls++
	return append([]dservice.AgentOption{}, r.offered...), dservice.OptionsReady, dservice.OptionsSourceAgentDefault, r.optionsErr
}

func (r *searchRuntime) Discard(_ context.Context, _ *aggregate.Agent, conversationID, sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.discards = append(r.discards, discardRecord{conversationID: conversationID, sessionID: sessionID})
}

func (r *searchRuntime) DeleteCommands(_ context.Context, conversationID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.commandDeletes = append(r.commandDeletes, conversationID)
}

func (r *searchRuntime) snapshot() (dservice.AgentPrompt, int, []discardRecord, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.prompt, r.optionsCalls, append([]discardRecord{}, r.discards...), append([]string{}, r.approvalAnswer...)
}

type countingSettings struct {
	Settings
	setMany int
}

func (s *countingSettings) SetMany(values map[string]string) ([]byte, error) {
	s.setMany++
	return s.Settings.SetMany(values)
}

// searchCalls is the telemetry sink: the runner records one row per search.
type searchCalls struct {
	mu   sync.Mutex
	rows []valueobject.ModelCall
}

func (c *searchCalls) Record(_ context.Context, row valueobject.ModelCall) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rows = append(c.rows, row)
	return nil
}
func (c *searchCalls) List(context.Context, drepo.ModelCallQuery) ([]valueobject.ModelCall, error) {
	return nil, nil
}
func (c *searchCalls) Usage(context.Context, drepo.UsageQuery) (valueobject.UsageReport, error) {
	return valueobject.UsageReport{}, nil
}
func (c *searchCalls) Prune(context.Context, time.Time) (int64, error) { return 0, nil }
func (c *searchCalls) recorded() []valueobject.ModelCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]valueobject.ModelCall(nil), c.rows...)
}

type acpFixture struct {
	app       *App
	calls     *searchCalls
	runtime   *searchRuntime
	repo      drepo.Agent
	workspace string
	settings  *countingSettings
}

func newACPFixture(t *testing.T, mutate func(*config.WebSearchConfig)) acpFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := config.NewConfig()
	cfg.WebSearch.Backend = "acp"
	cfg.WebSearch.Agent = "searcher"
	cfg.WebSearch.AgentOptions = []config.WebSearchAgentOption{{ID: "model", Value: "fake-smart"}, {ID: "effort", Value: "high"}}
	cfg.WebSearch.Limit = 7
	if mutate != nil {
		mutate(&cfg.WebSearch)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	secrets := vault{}
	baseSettings := setting.New(repoconfig.NewLocal(), path)
	counted := &countingSettings{Settings: baseSettings}
	app := New(Deps{
		Config: func() (config.WebSearchConfig, error) {
			live := config.NewConfig()
			if err := live.Load(repoconfig.NewLocal(), path); err != nil {
				return config.WebSearchConfig{}, err
			}
			return live.WebSearch, nil
		},
		Settings:    counted,
		Secrets:     secrets,
		Credentials: testCredentials{},
		Defaults:    Defaults{Limit: 10, Timeout: 10 * time.Second},
	})
	repo := repoagent.New(t.TempDir(), secrets)
	agent, err := aggregate.NewAgent("searcher", "Search Agent", "/bin/true", nil, enum.ApprovalPolicyAutoAll)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.SetDefaults(valueobject.ConfigSelections{{ID: "mode", Value: "accept-edits"}, {ID: "effort", Value: "low"}, {ID: "model", Value: "fake-fast"}}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(context.Background(), &agent); err != nil {
		t.Fatal(err)
	}
	rt := &searchRuntime{model: "fake-smart", offered: []dservice.AgentOption{{
		ID: "mode", Name: "Session Mode", Type: "select", Choices: []dservice.OptionChoice{
			{Value: "accept-edits", Name: "Code"}, {Value: "Read-Only", Name: "Read only"},
		},
	}}}
	workspace := t.TempDir()
	// The real one-shot runner over the fake runtime: the search's session,
	// mode pin, approvals, cleanup, and usage row are the runner's.
	calls := &searchCalls{}
	runner := appconversation.New(
		repoconversation.NewConversationRepository(t.TempDir()),
		repoprovider.NewProviderRepository(t.TempDir(), secrets),
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{}},
		config.NewConfig(), nil, "", nil, nil,
		appconversation.WithAgents(repo, repo, rt),
		appconversation.WithModelCalls(calls),
		appconversation.WithUtilityWorkspace(t.TempDir()),
	)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = runner.Shutdown(ctx)
	})
	app.UseAgents(repo, runner, workspace)
	return acpFixture{app: app, calls: calls, runtime: rt, repo: repo, workspace: workspace, settings: counted}
}

func TestAgentWebSearchPromptsOneThrowawayReadOnlySession(t *testing.T) {
	fx := newACPFixture(t, nil)
	answer, err := fx.app.AgentWebSearch(dservice.WithConversationID(context.Background(), "c_turn"), "latest Go version", 0)
	if err != nil {
		t.Fatal(err)
	}
	if answer.AgentID != "searcher" || answer.Model != "fake-smart" || answer.Text != "grounded answer" {
		t.Fatalf("answer = %+v", answer)
	}
	got, optionsCalls, discards, approvals := fx.runtime.snapshot()
	if got.Instructions != prompt.SystemPrompt("websearch-agent") {
		t.Fatalf("instructions = %q, want websearch-agent prompt", got.Instructions)
	}
	if len(got.Inputs) == 0 || !strings.Contains(got.Inputs[0].Content(), "Query: latest Go version") || !strings.Contains(got.Inputs[0].Content(), "up to 7 pages") {
		t.Fatalf("rendered input = %q", got.Inputs[0].Content())
	}
	if got.Workspace != fx.workspace || len(got.ExtraFolders) != 0 || len(got.MCPServers) != 0 || got.Model != "" || got.Persona != "" || got.Transcript != nil {
		t.Fatalf("prompt wiring = %+v", got)
	}
	want := []valueobject.ConfigSelection{{ID: "mode", Value: "Read-Only"}, {ID: "effort", Value: "high"}, {ID: "model", Value: "fake-smart"}}
	if len(got.Options) != len(want) {
		t.Fatalf("options = %v, want %v", got.Options, want)
	}
	for i := range want {
		if got.Options[i] != want[i] {
			t.Fatalf("options = %v, want %v", got.Options, want)
		}
	}
	if optionsCalls != 1 {
		t.Fatalf("Options calls = %d, want 1", optionsCalls)
	}
	if len(approvals) != 2 || approvals[0] != "fetch:allow" || approvals[1] != "execute:reject" {
		t.Fatalf("approval answers = %v; the auto-approve-everything policy must not allow execute", approvals)
	}
	if len(discards) != 1 || discards[0].conversationID != got.Conversation.ID() || discards[0].sessionID != "sess-search" {
		t.Fatalf("discards = %+v for conversation %s", discards, got.Conversation.ID())
	}
	fx.runtime.mu.Lock()
	commandDeletes := append([]string{}, fx.runtime.commandDeletes...)
	fx.runtime.mu.Unlock()
	if len(commandDeletes) != 1 || commandDeletes[0] != got.Conversation.ID() {
		t.Fatalf("command reports dropped = %v for conversation %s", commandDeletes, got.Conversation.ID())
	}
	// The search is billed usage: one agent_search row against the turn's room.
	rows := fx.calls.recorded()
	if len(rows) != 1 {
		t.Fatalf("model_calls rows = %d, want 1", len(rows))
	}
	if row := rows[0]; row.Purpose != enum.CallPurposeAgentSearch || row.Runtime != enum.RuntimeAgent || row.RuntimeID != "searcher" ||
		row.Model != "fake-smart" || row.ConversationID != "c_turn" || row.Failed {
		t.Fatalf("recorded call = %+v, want one ok agent_search row for searcher/fake-smart in c_turn", row)
	}
}

func TestAgentWebSearchOwnersModePickWins(t *testing.T) {
	fx := newACPFixture(t, func(c *config.WebSearchConfig) {
		c.AgentOptions = append(c.AgentOptions, config.WebSearchAgentOption{ID: "mode", Value: "plan"})
	})
	if _, err := fx.app.AgentWebSearch(context.Background(), "query", 3); err != nil {
		t.Fatal(err)
	}
	got, optionsCalls, _, _ := fx.runtime.snapshot()
	if optionsCalls != 0 {
		t.Fatalf("Options was probed despite the owner's mode pick (%d calls)", optionsCalls)
	}
	if mode, ok := got.Options.Value("mode"); !ok || mode != "plan" {
		t.Fatalf("mode = %q/%v in %v", mode, ok, got.Options)
	}
	if len(got.Inputs) == 0 || !strings.Contains(got.Inputs[0].Content(), "up to 3 pages") {
		t.Fatalf("explicit limit was not rendered: %q", got.Inputs[0].Content())
	}
}

func TestAgentWebSearchDiscardsWhenPromptFails(t *testing.T) {
	fx := newACPFixture(t, nil)
	boom := errors.New("prompt boom")
	fx.runtime.promptErr = boom
	if _, err := fx.app.AgentWebSearch(context.Background(), "query", 0); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want prompt failure", err)
	}
	if rows := fx.calls.recorded(); len(rows) != 1 || !rows[0].Failed || rows[0].Purpose != enum.CallPurposeAgentSearch {
		t.Fatalf("recorded = %+v, want one failed agent_search row", rows)
	}
	got, _, discards, _ := fx.runtime.snapshot()
	if len(discards) != 1 || discards[0].conversationID != got.Conversation.ID() || discards[0].sessionID != "sess-search" {
		t.Fatalf("discards after failure = %+v", discards)
	}
}

func TestAgentWebSearchRejectsEmptyAndBlankAnswers(t *testing.T) {
	app, _, _ := newApp(t)
	if _, err := app.AgentWebSearch(context.Background(), "query", 0); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("empty agent err = %v, want 409", err)
	}

	fx := newACPFixture(t, nil)
	fx.runtime.answer = " \n\t "
	_, err := fx.app.AgentWebSearch(context.Background(), "query", 0)
	if apperror.As(err).StatusCode() != 502 || !strings.Contains(err.Error(), "no answer") {
		t.Fatalf("blank answer err = %v, want 502", err)
	}
}

func TestUpdateUnknownAgentIsRefusedBeforeWriting(t *testing.T) {
	fx := newACPFixture(t, nil)
	before := fx.settings.setMany
	_, err := fx.app.Update(context.Background(), map[string]json.RawMessage{"agent": json.RawMessage(`"missing"`)})
	if apperror.As(err).StatusCode() != 400 || !strings.Contains(err.Error(), "unknown agent") {
		t.Fatalf("err = %v, want 400 unknown agent", err)
	}
	if fx.settings.setMany != before {
		t.Fatalf("SetMany ran %d times despite the unknown agent", fx.settings.setMany-before)
	}
}

func TestStatusProjectsAgentChoicesAndProblem(t *testing.T) {
	fx := newACPFixture(t, func(c *config.WebSearchConfig) {
		c.Agent = "missing"
	})
	st, err := fx.app.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Agent != "missing" || len(st.AgentOptions) != 2 || st.AgentOptions[0].ID != "model" {
		t.Fatalf("agent projection = %+v", st)
	}
	if len(st.Agents) != 1 || st.Agents[0].ID != "searcher" || st.Agents[0].Name != "Search Agent" {
		t.Fatalf("agents = %+v", st.Agents)
	}
	wantProblem := "This agent no longer exists — choose another, or searches use the built-in metasearch."
	if st.AgentProblem != wantProblem {
		t.Fatalf("agentProblem = %q", st.AgentProblem)
	}
	if st.Agents == nil || st.AgentOptions == nil {
		t.Fatal("agent projections must never encode as null")
	}
	_, optionsCalls, _, _ := fx.runtime.snapshot()
	if optionsCalls != 0 {
		t.Fatal("Status started or probed an agent")
	}

	app, _, _ := newApp(t)
	if _, err := app.d.Settings.SetMany(map[string]string{"websearch.backend": `"acp"`, "websearch.agent": `"searcher"`}); err != nil {
		t.Fatal(err)
	}
	st, err = app.Status(context.Background())
	if err != nil || st.AgentProblem != "Agents are unavailable." {
		t.Fatalf("unbound status = %+v err=%v", st, err)
	}
}
