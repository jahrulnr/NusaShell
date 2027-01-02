package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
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
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

var (
	fakeOnce sync.Once
	fakePath string
	fakeErr  error
)

// buildFake compiles cmd/fake-acp-agent once for the package's tests.
func buildFake(t *testing.T) string {
	t.Helper()
	fakeOnce.Do(func() {
		dir, err := os.MkdirTemp("", "fake-acp-")
		if err != nil {
			fakeErr = err
			return
		}
		name := "fake-acp"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		fakePath = filepath.Join(dir, name)
		repo, err := filepath.Abs("../../..")
		if err != nil {
			fakeErr = err
			return
		}
		cmd := exec.Command("go", "build", "-o", fakePath, "./cmd/fake-acp-agent")
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			fakeErr = err
			t.Logf("%s", out)
		}
	})
	if fakeErr != nil {
		t.Fatal(fakeErr)
	}
	return fakePath
}

type recorder struct {
	mu     sync.Mutex
	events []event.TurnEvent
}

func (r *recorder) handle(ev event.TurnEvent) {
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()
}

func (r *recorder) kinds() map[enum.TurnEventKind]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[enum.TurnEventKind]int{}
	for _, ev := range r.events {
		out[ev.Kind()]++
	}
	return out
}

func setup(t *testing.T, text string) (*Runtime, dservice.AgentPrompt) {
	t.Helper()
	return setupWith(t, text, Options{ClientName: "nusashell-test", ClientVersion: "0"})
}

// setupWith is setup with the runtime's options given, for a test that reads
// what the runtime logs.
func setupWith(t *testing.T, text string, opts Options) (*Runtime, dservice.AgentPrompt) {
	t.Helper()
	a, err := aggregate.NewAgent("fake", "Fake", buildFake(t), nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	conv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.BindAgent(a.ID()); err != nil {
		t.Fatal(err)
	}
	user, err := entity.NewMessage(enum.RoleUser, text)
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	rt := New(opts)
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	return rt, dservice.AgentPrompt{Agent: &a, Conversation: conv, Workspace: t.TempDir(), Inputs: []entity.Message{user}}
}

func TestPromptAllowedToolTurn(t *testing.T) {
	rt, in := setup(t, "please inspect")
	rec := &recorder{}
	var asked []valueobject.ApprovalRequest
	approve := func(_ context.Context, req valueobject.ApprovalRequest) (string, error) {
		asked = append(asked, req)
		opt, _ := req.Option("allow-once")
		return opt.ID, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, rec.handle, approve); err != nil {
		t.Fatal(err)
	}
	if in.Conversation.AgentSession() == "" {
		t.Fatal("agent session was not recorded on the conversation")
	}
	if len(asked) != 1 || asked[0].Action() != enum.ToolActionRead || asked[0].CallID() != "fake-tool-1" {
		t.Fatalf("approval requests = %+v", asked)
	}
	last := in.Conversation.Last()
	if last.Role() != enum.RoleAssistant || last.FinishReason() != enum.FinishReasonStop {
		t.Fatalf("last message role=%s finish=%s", last.Role(), last.FinishReason())
	}
	if !strings.Contains(last.Content(), "README.md and AGENTS.md") {
		t.Fatalf("answer = %q", last.Content())
	}
	calls := last.ToolCalls()
	if len(calls) != 1 || calls[0].Type() != enum.TooltypeDelegated || calls[0].Output() != "README.md\nAGENTS.md" {
		t.Fatalf("tool calls = %+v", calls)
	}
	var kinds []string
	for _, p := range last.Parts() {
		kinds = append(kinds, p.Kind)
	}
	if strings.Join(kinds, ",") != "reasoning,plan,tool_call,approval,text" {
		t.Fatalf("parts = %v", kinds)
	}
	got := rec.kinds()
	if got[enum.TurnEventToolCall] != 1 || got[enum.TurnEventToolOutput] == 0 || got[enum.TurnEventFinished] != 1 || got[enum.TurnEventDelta] == 0 {
		t.Fatalf("events = %v", got)
	}
	// The agent's usage_update is its account of its context window.
	rec.mu.Lock()
	var reports []valueobject.AgentContext
	for _, ev := range rec.events {
		if ev.Kind() == enum.TurnEventContext {
			reports = append(reports, ev.AgentContext())
		}
	}
	rec.mu.Unlock()
	if len(reports) != 1 || reports[0].Used() != 1280 || reports[0].Size() != 200000 {
		t.Fatalf("context reports = %+v", reports)
	}
	if u := in.Conversation.Usage(); u.Total() != 0 {
		t.Fatalf("the adapter must not account usage on the conversation itself, got %d", u.Total())
	}
}

func TestPromptRejectedTool(t *testing.T) {
	rt, in := setup(t, "please inspect")
	approve := func(_ context.Context, req valueobject.ApprovalRequest) (string, error) {
		opt, _ := req.RejectAnswer()
		return opt.ID, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, approve); err != nil {
		t.Fatal(err)
	}
	last := in.Conversation.Last()
	if !strings.Contains(last.Content(), "did not get permission") {
		t.Fatalf("answer = %q", last.Content())
	}
	if calls := last.ToolCalls(); len(calls) != 1 || !strings.Contains(calls[0].Output(), "permission denied") {
		t.Fatalf("tool calls = %+v", calls)
	}
}

func TestPromptCancelWhileAwaitingApproval(t *testing.T) {
	rt, in := setup(t, "please inspect")
	ctx, cancel := context.WithCancel(context.Background())
	approve := func(actx context.Context, _ valueobject.ApprovalRequest) (string, error) {
		cancel()
		<-actx.Done()
		return "", actx.Err()
	}
	err := rt.Prompt(ctx, in, nil, approve)
	if apperror.As(err).StatusCode() != 408 {
		t.Fatalf("err = %v, want 408", err)
	}
	last := in.Conversation.Last()
	if last.Role() != enum.RoleAssistant || last.FinishReason() != enum.FinishReasonInterrupted {
		t.Fatalf("last message role=%s finish=%s", last.Role(), last.FinishReason())
	}
	// The session survives the cancel: the next prompt reuses it.
	session := in.Conversation.AgentSession()
	user, _ := entity.NewMessage(enum.RoleUser, "write a poem")
	in.Conversation.Append(user)
	in.Inputs = []entity.Message{user}
	allow := func(_ context.Context, req valueobject.ApprovalRequest) (string, error) {
		opt, _ := req.AutoAnswer(enum.ApprovalPolicyAutoAll)
		return opt.ID, nil
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel2()
	if err := rt.Prompt(ctx2, in, nil, allow); err != nil {
		t.Fatal(err)
	}
	if in.Conversation.AgentSession() != session {
		t.Fatalf("session changed from %s to %s", session, in.Conversation.AgentSession())
	}
	if !strings.Contains(in.Conversation.Last().Content(), "quiet tide") {
		t.Fatalf("answer = %q", in.Conversation.Last().Content())
	}
}

func TestPromptRestartsAgentAfterConfigChange(t *testing.T) {
	rt, in := setup(t, "write a poem")
	allow := func(_ context.Context, req valueobject.ApprovalRequest) (string, error) {
		opt, _ := req.AutoAnswer(enum.ApprovalPolicyAutoAll)
		return opt.ID, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, allow); err != nil {
		t.Fatal(err)
	}
	first := rt.procs["fake"]
	if err := in.Agent.SetEnv(map[string]string{"FAKE_ACP_UNUSED": "1"}); err != nil {
		t.Fatal(err)
	}
	user, _ := entity.NewMessage(enum.RoleUser, "another poem")
	in.Conversation.Append(user)
	in.Inputs = []entity.Message{user}
	if err := rt.Prompt(ctx, in, nil, allow); err != nil {
		t.Fatal(err)
	}
	if rt.procs["fake"] == first {
		t.Fatal("a changed launch configuration must start a new process")
	}
}

func TestModelsAndModelSwitch(t *testing.T) {
	rt, in := setup(t, "write a poem")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	models, err := rt.Models(ctx, in.Agent)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].ID != "fake-fast" || !models[0].Current || models[1].ID != "fake-smart" {
		t.Fatalf("models = %+v", models)
	}
	in.Model = "fake-smart"
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	s := rt.sessions[in.Conversation.ID()]
	if _, current, _ := modelOption(s.configs); current != "fake-smart" {
		t.Fatalf("session model = %q, want fake-smart", current)
	}
	in.Model = "no-such-model"
	if err := rt.Prompt(ctx, in, nil, nil); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("unknown model err = %v, want 400", err)
	}
}

func TestDelegatedCallsReplayAsTextForModels(t *testing.T) {
	rt, in := setup(t, "please inspect")
	allow := func(_ context.Context, req valueobject.ApprovalRequest) (string, error) {
		opt, _ := req.AutoAnswer(enum.ApprovalPolicyAutoAll)
		return opt.ID, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, allow); err != nil {
		t.Fatal(err)
	}
	replay := in.Conversation.ModelReplay()
	last := replay[len(replay)-1]
	if len(last.ToolCalls()) != 0 {
		t.Fatalf("a model must not replay agent-run calls as its own: %+v", last.ToolCalls())
	}
	// The machine name keeps the call's identity and the agent's own title
	// rides beside it — the replay is neither a bare name nor only a title.
	if !strings.Contains(last.Content(), "[agent tool: read (Read workspace files)]") || !strings.Contains(last.Content(), "README.md") {
		t.Fatalf("replayed content = %q", last.Content())
	}
	stored := in.Conversation.Last().ToolCalls()
	if len(stored) != 1 || stored[0].Name() != "read" || stored[0].Title() != "Read workspace files" {
		t.Fatalf("the stored history must keep the agent's call with its title: %+v", stored)
	}
}

func TestSessionReopensWhenFoldersChange(t *testing.T) {
	rt, in := setup(t, "write a poem")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	first := rt.sessions[in.Conversation.ID()]
	moved := t.TempDir()
	in.Workspace = moved
	user, _ := entity.NewMessage(enum.RoleUser, "another poem")
	in.Conversation.Append(user)
	in.Inputs = []entity.Message{user}
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	second := rt.sessions[in.Conversation.ID()]
	if second == first || second.folders[0] != moved {
		t.Fatalf("session was not reopened under the new folder: %+v", second.folders)
	}
	if second.acpID != first.acpID {
		t.Fatalf("the agent-side session must be restored, not replaced: %s → %s", first.acpID, second.acpID)
	}
}

// Agents read and write files inside their session folders through the
// client. Every write needs the owner's answer except inside the folders
// under an active bypass mode — the agent's own permission mode already
// decided that operation. A regular absolute path outside those folders is
// anchored at its deepest existing parent, while secret or
// execution-control files stay refused.
func TestClientFiles(t *testing.T) {
	cases := []struct {
		name      string
		mode      string
		legacy    bool
		approvals []string
	}{
		{name: "ask", mode: "ask", approvals: []string{"Write notes/hello.txt", "Write ns-outwrite-probe.txt"}},
		{name: "bypass", mode: "bypass", approvals: []string{"Write ns-outwrite-probe.txt"}},
		{name: "legacy bypass", mode: "bypass", legacy: true, approvals: []string{"Write ns-outwrite-probe.txt"}},
		{name: "Claude bypass", mode: "bypassPermissions", approvals: []string{"Write ns-outwrite-probe.txt"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt, in := setup(t, "fs-demo")
			rt.opts.Workspace = repoworkspace.NewLocal()
			if tc.legacy {
				if err := in.Agent.SetEnv(map[string]string{"FAKE_ACP_MODES": "legacy"}); err != nil {
					t.Fatal(err)
				}
			} else if tc.mode == "bypassPermissions" {
				if err := in.Agent.SetEnv(map[string]string{"FAKE_ACP_BYPASS_MODE_ID": tc.mode}); err != nil {
					t.Fatal(err)
				}
			}
			in.Options = valueobject.ConfigSelections{{ID: "mode", Value: tc.mode}}
			var approvals []string
			allow := func(_ context.Context, req valueobject.ApprovalRequest) (string, error) {
				approvals = append(approvals, req.Title())
				opt, _ := req.Option("allow-once")
				return opt.ID, nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := rt.Prompt(ctx, in, nil, allow); err != nil {
				t.Fatal(err)
			}
			got := in.Conversation.Last().Content()
			if got != `read: "line two\n" env-refused: true outside-refused: false outwrite-refused: false` {
				t.Fatalf("answer = %q", got)
			}
			if data, err := os.ReadFile(filepath.Join(in.Workspace, "notes", "hello.txt")); err != nil || string(data) != "line one\nline two\n" {
				t.Fatalf("file = %q, %v", data, err)
			}
			if !slices.Equal(approvals, tc.approvals) {
				t.Fatalf("approvals = %v, want %v", approvals, tc.approvals)
			}
			approvalParts := 0
			for _, p := range in.Conversation.Last().Parts() {
				if p.Kind == entity.MessagePartApproval {
					approvalParts++
				}
			}
			if approvalParts != len(tc.approvals) {
				t.Fatalf("transcript approval parts = %d, want %d", approvalParts, len(tc.approvals))
			}
			if _, err := os.Stat(filepath.Join(in.Workspace, ".env")); err == nil {
				t.Fatal(".env must not be written")
			}
		})
	}
}

// Under bypass a write inside the session folders does not need a host
// approval — the agent's own permission mode owns that decision. A write
// outside them still does, so with no answer surface only the outside write
// is refused. And once the turn ends the session is idle: a write then is
// refused outright, because nobody is running whose operation it could be.
func TestClientFileWriteOutsideNeedsAnAnswer(t *testing.T) {
	rt, in := setup(t, "fs-demo")
	rt.opts.Workspace = repoworkspace.NewLocal()
	in.Options = valueobject.ConfigSelections{{ID: "mode", Value: "bypass"}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	got := in.Conversation.Last().Content()
	if got != `read: "line two\n" env-refused: true outside-refused: false outwrite-refused: true` {
		t.Fatalf("answer = %q, want the inside write applied and only the outside write refused", got)
	}
	if data, err := os.ReadFile(filepath.Join(in.Workspace, "notes", "hello.txt")); err != nil || string(data) != "line one\nline two\n" {
		t.Fatalf("file = %q, %v", data, err)
	}

	s := rt.sessions[in.Conversation.ID()]
	h := &handler{runtime: rt, proc: s.proc}
	idle := filepath.Join(in.Workspace, "notes", "idle.txt")
	params, err := json.Marshal(map[string]any{"sessionId": in.Conversation.AgentSession(), "path": idle, "content": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, rpcErr := h.file(ctx, "fs/write_text_file", params); rpcErr == nil {
		t.Fatal("a write with no active turn must be refused")
	}
	if _, err := os.Stat(idle); !os.IsNotExist(err) {
		t.Fatalf("the idle write reached the disk: %v", err)
	}

	// A turn that just ended is no surface either: the write arriving as
	// the prompt winds down is refused the same way.
	turnCtx, stop := context.WithCancel(ctx)
	stop()
	s.mu.Lock()
	s.turn = newTurnSink(turnCtx, nil, nil)
	s.mu.Unlock()
	if _, rpcErr := h.file(ctx, "fs/write_text_file", params); rpcErr == nil {
		t.Fatal("a write on a finished turn must be refused")
	}
	if _, err := os.Stat(idle); !os.IsNotExist(err) {
		t.Fatalf("the finished turn's write reached the disk: %v", err)
	}
}

// Without bypass every write needs the owner's answer, inside the session
// folders included: with no answer surface the inside write never lands,
// exactly like the outside one.
func TestClientFileWriteInAskNeedsAnAnswer(t *testing.T) {
	rt, in := setup(t, "fs-demo")
	rt.opts.Workspace = repoworkspace.NewLocal()
	in.Options = valueobject.ConfigSelections{{ID: "mode", Value: "ask"}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	got := in.Conversation.Last().Content()
	if got != `read: "" env-refused: true outside-refused: false outwrite-refused: true` {
		t.Fatalf("answer = %q, want every write refused", got)
	}
	if _, err := os.Stat(filepath.Join(in.Workspace, "notes", "hello.txt")); !os.IsNotExist(err) {
		t.Fatalf("hello.txt was written without anyone allowing it: %v", err)
	}
}

// Bypass skips only the client's synthetic write approval inside the
// session folders. The agent's own permission requests still reach the
// owner, and their answers persist on the transcript.
func TestExplicitPermissionStillReachesApproverInBypass(t *testing.T) {
	rt, in := setup(t, "please inspect")
	in.Options = valueobject.ConfigSelections{{ID: "mode", Value: "bypass"}}
	var asked []valueobject.ApprovalRequest
	approve := func(_ context.Context, req valueobject.ApprovalRequest) (string, error) {
		asked = append(asked, req)
		opt, _ := req.Option("allow-once")
		return opt.ID, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, approve); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0].CallID() != "fake-tool-1" {
		t.Fatalf("approval requests = %+v, want the agent's own fake-tool-1 request", asked)
	}
	approvalParts := 0
	for _, p := range in.Conversation.Last().Parts() {
		if p.Kind == entity.MessagePartApproval {
			approvalParts++
		}
	}
	if approvalParts != 1 {
		t.Fatalf("transcript approval parts = %d, want 1", approvalParts)
	}
}

// terminal/wait_for_exit is the one primitive that can hang a turn: a
// child that never exits must not pin the session forever. The cap answers
// with an error, kills the process tree, and releases the terminal itself —
// the demo agent deliberately never releases, so anything clean here is
// the enforcement's doing, not the agent's.
func TestWaitForExitCapKillsAndReleases(t *testing.T) {
	old := waitForExitCap
	waitForExitCap = 300 * time.Millisecond
	t.Cleanup(func() { waitForExitCap = old })
	rt, in := setup(t, "terminal-hang-test")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	got := in.Conversation.Last().Content()
	if got != "wait-returned: false" {
		t.Fatalf("answer = %q — the capped wait must error, not return an exit status", got)
	}
	rt.terms.mu.Lock()
	var term *terminal
	for _, tt := range rt.terms.terms {
		term = tt
	}
	rt.terms.mu.Unlock()
	if term == nil {
		t.Fatal("no terminal was ever created")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		term.mu.Lock()
		released, running := term.released, term.running
		term.mu.Unlock()
		if released && !running {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("terminal released=%v running=%v — the cap must kill and release what it times out", released, running)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// A terminal the agent runs streams into the tool call showing it.
func TestClientTerminal(t *testing.T) {
	rt, in := setup(t, "timeline-terminal-test")
	rec := &recorder{}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, rec.handle, nil); err != nil {
		t.Fatal(err)
	}
	calls := in.Conversation.Last().ToolCalls()
	if len(calls) != 1 || !strings.Contains(calls[0].Output(), "second") {
		t.Fatalf("tool calls = %+v", calls)
	}
}

// terminal/create receives the same login PATH seam as the agent process,
// and the child sees exactly one PATH spelling even when the harness process
// itself uses another case.
func TestClientTerminalUsesLoginPath(t *testing.T) {
	base := `C:\Program Files\nodejs;C:\Users\Test User\AppData\Roaming\npm`
	rt, in := setupWith(t, "terminal-env-test", Options{ClientName: "nusashell-test", ClientVersion: "0", LoginPath: func() string { return base }})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	calls := in.Conversation.Last().ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("tool calls = %+v", calls)
	}
	if !strings.Contains(calls[0].Output(), "PATH="+base) || !strings.Contains(calls[0].Output(), "PATH_KEYS=1") {
		t.Fatalf("terminal output = %q, want login PATH and exactly one PATH key", calls[0].Output())
	}
}

// Options, legacy modes, and commands the agent announces at session start
// are known after the first turn; a picked option applies to the session.
func TestOptionsAndCommands(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	opts, _, _, err := rt.Options(ctx, in.Agent, in.Conversation.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(opts) == 0 {
		t.Fatal("the agent's default options are listed before any turn")
	}
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	cmds := rt.Commands(ctx, in.Conversation.ID(), in.Agent.ID())
	if len(cmds) == 0 || cmds[0].Name != "compact" {
		t.Fatalf("commands = %+v", cmds)
	}
	live, _, _, _ := rt.Options(ctx, in.Agent, in.Conversation.ID(), "")
	var mode *dservice.AgentOption
	for i := range live {
		if live[i].Category == "mode" {
			mode = &live[i]
		}
	}
	if mode == nil || len(mode.Choices) < 2 {
		t.Fatalf("options = %+v", live)
	}
	next := mode.Choices[len(mode.Choices)-1].Value
	if err := rt.SetOption(ctx, in.Conversation.ID(), mode.ID, next); err != nil {
		t.Fatal(err)
	}
	after, _, _, _ := rt.Options(ctx, in.Agent, in.Conversation.ID(), "")
	for _, o := range after {
		if o.ID == mode.ID && o.Current != next {
			t.Fatalf("mode after set = %q, want %q", o.Current, next)
		}
	}
}

// liveMode answers the room's mode option after a turn opened its session —
// the option whose choices the agent announced.
func liveMode(t *testing.T, ctx context.Context, rt *Runtime, in dservice.AgentPrompt) dservice.AgentOption {
	t.Helper()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	opts, _, _, err := rt.Options(ctx, in.Agent, in.Conversation.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range opts {
		if o.Category == "mode" && len(o.Choices) > 1 {
			return o
		}
	}
	t.Fatalf("no mode with choices in %+v", opts)
	return dservice.AgentOption{}
}

// currentOption answers one option's current value on the live session.
func currentOption(t *testing.T, ctx context.Context, rt *Runtime, in dservice.AgentPrompt, id string) string {
	t.Helper()
	opts, _, _, err := rt.Options(ctx, in.Agent, in.Conversation.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range opts {
		if o.ID == id {
			return o.Current
		}
	}
	t.Fatalf("option %q is gone from %+v", id, opts)
	return ""
}

// A value the option does not list is refused, not swallowed: a stale tab must
// not look like it applied, and the caller must not record what the session
// never took.
func TestSetOptionRefusesAValueTheOptionDoesNotOffer(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	mode := liveMode(t, ctx, rt, in)
	before := currentOption(t, ctx, rt, in, mode.ID)

	err := rt.SetOption(ctx, in.Conversation.ID(), mode.ID, "ludicrous")
	if code := apperror.As(err).StatusCode(); code != 400 {
		t.Fatalf("a value the option does not list = %v (status %d), want 400", err, code)
	}
	if msg := err.Error(); !strings.Contains(msg, mode.ID) || !strings.Contains(msg, "ludicrous") {
		t.Fatalf("the refusal must name the option and the value: %q", msg)
	}
	// Nothing was applied: the session still carries the value it had.
	if got := currentOption(t, ctx, rt, in, mode.ID); got != before {
		t.Fatalf("mode after a refused pick = %q, want %q untouched", got, before)
	}
	// A value the option does list applies as before.
	next := ""
	for _, c := range mode.Choices {
		if c.Value != before {
			next = c.Value
			break
		}
	}
	if err := rt.SetOption(ctx, in.Conversation.ID(), mode.ID, next); err != nil {
		t.Fatal(err)
	}
	if got := currentOption(t, ctx, rt, in, mode.ID); got != next {
		t.Fatalf("mode after a listed pick = %q, want %q", got, next)
	}
}

// An option this session never announced is skipped, not refused: it belonged
// to another agent version, and refusing it would break a picker bound to a
// stale agent record.
func TestSetOptionSkipsAnOptionTheSessionDoesNotOffer(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	liveMode(t, ctx, rt, in) // open the session
	if err := rt.SetOption(ctx, in.Conversation.ID(), "from-another-agent-version", "x"); err != nil {
		t.Fatalf("an option the session does not offer = %v, want it skipped", err)
	}
}

// A config_option_update is the authoritative offered list: an option it
// does not name is gone, not merged into what the session reported before.
// Merge-by-id kept ghosts a later set_config_option refuses with -32602.
func TestConfigOptionUpdateReplacesTheOfferedList(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	liveMode(t, ctx, rt, in) // open the session: [mode, model, strict] offered
	s := rt.sessions[in.Conversation.ID()]
	if s == nil {
		t.Fatal("no live session")
	}
	if got := currentOption(t, ctx, rt, in, "strict"); got == "" {
		t.Fatal("precondition: strict is offered")
	}
	// The agent re-publishes its list without the strict option.
	update := json.RawMessage(`{"sessionUpdate":"config_option_update","configOptions":[` +
		`{"id":"mode","name":"Session Mode","category":"mode","type":"select","currentValue":"ask","options":[{"value":"ask","name":"Ask"}]},` +
		`{"id":"model","name":"Model","category":"model","type":"select","currentValue":"fake-fast","options":[{"value":"fake-fast","name":"Fake Fast"}]}]}`)
	h := &handler{runtime: rt, proc: s.proc}
	s.mu.Lock()
	seq := s.configSeq + 1
	s.mu.Unlock()
	h.OnNotification("session/update", s.acpID, update, seq)
	// The stored list is exactly what the update carried — not a union.
	var ids []struct {
		ID string `json:"id"`
	}
	s.mu.Lock()
	_ = json.Unmarshal(s.configs, &ids)
	s.mu.Unlock()
	if len(ids) != 2 || ids[0].ID != "mode" || ids[1].ID != "model" {
		t.Fatalf("session configs = %+v, want [mode model]", ids)
	}
	opts, _, _, err := rt.Options(ctx, in.Agent, in.Conversation.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range opts {
		if o.ID == "strict" {
			t.Fatalf("the dropped option is still offered: %+v", opts)
		}
	}
	// And an update carrying nothing at all does not wipe the list.
	h.OnNotification("session/update", s.acpID, json.RawMessage(`{"sessionUpdate":"config_option_update"}`), seq+1)
	s.mu.Lock()
	empty := len(s.configs) == 0
	s.mu.Unlock()
	if empty {
		t.Fatal("an update without configOptions must not clear the list")
	}
}

// B-041: the wire is ordered but notification handling and the waiting
// caller are not, so an update dispatched before a set_config_option
// response can still be processed after it. The wire sequence stamps every
// message in read order; state applies only forward, so the response —
// newer on the wire — wins deterministically whichever goroutine ran first.
func TestConfigUpdateCannotOvertakeANewerSetConfigResponse(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	liveMode(t, ctx, rt, in)
	s := rt.sessions[in.Conversation.ID()]
	if s == nil {
		t.Fatal("no live session")
	}
	h := &handler{runtime: rt, proc: s.proc}
	// Wire order: an update carrying model=fake-fast, then the
	// set_config_option(model=fake-smart) response. Processed in the order
	// the goroutines happen to run: the response first, the stale update
	// after.
	freshSeq := s.configSeq + 2
	stale := json.RawMessage(`{"sessionUpdate":"config_option_update","configOptions":[` +
		`{"id":"model","name":"Model","category":"model","type":"select","currentValue":"fake-fast","options":[{"value":"fake-fast","name":"Fake Fast"},{"value":"fake-smart","name":"Fake Smart"}]}]}`)
	s.mu.Lock()
	s.configs = json.RawMessage(`[{"id":"model","name":"Model","category":"model","type":"select","currentValue":"fake-smart","options":[{"value":"fake-fast"},{"value":"fake-smart"}]}]`)
	s.configSeq = freshSeq
	s.mu.Unlock()
	h.OnNotification("session/update", s.acpID, stale, freshSeq-1)
	if _, current, _ := modelOption(s.configs); current != "fake-smart" {
		t.Fatalf("an update older than the applied response rolled the model back to %q", current)
	}
	// The same rule covers modes: a current_mode_update older than the
	// applied session/set_mode response cannot roll the mode back either.
	s.mu.Lock()
	s.modes = &acp.SessionModeState{CurrentModeID: "accept-edits"}
	s.modesSeq = freshSeq
	s.mu.Unlock()
	h.OnNotification("session/update", s.acpID, json.RawMessage(`{"sessionUpdate":"current_mode_update","currentModeId":"ask"}`), freshSeq-1)
	s.mu.Lock()
	mode := s.modes.CurrentModeID
	s.mu.Unlock()
	if mode != "accept-edits" {
		t.Fatalf("a stale mode update rolled the mode back to %q", mode)
	}
	// And a genuinely newer update still applies — the guard orders, it
	// does not drop.
	h.OnNotification("session/update", s.acpID, stale, freshSeq+1)
	if _, current, _ := modelOption(s.configs); current != "fake-fast" {
		t.Fatalf("a newer update was ignored, model = %q", current)
	}
}

// A pick stored before the agent narrowed its options is stale, not fatal: the
// turn runs on the session's current value rather than failing on a record the
// owner can no longer see.
func TestPromptSkipsAStaleStoredPick(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	mode := liveMode(t, ctx, rt, in)
	in.Options = valueobject.ConfigSelections{{ID: mode.ID, Value: "ludicrous"}}
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatalf("a stale stored pick failed the turn: %v", err)
	}
}

// A boolean option takes "true" or "false" and nothing else. A stale tab that
// sends "yes" must be refused: coercing it to false would record a choice the
// owner never made, and look like it applied.
func TestSetOptionRefusesABooleanThatIsNotTrueOrFalse(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	liveMode(t, ctx, rt, in) // open the session
	before := currentOption(t, ctx, rt, in, "strict")

	err := rt.SetOption(ctx, in.Conversation.ID(), "strict", "yes")
	if code := apperror.As(err).StatusCode(); code != 400 {
		t.Fatalf("a boolean pick of %q = %v (status %d), want 400", "yes", err, code)
	}
	if msg := err.Error(); !strings.Contains(msg, "strict") || !strings.Contains(msg, "yes") {
		t.Fatalf("the refusal must name the option and the value: %q", msg)
	}
	if got := currentOption(t, ctx, rt, in, "strict"); got != before {
		t.Fatalf("strict after a refused pick = %q, want %q untouched", got, before)
	}
	// Both values it does take still apply.
	for _, want := range []string{"true", "false"} {
		if err := rt.SetOption(ctx, in.Conversation.ID(), "strict", want); err != nil {
			t.Fatal(err)
		}
		if got := currentOption(t, ctx, rt, in, "strict"); got != want {
			t.Fatalf("strict after picking %q = %q", want, got)
		}
	}
}

// A stored boolean pick that never was a boolean is stale like any other: the
// turn runs instead of failing on it.
func TestPromptSkipsAStaleStoredBoolean(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	liveMode(t, ctx, rt, in) // open the session
	in.Options = valueobject.ConfigSelections{{ID: "strict", Value: "yes"}}
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatalf("a stale stored boolean failed the turn: %v", err)
	}
}

// An agent's form request reaches the owner through Elicit, and the
// owner's answer goes back to the agent. The record keeps the outcome and
// the accepted content — what the owner chose is part of the transcript.
func TestElicitation(t *testing.T) {
	rt, in := setup(t, "elicit-demo")
	var asked []valueobject.Elicitation
	in.Elicit = func(_ context.Context, e valueobject.Elicitation) (valueobject.ElicitationAnswer, error) {
		asked = append(asked, e)
		content := []byte(`{"environment":"staging","replicas":2}`)
		if err := e.Check(content); err != nil {
			t.Errorf("a valid answer is refused: %v", err)
		}
		return valueobject.ElicitationAnswer{Action: "accept", Content: content}, nil
	}
	rec := &recorder{}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, rec.handle, nil); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0].Mode() != "form" || !strings.Contains(asked[0].Message(), "environment") {
		t.Fatalf("asked = %+v", asked)
	}
	last := in.Conversation.Last()
	if !strings.Contains(last.Content(), `"replicas":2`) {
		t.Fatalf("the agent did not get the answer: %q", last.Content())
	}
	var record string
	var kinds []string
	for _, p := range last.Parts() {
		kinds = append(kinds, p.Kind)
		if p.Kind == entity.MessagePartElicitation {
			record = p.Text
		}
	}
	// The question sits after the text that leads to it.
	if strings.Join(kinds, ",") != "text,elicitation,text" {
		t.Fatalf("parts = %v", kinds)
	}
	if !strings.Contains(record, `"action":"accept"`) || !strings.Contains(record, `"resolvedBy":"owner"`) ||
		!strings.Contains(record, `"content":{"environment":"staging","replicas":2}`) {
		t.Fatalf("record = %s", record)
	}
}

// Without an elicitor the request is declined and the turn goes on; the
// record says the machine, not the owner, resolved it.
func TestElicitationWithoutOwner(t *testing.T) {
	rt, in := setup(t, "elicit-demo url")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	var record string
	for _, p := range in.Conversation.Last().Parts() {
		if p.Kind == entity.MessagePartElicitation {
			record = p.Text
		}
	}
	if !strings.Contains(record, `"action":"decline"`) || !strings.Contains(record, `"resolvedBy":"unattended"`) {
		t.Fatalf("record = %q, want decline/unattended", record)
	}
}

// A broker that expired the request reports cancel recorded expired —
// never mistaken for a refusal, and the agent still gets one action.
func TestElicitationExpiredRecordsItsSource(t *testing.T) {
	rt, in := setup(t, "elicit-demo")
	in.Elicit = func(_ context.Context, e valueobject.Elicitation) (valueobject.ElicitationAnswer, error) {
		return valueobject.ElicitationAnswer{Action: "cancel", ResolvedBy: "expired"}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	var record string
	for _, p := range in.Conversation.Last().Parts() {
		if p.Kind == entity.MessagePartElicitation {
			record = p.Text
		}
	}
	if !strings.Contains(record, `"action":"cancel"`) || !strings.Contains(record, `"resolvedBy":"expired"`) {
		t.Fatalf("record = %q, want cancel/expired", record)
	}
	if c := in.Conversation.Last().Content(); !strings.Contains(c, `"action":"cancel"`) {
		t.Fatalf("the agent did not get the cancel: %q", c)
	}
}

// An agent that takes a system prompt gets NusaShell's guidance appended,
// including the builtin-skill files it must read with its own tools.
func TestSessionSystemPrompt(t *testing.T) {
	rt, in := setup(t, "hello")
	skillsDir := filepath.Join(t.TempDir(), "builtin-skills")
	rt.opts.BuiltinSkillsDir = skillsDir
	trace := filepath.Join(t.TempDir(), "trace")
	if err := in.Agent.SetEnv(map[string]string{"FAKE_ACP_SYSTEM_PROMPT": "1", "FAKE_ACP_TRACE_SESSION_PROMPT": "1", "FAKE_ACP_TRACE": trace}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.ReplaceAll(string(raw), `\\`, `\`)
	if !strings.Contains(string(raw), `"systemPrompt":{"mode":"append"`) || !strings.Contains(got, "NusaShell") {
		t.Fatalf("session/new = %s", raw)
	}
	if !strings.Contains(got, "`skill` MCP server") || !strings.Contains(got, "read_resource") || !strings.Contains(got, "Use `list` for discovery") {
		t.Fatalf("session instructions do not explain the skill MCP catalog: %s", raw)
	}
	for _, name := range []string{"nusashell", "coding-workflow", "playrole"} {
		if path := filepath.Join(skillsDir, name, "SKILL.md"); strings.Contains(got, path) {
			t.Fatalf("session instructions still direct skill-body file reads through %s: %s", path, raw)
		}
	}
	if strings.Contains(got, "read_skill") {
		t.Fatalf("session instructions name an API-only skill tool: %s", raw)
	}
}

// A changed MCP server set is part of the session identity: the runtime
// detaches the old session handle and asks the agent to resume the stored
// session with the new set; an agent that cannot restore it opens fresh and
// gets the recap path instead.
func TestSessionResumesWithChangedMCPServers(t *testing.T) {
	rt, in := setup(t, "hello")
	trace := filepath.Join(t.TempDir(), "trace")
	if err := in.Agent.SetEnv(map[string]string{"FAKE_ACP_RESUME": "1", "FAKE_ACP_TRACE_SESSION_PROMPT": "1", "FAKE_ACP_TRACE": trace}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	stored := in.Conversation.AgentSession()
	user, err := entity.NewMessage(enum.RoleUser, "hello again")
	if err != nil {
		t.Fatal(err)
	}
	in.Conversation.Append(user)
	in.Inputs = []entity.Message{user}
	in.MCPServers = []dservice.MCPServer{{Name: "skill", Command: "nusashell", Args: []string{"mcp", "run", "skill"}}}
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	if in.Conversation.AgentSession() != stored {
		t.Fatalf("fake resume changed the session id %q -> %q", stored, in.Conversation.AgentSession())
	}
	raw, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, "lifecycle session/resume") || !strings.Contains(text, `"name":"skill"`) {
		t.Fatalf("resume did not carry the changed MCP server set: %s", raw)
	}
}

// A process restart restores the room's agent session through session/load.
// The replay that load streams, before its response or after it, is
// synchronization noise, never an agent-started held run: the next prompt must
// not absorb old text and tool calls into its own answer, also when the prompt
// before it was cancelled while the replay ran.
func TestSessionLoadReplayDoesNotOpenHeldRun(t *testing.T) {
	t.Run("before the response", func(t *testing.T) { testSessionLoadReplay(t, "1", false) })
	t.Run("after the response", func(t *testing.T) { testSessionLoadReplay(t, "late", false) })
	t.Run("after the response, first prompt cancelled", func(t *testing.T) { testSessionLoadReplay(t, "late", true) })
}

func testSessionLoadReplay(t *testing.T, replay string, cancelFirst bool) {
	var mu sync.Mutex
	wakes := 0
	opts := Options{ClientName: "nusashell-test", ClientVersion: "0", OnAgentRun: func(string) {
		mu.Lock()
		wakes++
		mu.Unlock()
	}}
	rt, in := setupWith(t, "batch-answer-test", opts)
	if err := in.Agent.SetEnv(map[string]string{"FAKE_ACP_LOAD_REPLAY": replay}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	stored := in.Conversation.AgentSession()
	if stored == "" {
		t.Fatal("the first prompt did not store an agent session")
	}
	rt.Reload(in.Agent.ID())

	user, err := entity.NewMessage(enum.RoleUser, "batch-answer-test again")
	if err != nil {
		t.Fatal(err)
	}
	in.Conversation.Append(user)
	in.Inputs = []entity.Message{user}
	if cancelFirst {
		cut, stop := context.WithCancel(ctx)
		defer stop()
		room := in.Conversation.ID()
		go func() {
			for cut.Err() == nil {
				rt.mu.Lock()
				s := rt.sessions[room]
				rt.mu.Unlock()
				if s != nil && !s.replayLimit.IsZero() {
					stop()
				}
				time.Sleep(5 * time.Millisecond)
			}
		}()
		if err := rt.Prompt(cut, in, nil, nil); !errors.Is(err, context.Canceled) {
			t.Fatalf("the prompt cancelled during the replay returned %v", err)
		}
	}
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := in.Conversation.AgentSession(); got != stored {
		t.Fatalf("the restart did not restore the stored session %q, got %q", stored, got)
	}
	rt.mu.Lock()
	s := rt.sessions[in.Conversation.ID()]
	rt.mu.Unlock()
	if s == nil {
		t.Fatal("no live session after the restore prompt")
	}
	s.mu.Lock()
	commandsKnown, commands := s.commandsKnown, slices.Clone(s.commands)
	s.mu.Unlock()
	if !commandsKnown || len(commands) != 1 || commands[0].Name != "replay-control" {
		t.Fatalf("the replay's control update did not reach the live session: known=%v commands=%+v", commandsKnown, commands)
	}
	last := in.Conversation.Last()
	if strings.Contains(last.Content(), "replayed history must not come back") {
		t.Fatalf("the prompt absorbed load replay: %q", last.Content())
	}
	for _, call := range last.ToolCalls() {
		if call.ID() == "replayed-tool" {
			t.Fatalf("the prompt absorbed a replayed tool call: %+v", last.ToolCalls())
		}
	}
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if wakes != 0 {
		t.Fatalf("load replay fired OnAgentRun %d times", wakes)
	}
}

// Unlike session/load, a v1 session/resume reattaches without history
// replay. Activity it synchronizes before the response is live session
// state, so the restoration boundary must not drop it.
func TestSessionResumeKeepsLiveSynchronization(t *testing.T) {
	rt, in := setup(t, "batch-answer-test")
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_RESUME": "1", "FAKE_ACP_RESUME_SYNC": "1", "FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	stored := in.Conversation.AgentSession()
	if stored == "" {
		t.Fatal("the first prompt did not store an agent session")
	}
	rt.Reload(in.Agent.ID())

	user, err := entity.NewMessage(enum.RoleUser, "batch-answer-test again")
	if err != nil {
		t.Fatal(err)
	}
	in.Conversation.Append(user)
	in.Inputs = []entity.Message{user}
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := in.Conversation.AgentSession(); got != stored {
		t.Fatalf("the restart did not resume the stored session %q, got %q", stored, got)
	}
	if got := readTrace(t, trace); !strings.Contains(got, "lifecycle session/resume ") {
		t.Fatalf("the restore did not use session/resume: %s", got)
	}
	if got := in.Conversation.Last().Content(); !strings.Contains(got, "live resume sync must survive") {
		t.Fatalf("the resume's live synchronization was dropped: %q", got)
	}
}

// An agent that needs a sign-in reports it in Status, signs in with one of
// its methods, keeps its stderr across restarts, and signs out.
func TestAuthenticateAndStatus(t *testing.T) {
	rt, in := setup(t, "hello")
	if err := in.Agent.SetEnv(map[string]string{"FAKE_ACP_AUTH": "1"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if st := rt.Status("fake"); st.State != dservice.AgentStopped {
		t.Fatalf("status before any launch = %+v", st)
	}
	err := rt.Prompt(ctx, in, nil, nil)
	if apperror.As(err).StatusCode() != 401 {
		t.Fatalf("a turn before sign-in = %v", err)
	}
	st := rt.Status("fake")
	if st.State != dservice.AgentRunning || !st.AuthNeeded || len(st.AuthMethods) != 2 || !st.CanLogout {
		t.Fatalf("status = %+v", st)
	}
	if m := st.AuthMethods[0]; m.Type != "terminal" || len(m.Command) != 2 || m.Command[1] != "--login" {
		t.Fatalf("terminal method = %+v", m)
	}
	if err := rt.Authenticate(ctx, in.Agent, "fake-terminal"); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("a terminal method = %v", err)
	}
	if err := rt.Authenticate(ctx, in.Agent, "fake-login"); err != nil {
		t.Fatal(err)
	}
	if st := rt.Status("fake"); st.AuthNeeded || st.LastError != "" {
		t.Fatalf("status after sign-in = %+v", st)
	}
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := rt.Logout(ctx, in.Agent); err != nil {
		t.Fatal(err)
	}
	st = rt.Status("fake")
	if st.State != dservice.AgentStopped {
		t.Fatalf("state after sign-out = %s", st.State)
	}
	if logs := strings.Join(st.Logs, "\n"); !strings.Contains(logs, "signed in") || !strings.Contains(logs, "started") {
		t.Fatalf("logs = %q", logs)
	}
}

// Input steered into a running turn reaches an agent that takes
// _session/steering, lands in the reply where it was sent, and is
// announced before the agent's answer to it.
func TestSteerIntoRunningTurn(t *testing.T) {
	rt, in := setup(t, "steer-hold")
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_STEERING": "1"})
	rt.opts.Workspace = repoworkspace.NewLocal()
	rec := &recorder{}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	convID := in.Conversation.ID()
	png, err := os.ReadFile("../../../test/media/image.png")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(in.Workspace, "steer-note.png")
	if err := os.WriteFile(path, png, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- rt.Prompt(ctx, in, rec.handle, nil) }()
	ref, err := valueobject.NewReference("conversation", "c_dog", "@dog", "", 4, 8)
	if err != nil {
		t.Fatal(err)
	}
	att, err := valueobject.NewAttachment("file://"+path, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	text := "ask @dog"
	input := valueobject.UserInput{
		Text:        text,
		References:  []valueobject.Reference{ref},
		Attachments: []valueobject.Attachment{att},
	}
	delivered := 0
	deadline := time.Now().Add(3 * time.Second)
	for !rt.Steer(ctx, convID, input, nil, "", func() { delivered++ }) {
		if time.Now().After(deadline) {
			t.Fatal("the running turn never took the steer")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readTrace(t, trace), "steering_image image/png") {
		t.Fatal("native ACP steer did not receive inline image data")
	}
	if delivered != 1 {
		t.Fatalf("delivered ran %d times", delivered)
	}
	last := in.Conversation.Last()
	var kinds []string
	var steerPart entity.MessagePart
	for _, p := range last.Parts() {
		kinds = append(kinds, p.Kind)
		if p.Kind == entity.MessagePartSteer {
			steerPart = p
		}
	}
	if strings.Join(kinds, ",") != "text,steer,text" {
		t.Fatalf("parts = %v", kinds)
	}
	if len(steerPart.SteerAttachments) != 1 || steerPart.SteerAttachments[0].URI() != att.URI() {
		t.Fatalf("steer part attachments = %v", steerPart.SteerAttachments)
	}
	if !strings.Contains(steerPart.SteerContext, "@dog refers to the NusaShell conversation c_dog") {
		t.Fatalf("steer part context = %q", steerPart.SteerContext)
	}
	if replay := last.AsModelReplay().Content(); !strings.Contains(replay, "@dog refers to the NusaShell conversation c_dog") {
		t.Fatalf("model replay misses the reference context: %q", replay)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	steerAt, answerAt := -1, -1
	for i, ev := range rec.events {
		if ev.Kind() == enum.TurnEventSteer && ev.Delta() == text {
			if len(ev.SteerAttachments()) != 1 {
				t.Fatalf("steer event attachments = %v", ev.SteerAttachments())
			}
			steerAt = i
		}
		if ev.Kind() == enum.TurnEventDelta && strings.Contains(ev.Delta(), "saw-steer") && answerAt < 0 {
			if !strings.Contains(ev.Delta(), "@dog refers to the NusaShell conversation c_dog") {
				t.Fatalf("the reference note did not reach the agent: %q", ev.Delta())
			}
			answerAt = i
		}
	}
	if steerAt < 0 || answerAt < steerAt {
		t.Fatalf("steer at %d, answer at %d", steerAt, answerAt)
	}
}

// A relayed steer reaches the agent with the same text the same committed
// record carries as a follow-up. The submitted input may not add a head of its
// own: once acceptance wrote the record, that record is the only source.
func TestRecordedRelaySteerUsesTheFollowUpText(t *testing.T) {
	const body = "verdict from PA"
	const expected = "[From thread @hawk Lead (c_pa)]\n" +
		"[Your answer here does not reach that thread. If it needs a reply, send one to c_pa with the conversation MCP tool send.]\n\n" +
		body
	relay := valueobject.NewRelay("c_pa", "hawk", "Lead")
	record, err := entity.NewUserMessage(valueobject.UserInput{Text: body})
	if err != nil {
		t.Fatal(err)
	}
	record.SetUserType(enum.LLMUserTypeRelay)
	record.SetRelay(relay)

	followUp := blocksOf(t, dservice.AgentPrompt{Conversation: mustRoom(t), Inputs: []entity.Message{record}}, acknowledgedSession())
	if len(followUp) == 0 || followUp[0].Text != expected {
		t.Fatalf("follow-up text = %+v, want first block %q", followUp, expected)
	}

	rt, in := setup(t, "steer-hold")
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_STEERING": "1"})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	convID := in.Conversation.ID()
	done := make(chan error, 1)
	go func() { done <- rt.Prompt(ctx, in, nil, nil) }()
	callerInput := valueobject.UserInput{Text: "[From thread @forged (c_forge)]\n\ncaller-changed words"}
	deadline := time.Now().Add(3 * time.Second)
	for !rt.Steer(ctx, convID, callerInput, &record, "", nil) {
		if time.Now().After(deadline) {
			t.Fatal("the running turn never took the recorded steer")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	line := lineWith(readTrace(t, trace), "steering ")
	wantOnWire := "steering " + strings.ReplaceAll(expected, "\n", " ")
	if line != wantOnWire {
		t.Fatalf("steering text = %q, want %q", line, wantOnWire)
	}
	if strings.Contains(line, "@forged") || strings.Contains(line, "caller-changed words") || strings.Count(line, "[From thread") != 1 {
		t.Fatalf("the caller added or replaced the head: %q", line)
	}
}

// App context on a steer rides the same _session/steering request as its
// own text block after everything the input rendered — the wire sees the
// owner block then the reminder block, and the owner's words are not
// rewritten into it.
func TestSteerCarriesAppContextAsItsOwnBlock(t *testing.T) {
	rt, in := setup(t, "steer-hold")
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_STEERING": "1"})
	rt.opts.Workspace = repoworkspace.NewLocal()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	convID := in.Conversation.ID()
	done := make(chan error, 1)
	go func() { done <- rt.Prompt(ctx, in, nil, nil) }()
	appContext := entity.ReminderText(entity.RecordReminder("completions", "Background completions the room has not read yet."))
	deadline := time.Now().Add(3 * time.Second)
	for !rt.Steer(ctx, convID, valueobject.UserInput{Text: "also this"}, nil, appContext, func() {}) {
		if time.Now().After(deadline) {
			t.Fatal("the running turn never took the steer")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	traceText := readTrace(t, trace)
	if blocks := lineWith(traceText, "steering_blocks "); blocks != "steering_blocks 2" {
		t.Fatalf("steering blocks = %q, want the owner block plus the app-context block", blocks)
	}
	line := lineWith(traceText, "steering ")
	ownerAt := strings.Index(line, "also this")
	ctxAt := strings.Index(line, "<system-reminder>")
	if ownerAt < 0 || ctxAt < 0 || ctxAt < ownerAt {
		t.Fatalf("steering line = %q, want the owner text then the reminder block", line)
	}
}

// An agent without mid-turn input leaves the steer with the caller.
func TestSteerUnsupported(t *testing.T) {
	rt, in := setup(t, "steer-hold")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	convID := in.Conversation.ID()
	go func() { _ = rt.Prompt(ctx, in, nil, nil) }()
	time.Sleep(300 * time.Millisecond)
	if rt.Steer(ctx, convID, valueobject.UserInput{Text: "go left"}, nil, "", func() { t.Error("delivered without support") }) {
		t.Fatal("steer taken by an agent without support")
	}
	cancel()
}

// B-038: a dependent option exists only once the model pick resolves — the
// fake offers "effort" only after "model" is set. The stored order must not
// decide this: the model pick applies first either way, and the dependent
// pick lands on the list it materialized.
func TestPromptAppliesTheModelPickBeforeTheDependentsItMaterializes(t *testing.T) {
	rt, in := setup(t, "hello")
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_EFFORT_AFTER_MODEL": "1"})
	// Stored effort-first: what a pick saved before the ordering fix looks
	// like, and the order a map would lose anyway.
	in.Options = valueobject.ConfigSelections{
		{ID: "effort", Value: "high"},
		{ID: "model", Value: "fake-smart"},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	raw := readTrace(t, trace)
	modelAt := strings.Index(raw, "config model fake-smart")
	effortAt := strings.Index(raw, "config effort high")
	if modelAt < 0 || effortAt < 0 || modelAt > effortAt {
		t.Fatalf("apply order in trace = %q, want config model before config effort", raw)
	}
	// The dependent pick landed: the session now offers effort at high.
	if got := currentOption(t, ctx, rt, in, "effort"); got != "high" {
		t.Fatalf("effort after the turn = %q, want high", got)
	}
}

// B-039: a pick the session does not offer is deferred — retried while
// rounds still make progress, never counted as applied.
func TestUnofferedPickIsDeferredNotApplied(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	liveMode(t, ctx, rt, in)
	s := rt.sessions[in.Conversation.ID()]
	if s == nil {
		t.Fatal("no live session")
	}
	outcome, err := rt.applyOption(ctx, s, "nosuch", "x")
	if err != nil || outcome != optionDeferred {
		t.Fatalf("applyOption(unoffered) = (%v, %v), want (optionDeferred, nil)", outcome, err)
	}
	// A deferred pick does not fail the turn: the room keeps it and runs on
	// what the session does offer.
	in.Options = valueobject.ConfigSelections{{ID: "nosuch", Value: "x"}}
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatalf("a turn carrying an unoffered pick failed: %v", err)
	}
}

// syncBuffer keeps the journal a runtime writes from its own goroutines; the
// test reads it once the turn has returned.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// journalPicks keeps the journal lines at one level that talk about option picks.
func journalPicks(journal, level string) string {
	var out []string
	for line := range strings.SplitSeq(journal, "\n") {
		if strings.Contains(line, "level="+level) && strings.Contains(line, "agent option picks") {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// The journal names the picks the session does not take, once per session per
// option. An applied pick and an option already at its value are not reported
// missing: the latter is a Debug line, because the owner asked for it and has it.
func TestJournalNamesOnlyThePicksTheSessionDoesNotTake(t *testing.T) {
	var journal syncBuffer
	rt, in := setupWith(t, "hello", Options{ClientName: "nusashell-test", ClientVersion: "0",
		Log: slog.New(slog.NewTextHandler(&journal, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	in.Options = valueobject.ConfigSelections{
		{ID: "strict", Value: "true"},  // offered, not yet true: applied
		{ID: "mode", Value: "ask"},     // the session's mode already
		{ID: "fast", Value: "true"},    // the session offers no such option
		{ID: "model", Value: "nosuch"}, // offered, with other values
	}
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	warn := journalPicks(journal.String(), "WARN")
	// The id is matched as a word, so the check reads the picks in any layout.
	for _, id := range []string{"strict", "mode"} {
		if regexp.MustCompile(`\b` + id + `\b`).MatchString(warn) {
			t.Fatalf("the journal calls %q missing, but the session already holds it:\n%s", id, warn)
		}
	}
	for _, pick := range []string{"fast=true", "model=nosuch"} {
		if !strings.Contains(warn, pick) {
			t.Fatalf("the journal does not name %s, which the session does not take:\n%s", pick, warn)
		}
	}
	if debug := journalPicks(journal.String(), "DEBUG"); !strings.Contains(debug, "mode=ask") {
		t.Fatalf("the journal does not name mode=ask at debug, though the session holds it:\n%s", debug)
	}

	// The next turn sends the same stale picks again, and the journal does not
	// say the same thing twice.
	again, err := entity.NewMessage(enum.RoleUser, "again")
	if err != nil {
		t.Fatal(err)
	}
	in.Conversation.Append(again)
	in.Inputs = []entity.Message{again}
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	warn = journalPicks(journal.String(), "WARN")
	for _, pick := range []string{"fast=true", "model=nosuch"} {
		if n := strings.Count(warn, pick); n != 1 {
			t.Fatalf("after a second turn the journal names %s %d times, want once:\n%s", pick, n, warn)
		}
	}
}

// B-039: a model pick equal to the session's current model still republishes
// the offered list — a resumed session can sit on a model without the
// dependent options a resolved pick would have materialized (codex resume
// lands on the account default).
func TestSelectModelRefreshesTheOfferedListWithoutAChange(t *testing.T) {
	rt, in := setup(t, "hello")
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_EFFORT_AFTER_MODEL": "1"})
	// "fake-fast" is the model the session already reports — the pick changes
	// nothing, and without the refresh nothing republishes effort either.
	in.Model = "fake-fast"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readTrace(t, trace), "config model fake-fast") {
		t.Fatal("no refresh set_config_option ran on an unchanged model pick")
	}
	opts, _, _, err := rt.Options(ctx, in.Agent, in.Conversation.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(opts, func(o dservice.AgentOption) bool { return o.ID == "effort" }) {
		t.Fatalf("the unchanged model pick never republished the dependent option: %+v", opts)
	}
	// Once per session: a pinned-model room's later turns do not pay a
	// republish that changes nothing (and some agents answer a model set by
	// resetting the dependent values).
	next(t, &in, "again")
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(readTrace(t, trace), "config model fake-fast"); n != 1 {
		t.Fatalf("model refresh ran %d times over two turns, want 1", n)
	}
}

// B-039: deferred picks retry only while a round still applies something,
// bounded — a chain that keeps materializing the next rung stops at three
// rounds instead of looping the turn. Stored deepest-first: each round
// resolves exactly one rung.
func TestDeferredPicksRetryWithinTheBound(t *testing.T) {
	rt, in := setup(t, "hello")
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_LADDER": "1"})
	in.Options = valueobject.ConfigSelections{
		{ID: "ladder4", Value: "a"}, {ID: "ladder3", Value: "a"},
		{ID: "ladder2", Value: "a"}, {ID: "ladder1", Value: "a"},
		{ID: "ladder", Value: "a"},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	raw := readTrace(t, trace)
	for _, tc := range []struct {
		line string
		want bool
	}{
		{"config ladder a", true},
		{"config ladder1 a", true},
		{"config ladder2 a", true},
		{"config ladder3 a", false},
		{"config ladder4 a", false},
	} {
		if strings.Contains(raw, tc.line) != tc.want {
			t.Fatalf("trace %q %v, want %v — full trace:\n%s", tc.line, !tc.want, tc.want, raw)
		}
	}
}

// setupCatalog is setup with a persisted catalog store wired in — the B-033
// surface that survives a restart.
func setupCatalog(t *testing.T, text string, store drepo.AgentCatalogStore) (*Runtime, dservice.AgentPrompt) {
	t.Helper()
	a, err := aggregate.NewAgent("fake", "Fake", buildFake(t), nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	conv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.BindAgent(a.ID()); err != nil {
		t.Fatal(err)
	}
	user, err := entity.NewMessage(enum.RoleUser, text)
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0", Catalog: store})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	return rt, dservice.AgentPrompt{Agent: &a, Conversation: conv, Workspace: t.TempDir(), Inputs: []entity.Message{user}}
}

// B-033: a live session writes the catalog; a runtime started after it —
// the restart — serves the stored surface instead of falling to the probe.
func TestCatalogSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	store := repoagent.New(dir, nil)
	rt, in := setupCatalog(t, "hello", store)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	liveMode(t, ctx, rt, in)

	cat, err := store.Catalog(ctx, "fake")
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Options) == 0 || cat.ProbedAt.IsZero() {
		t.Fatalf("the live session wrote no catalog: %+v", cat)
	}
	if len(cat.Caps) == 0 {
		t.Fatal("the agent's capabilities were not recorded")
	}

	// A "restart": a new runtime on the same store has no live session.
	rt2 := New(Options{ClientName: "nusashell-test", ClientVersion: "0", Catalog: store})
	t.Cleanup(func() { _ = rt2.Shutdown(context.Background()) })
	opts, _, _, err := rt2.Options(ctx, in.Agent, in.Conversation.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(opts) != len(cat.Options) {
		t.Fatalf("after restart Options() = %+v, want the stored catalog %+v", opts, cat.Options)
	}
}

// A live session whose config_option_update shrinks the offered surface to
// model-only reports empty — transient, never ready-with-nothing — and the
// sparse write must not overwrite a good stored catalog.
func TestOptionsEmptyWhenLiveSurfaceShrinks(t *testing.T) {
	dir := t.TempDir()
	store := repoagent.New(dir, nil)
	rt, in := setupCatalog(t, "look", store)
	approve := func(_ context.Context, req valueobject.ApprovalRequest) (string, error) {
		opt, _ := req.AutoAnswer(enum.ApprovalPolicyAutoAll)
		return opt.ID, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, approve); err != nil {
		t.Fatal(err)
	}
	// A live session with its full surface answers ready — never empty.
	opts, state, _, err := rt.Options(ctx, in.Agent, in.Conversation.ID(), "")
	if err != nil || state != dservice.OptionsReady || len(opts) == 0 {
		t.Fatalf("full session = %d options, state %q, %v — want ready non-empty", len(opts), state, err)
	}
	cat, err := store.Catalog(ctx, in.Agent.ID())
	if err != nil || len(cat.Options) == 0 {
		t.Fatalf("registration wrote no catalog: %+v, %v", cat.Options, err)
	}

	// A sparse authoritative update retracts everything but the model.
	user, _ := entity.NewMessage(enum.RoleUser, "sparse-update")
	in.Conversation.Append(user)
	in.Inputs = []entity.Message{user}
	if err := rt.Prompt(ctx, in, nil, approve); err != nil {
		t.Fatal(err)
	}

	// The state flips to empty once the notification lands — poll for it,
	// since updates apply on the reader goroutine.
	deadline := time.Now().Add(5 * time.Second)
	for {
		opts, state, _, err = rt.Options(ctx, in.Agent, in.Conversation.ID(), "")
		if err == nil && state == dservice.OptionsEmpty {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after the sparse update: %d options, state %q, %v — want empty", len(opts), state, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(opts) != 0 {
		t.Fatalf("an empty state must carry no list, got %+v", opts)
	}

	// The stored catalog keeps the last non-empty surface: a transient
	// retraction never records itself as "the agent offers nothing".
	cat, err = store.Catalog(ctx, in.Agent.ID())
	if err != nil || len(cat.Options) == 0 {
		t.Fatalf("the sparse write overwrote the catalog: %+v, %v", cat.Options, err)
	}
}

// The stored catalog beats the probe: what a real session last reported is
// fresher than a throwaway session's list — seed a marker the fake never
// offers and the picker must show it, not the probe's list.
func TestStoredCatalogWinsOverTheProbe(t *testing.T) {
	store := repoagent.New(t.TempDir(), nil)
	marker := drepo.AgentCatalog{Options: []dservice.AgentOption{
		{ID: "catalog-marker", Name: "Marker", Type: "boolean", Current: "true"},
	}, ProbedAt: time.Now()}
	if err := store.SaveCatalog(context.Background(), "fake", marker); err != nil {
		t.Fatal(err)
	}
	rt, in := setupCatalog(t, "hello", store)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	opts, _, _, err := rt.Options(ctx, in.Agent, in.Conversation.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(opts) != 1 || opts[0].ID != "catalog-marker" {
		t.Fatalf("Options() = %+v, want the stored marker — the probe leaked through", opts)
	}
}

// A config_option_update is the newest seen surface: the catalog follows it.
func TestConfigUpdateRewritesTheCatalog(t *testing.T) {
	dir := t.TempDir()
	store := repoagent.New(dir, nil)
	rt, in := setupCatalog(t, "hello", store)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	liveMode(t, ctx, rt, in)
	s := rt.sessions[in.Conversation.ID()]
	if s == nil {
		t.Fatal("no live session")
	}
	h := &handler{runtime: rt, proc: s.proc}
	fresh := json.RawMessage(`{"sessionUpdate":"config_option_update","configOptions":[` +
		`{"id":"effort","name":"Effort","type":"select","currentValue":"low","options":[{"value":"low"},{"value":"high"}]}]}`)
	h.OnNotification("session/update", s.acpID, fresh, s.configSeq+1)
	cat, err := store.Catalog(ctx, "fake")
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Options) != 1 || cat.Options[0].ID != "effort" {
		t.Fatalf("catalog after the update = %+v, want just effort", cat.Options)
	}
}

// The catalog file holds wire values only — nothing from the launch
// environment, no secret references.
func TestCatalogFileCarriesNoSecrets(t *testing.T) {
	dir := t.TempDir()
	store := repoagent.New(dir, nil)
	rt, in := setupCatalog(t, "hello", store)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	liveMode(t, ctx, rt, in)
	raw, err := os.ReadFile(filepath.Join(dir, "fake.catalog.json"))
	if err != nil {
		t.Fatalf("no catalog file: %v", err)
	}
	for _, leak := range []string{"secret:", "env:", "FAKE_ACP_", "TRACE"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("catalog file contains %q:\n%s", leak, raw)
		}
	}
}

// The handshake advertises the surface this client actually serves:
// session.configOptions.boolean — the gate codex's fast-mode option reads —
// elicitation form, the one mode the owner-answer contract covers, fs (reads
// confined, writes behind approval), terminal (wait_for_exit capped), auth
// terminal (the sign-in terminal the Agents page opens), and a _meta opt-in to
// Cursor's parameterized model picker. url stays unpromised — nothing sends it
// yet. The fake agent dumps what it received, so this proves the wire shape.
func TestClientCapsAdvertiseOnlyBooleanConfigOptions(t *testing.T) {
	rt, in := setup(t, "hello")
	dump := filepath.Join(t.TempDir(), "caps.json")
	traceTo(t, in.Agent, map[string]string{"FAKE_ACP_CAPS_DUMP": dump})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(dump)
	if err != nil {
		t.Fatalf("the agent saw no clientCapabilities: %v", err)
	}
	var caps map[string]json.RawMessage
	if err := json.Unmarshal(raw, &caps); err != nil {
		t.Fatal(err)
	}
	t.Logf("clientCapabilities on the wire: %s", raw)
	if len(caps) != 6 || caps["fs"] == nil || caps["terminal"] == nil || caps["session"] == nil || caps["auth"] == nil || caps["elicitation"] == nil || caps["_meta"] == nil {
		t.Fatalf("clientCapabilities keys = %s, want exactly fs/terminal/session/auth/elicitation/_meta", raw)
	}
	if string(caps["_meta"]) != `{"parameterizedModelPicker":true}` {
		t.Fatalf("_meta = %s, want the parameterized-model-picker opt-in and nothing else", caps["_meta"])
	}
	var elic map[string]json.RawMessage
	if err := json.Unmarshal(caps["elicitation"], &elic); err != nil || len(elic) != 2 ||
		string(elic["form"]) != "{}" || string(elic["url"]) != "{}" {
		t.Fatalf("elicitation caps = %s, want form:{} and url:{}", caps["elicitation"])
	}
	var sess map[string]json.RawMessage
	if err := json.Unmarshal(caps["session"], &sess); err != nil || len(sess) != 2 {
		t.Fatalf("session caps = %s, want configOptions and compaction", caps["session"])
	}
	if string(sess["compaction"]) != "{}" {
		t.Fatalf("compaction caps = %s, want {}", sess["compaction"])
	}
	var co map[string]json.RawMessage
	if err := json.Unmarshal(sess["configOptions"], &co); err != nil || len(co) != 1 || string(co["boolean"]) != "{}" {
		t.Fatalf("configOptions caps = %s, want only boolean:{}", sess["configOptions"])
	}
	if string(caps["terminal"]) != "true" {
		t.Fatalf("terminal = %s, want advertised now that wait_for_exit is capped", caps["terminal"])
	}
	var fs, auth map[string]bool
	if err := json.Unmarshal(caps["fs"], &fs); err != nil || !fs["readTextFile"] || !fs["writeTextFile"] {
		t.Fatalf("fs = %s, want read and write advertised now that writes enforce approval", caps["fs"])
	}
	if err := json.Unmarshal(caps["auth"], &auth); err != nil || !auth["terminal"] {
		t.Fatalf("auth = %s, want terminal advertised — the sign-in terminal runs the agent's own program with the method's args and re-initializes on exit", caps["auth"])
	}
}

// The gate end to end, the way codex's fast-mode works: the fake agent
// offers cap_bool only when the client advertised the boolean flag — and
// since this client always does, the option shows, and a pick on it is
// applied and stored like any other (B-031), while a non-boolean value is
// refused.
func TestBooleanOptionGatedOnTheAdvertisedCapability(t *testing.T) {
	rt, in := setup(t, "hello")
	traceTo(t, in.Agent, map[string]string{"FAKE_ACP_BOOL_WHEN_CAP": "1"})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	opts, _, _, err := rt.Options(ctx, in.Agent, in.Conversation.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(opts, func(o dservice.AgentOption) bool { return o.ID == "cap_bool" })
	if i < 0 {
		t.Fatalf("the gated option never materialized: %+v", opts)
	}
	if opts[i].Type != "boolean" || opts[i].Current != "false" {
		t.Fatalf("cap_bool = %+v, want boolean/current false", opts[i])
	}
	if err := rt.SetOption(ctx, in.Conversation.ID(), "cap_bool", "true"); err != nil {
		t.Fatalf("a boolean pick was refused: %v", err)
	}
	opts, _, _, _ = rt.Options(ctx, in.Agent, in.Conversation.ID(), "")
	i = slices.IndexFunc(opts, func(o dservice.AgentOption) bool { return o.ID == "cap_bool" })
	if i < 0 || opts[i].Current != "true" {
		t.Fatalf("after the pick cap_bool = %+v, want current true", opts[i:])
	}
	if err := rt.SetOption(ctx, in.Conversation.ID(), "cap_bool", "maybe"); err == nil {
		t.Fatal("a non-boolean value was taken")
	}
}

// A stored pick the agent refuses is a failed setting, never a failed prompt:
// the turn continues, the owner gets a notice, and the pick is cleaned so the
// next turn does not hit the same refusal.
func TestRefusedStoredOptionDropsPickAndTurnContinues(t *testing.T) {
	t.Setenv("FAKE_ACP_REFUSE_CONFIG", "strict")
	rt, in := setup(t, "hello")
	if err := in.Conversation.SetAgentOption("strict", "true"); err != nil {
		t.Fatal(err)
	}
	in.Options = in.Conversation.AgentOptions()
	rec := &recorder{}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, rec.handle, nil); err != nil {
		t.Fatalf("a refused option failed the turn: %v", err)
	}
	if got := in.Conversation.AgentOptions(); len(got) != 0 {
		t.Fatalf("stored picks after refusal = %+v, want cleaned", got)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	found := false
	for _, ev := range rec.events {
		if ev.Kind() == enum.TurnEventNotice && ev.Delta() == "the agent refused `strict`; it was not applied" {
			found = true
		}
	}
	if !found {
		t.Fatalf("notice missing in %+v", rec.events)
	}
}

// A live options read applies the room's stored model before listing what the
// session offers, so the picker matches the model the next turn will run.
func TestOptionsAppliesStoredRoomModel(t *testing.T) {
	t.Setenv("FAKE_ACP_DYNAMIC_CONFIG", "1")
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	liveMode(t, ctx, rt, in)
	s := rt.sessions[in.Conversation.ID()]
	if s == nil {
		t.Fatal("no live session")
	}
	s.mu.Lock()
	_, before, _ := modelOption(s.configs)
	s.mu.Unlock()
	if before != "fake-fast" {
		t.Fatalf("precondition: session model = %q, want fake-fast", before)
	}
	fast, _, _, err := rt.Options(ctx, in.Agent, in.Conversation.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if optionOffers(fast, "effort", "high") {
		t.Fatalf("fake-fast effort choices include high: %+v", fast)
	}
	opts, _, _, err := rt.Options(ctx, in.Agent, in.Conversation.ID(), "fake-smart")
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	_, after, _ := modelOption(s.configs)
	s.mu.Unlock()
	if after != "fake-smart" {
		t.Fatalf("after options read model = %q, want fake-smart", after)
	}
	if !optionOffers(opts, "effort", "high") {
		t.Fatalf("fake-smart offered list missing effort high: %+v", opts)
	}
}

// A live options read applies the room model. Fake ACP answers that set with
// the full offered list, which does not include a ghost option injected into
// the stored session configs — the ghost must disappear.
func TestOptionsDropsGhostOptionAfterModelApply(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	liveMode(t, ctx, rt, in)
	s := rt.sessions[in.Conversation.ID()]
	if s == nil {
		t.Fatal("no live session")
	}
	s.mu.Lock()
	_, before, _ := modelOption(s.configs)
	var stored []map[string]any
	if err := json.Unmarshal(s.configs, &stored); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	stored = append(stored, map[string]any{
		"id": "ghost", "name": "Ghost", "type": "select", "currentValue": "x",
		"options": []any{map[string]any{"value": "x", "name": "X"}},
	})
	raw, err := json.Marshal(stored)
	if err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.configs = raw
	s.mu.Unlock()
	if before != "fake-fast" {
		t.Fatalf("precondition: session model = %q, want fake-fast", before)
	}
	opts, _, _, err := rt.Options(ctx, in.Agent, in.Conversation.ID(), "fake-smart")
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range opts {
		if o.ID == "ghost" {
			t.Fatalf("ghost option survived the model apply: %+v", opts)
		}
	}
	s.mu.Lock()
	_, after, _ := modelOption(s.configs)
	s.mu.Unlock()
	if after != "fake-smart" {
		t.Fatalf("after options read model = %q, want fake-smart", after)
	}
}

// A model-specific agent-options read with no room session applies that
// model on a throwaway session. The default catalog stays the empty-model
// answer afterwards.
func TestOptionsWithoutRoomAppliesNamedModel(t *testing.T) {
	t.Setenv("FAKE_ACP_DYNAMIC_CONFIG", "1")
	store := repoagent.New(t.TempDir(), nil)
	rt, in := setupCatalog(t, "hello", store)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	base, _, _, err := rt.Options(ctx, in.Agent, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if optionOffers(base, "effort", "high") {
		t.Fatalf("default probe already offers effort high: %+v", base)
	}

	smart, state, source, err := rt.Options(ctx, in.Agent, "", "fake-smart")
	if err != nil {
		t.Fatal(err)
	}
	if source != dservice.OptionsSourceAgentDefault {
		t.Fatalf("fake-smart source = %q, want agent-default", source)
	}
	if state != dservice.OptionsReady {
		t.Fatalf("fake-smart status = %q, want ready", state)
	}
	if !optionOffers(smart, "effort", "high") {
		t.Fatalf("fake-smart offered list missing effort high: %+v", smart)
	}

	fast, _, source, err := rt.Options(ctx, in.Agent, "", "fake-fast")
	if err != nil {
		t.Fatal(err)
	}
	if source != dservice.OptionsSourceAgentDefault {
		t.Fatalf("fake-fast source = %q, want agent-default", source)
	}
	if optionOffers(fast, "effort", "high") {
		t.Fatalf("fake-fast effort choices include high: %+v", fast)
	}

	again, _, source, err := rt.Options(ctx, in.Agent, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if optionOffers(again, "effort", "high") {
		t.Fatalf("empty-model read was overwritten by the fake-smart probe: source=%q opts=%+v", source, again)
	}
	if len(rt.sessions) != 0 {
		t.Fatalf("throwaway session left in r.sessions: %d", len(rt.sessions))
	}
}

func optionOffers(opts []dservice.AgentOption, id, value string) bool {
	for _, o := range opts {
		if o.ID == id && o.Offers(value) {
			return true
		}
	}
	return false
}

// The options contract names its evidence: a probe/default answer before the
// room runs is not the same thing as the live session's answer afterwards.
func TestOptionsSourceSeparatesDefaultsFromTheLiveSession(t *testing.T) {
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, _, source, err := rt.Options(ctx, in.Agent, in.Conversation.ID(), "")
	if err != nil || source != dservice.OptionsSourceAgentDefault {
		t.Fatalf("before a session source=%q err=%v, want agent-default", source, err)
	}
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	_, _, source, err = rt.Options(ctx, in.Agent, in.Conversation.ID(), "")
	if err != nil || source != dservice.OptionsSourceSession {
		t.Fatalf("live session source=%q err=%v, want session", source, err)
	}
}

// Command resolves the agent's command on the PATH its process launches
// with and keeps the symlink: callers key installations by the path the
// command was invoked as, not the file it ultimately points at.
func TestCommandKeepsSymlinkPath(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real-agent")
	if err := os.WriteFile(real, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "agent-link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	a, err := aggregate.NewAgent("a", "A", "agent-link", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetEnv(map[string]string{"PATH": dir}); err != nil {
		t.Fatal(err)
	}
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	got, err := rt.Command(&a)
	if err != nil {
		t.Fatal(err)
	}
	if got != link {
		t.Fatalf("Command = %q, want the symlink %q", got, link)
	}
}
