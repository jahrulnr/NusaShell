package job

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	apphooks "github.com/jahrulnr/nusashell/application/hooks"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repohook "github.com/jahrulnr/nusashell/infrastructure/repository/hook"
)

// hookAgentRT is the AgentRuntime the agent hook tests drive: Prompt and
// Follow run the test's closure — given the prompt, the event sink and the
// approver the turn installed — and Steer answers what the test scripted,
// recording every call.
type hookAgentRT struct {
	dservice.AgentRuntime
	mu       sync.Mutex
	prompts  []dservice.AgentPrompt
	follows  int
	steers   []valueobject.UserInput
	steerOK  func(in valueobject.UserInput) bool
	promptFn func(ctx context.Context, p dservice.AgentPrompt, on event.TurnEventHandler, approve dservice.Approver) error
	followFn func(ctx context.Context, f dservice.AgentFollow, on event.TurnEventHandler, approve dservice.Approver) error
}

func (s *hookAgentRT) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}

func (s *hookAgentRT) Yield(context.Context, string) bool { return false }

func (s *hookAgentRT) Prompt(ctx context.Context, p dservice.AgentPrompt, on event.TurnEventHandler, approve dservice.Approver) error {
	s.mu.Lock()
	s.prompts = append(s.prompts, p)
	fn := s.promptFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, p, on, approve)
	}
	return nil
}

func (s *hookAgentRT) Follow(ctx context.Context, f dservice.AgentFollow, on event.TurnEventHandler, approve dservice.Approver) error {
	s.mu.Lock()
	s.follows++
	fn := s.followFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, f, on, approve)
	}
	return nil
}

func (s *hookAgentRT) Steer(_ context.Context, _ string, in valueobject.UserInput, _ *entity.Message, _ string, delivered func()) bool {
	s.mu.Lock()
	s.steers = append(s.steers, in)
	ok := true
	if s.steerOK != nil {
		ok = s.steerOK(in)
	}
	s.mu.Unlock()
	if ok && delivered != nil {
		delivered()
	}
	return ok
}

func (s *hookAgentRT) promptRuns() [][]entity.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([][]entity.Message, len(s.prompts))
	for i, p := range s.prompts {
		out[i] = append([]entity.Message(nil), p.Inputs...)
	}
	return out
}

func (s *hookAgentRT) promptCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.prompts)
}

func (s *hookAgentRT) steerCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.steers)
}

// agentHookDeps builds the agent turn harness with a hooks store, the fake
// runner, its own conversation repository, and a hook room registry.
func agentHookDeps(t *testing.T, rt dservice.AgentRuntime, store *repohook.Store, runner dservice.HookRunner) Deps {
	return agentHookDepsPolicy(t, rt, store, runner, enum.ApprovalPolicyAsk)
}

func agentHookDepsPolicy(t *testing.T, rt dservice.AgentRuntime, store *repohook.Store, runner dservice.HookRunner, policy enum.ApprovalPolicy) Deps {
	t.Helper()
	d := hydrationDeps(t, nil)
	agent, err := aggregate.NewAgent("claude", "Claude", "claude", nil, policy)
	if err != nil {
		t.Fatal(err)
	}
	agents := repoagent.New(t.TempDir(), nil)
	if err := agents.Save(t.Context(), &agent); err != nil {
		t.Fatal(err)
	}
	d.Agents = agents
	d.AgentRuntime = rt
	d.Convs = repoconversation.NewConversationRepository(t.TempDir())
	d.Hooks = apphooks.New(store, nil, nil)
	d.HookRunner = runner
	d.StorageDir = t.TempDir()
	d.HookRooms = NewHookRooms()
	return d
}

// replyAgent appends the assistant reply a prompt produced.
func replyAgent(t *testing.T, conv *aggregate.Conversation, text string) {
	t.Helper()
	m, err := entity.NewMessage(enum.RoleAssistant, text)
	if err != nil {
		t.Fatal(err)
	}
	m.SetFinishReason(enum.FinishReasonStop)
	conv.Append(m)
}

// eventLog collects the events a turn publishes.
type eventLog struct {
	mu     sync.Mutex
	events []event.TurnEvent
}

func (l *eventLog) handle(ev event.TurnEvent) {
	l.mu.Lock()
	l.events = append(l.events, ev)
	l.mu.Unlock()
}

func (l *eventLog) of(kind enum.TurnEventKind) []event.TurnEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []event.TurnEvent
	for _, ev := range l.events {
		if ev.Kind() == kind {
			out = append(out, ev)
		}
	}
	return out
}

// untilTrue polls cond for a short while.
func untilTrue(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// hookPrompts lists the prompts the UserPromptSubmit hooks were given.
func hookPrompts(t *testing.T, runner *fakeHookRunner) []string {
	t.Helper()
	var out []string
	for _, req := range runner.requests(enum.HookEventUserPromptSubmit) {
		var payload hookPayload
		if err := json.Unmarshal(req.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		out = append(out, payload.Prompt)
	}
	return out
}

// 1. A blocked message to an agent room: 422 hook_blocked, the runtime is
// never prompted, the message is not stored.
func TestHookBlocksSendToAgentRoom(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventUserPromptSubmit {
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "not this one"}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	rt := &hookAgentRT{}
	d := agentHookDeps(t, rt, store, runner)
	err := runHonest(t, d, "agent-blocked", nil)
	if err == nil {
		t.Fatal("a blocked agent send reported success")
	}
	ae := apperror.As(err)
	if ae.StatusCode() != 422 || ae.Code() != CodeHookBlocked || ae.Error() != "A hook blocked this message: not this one" {
		t.Fatalf("err = %d %s %q", ae.StatusCode(), ae.Code(), ae.Error())
	}
	if rt.promptCount() != 0 {
		t.Fatalf("the agent was prompted %d times for a blocked message", rt.promptCount())
	}
	if _, lerr := d.Convs.Load(t.Context(), "agent-blocked"); lerr == nil {
		t.Fatal("a blocked fresh agent room was left behind")
	}
}

// 2. Added prompt context reaches the runtime as the second input after the
// message, and is stored once, after the message and before the reply.
func TestHookPromptContextReachesAgentPrompt(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventUserPromptSubmit {
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK, Contexts: []string{"branch: feature/x"}}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	rt := &hookAgentRT{promptFn: func(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, _ dservice.Approver) error {
		replyAgent(t, p.Conversation, "answer")
		return nil
	}}
	d := agentHookDeps(t, rt, store, runner)
	if err := runHonest(t, d, "agent-ctx", nil); err != nil {
		t.Fatalf("send: %v", err)
	}
	runs := rt.promptRuns()
	if len(runs) != 1 || len(runs[0]) != 2 {
		t.Fatalf("prompt inputs = %+v", runs)
	}
	want := entity.ReminderText(entity.RecordReminder("hook:UserPromptSubmit", "The owner's hook added this for the message above:\n\nbranch: feature/x"))
	if runs[0][0].Content() != "hello" || runs[0][1].Content() != want {
		t.Fatalf("inputs = %q, %q", runs[0][0].Content(), runs[0][1].Content())
	}
	loaded, err := d.Convs.Load(t.Context(), "agent-ctx")
	if err != nil {
		t.Fatal(err)
	}
	msgs := loaded.Messages()
	if len(msgs) != 3 || msgs[0].Content() != "hello" || msgs[1].Content() != want || msgs[2].Content() != "answer" {
		t.Fatalf("history = %+v", msgs)
	}
}

// 3. A blocked edit leaves the history as it was.
func TestHookBlockedEditLeavesHistoryAlone(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventUserPromptSubmit {
			var payload hookPayload
			_ = json.Unmarshal(req.Payload, &payload)
			if strings.Contains(payload.Prompt, "forbidden edit") {
				return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "keep the first words"}
			}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	rt := &hookAgentRT{promptFn: func(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, _ dservice.Approver) error {
		replyAgent(t, p.Conversation, "an answer")
		return nil
	}}
	d := agentHookDeps(t, rt, store, runner)
	conv, input := agentRoom(t, d, "agent-edit", "first words")
	_ = conv
	j := &Edit{Deps: d, Ctx: t.Context(), MsgID: input.ID(), Input: valueobject.UserInput{Text: "forbidden edit"}}
	j.Result = make(chan error, 1)
	j.Bind("agent-edit", nil)
	err := j.Execute(t.Context())
	if ae := apperror.As(err); err == nil || ae.Code() != CodeHookBlocked {
		t.Fatalf("edit err = %v, want hook_blocked", err)
	}
	loaded, lerr := d.Convs.Load(t.Context(), "agent-edit")
	if lerr != nil {
		t.Fatal(lerr)
	}
	msgs := loaded.Messages()
	if len(msgs) != 1 || msgs[0].Content() != "first words" {
		t.Fatalf("history changed: %+v", msgs)
	}
	if rt.promptCount() != 0 {
		t.Fatalf("the agent was prompted %d times for a blocked edit", rt.promptCount())
	}
}

// 4. A blocked steer without a record is recalled, the turn goes on, and the
// runtime's Steer is not called. With a record it is not steered either, and
// the line stays in the room.
func TestHookBlockedSteerInAgentRoom(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventUserPromptSubmit {
			var payload hookPayload
			_ = json.Unmarshal(req.Payload, &payload)
			if strings.Contains(payload.Prompt, "blocked steer") {
				return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "steer refused"}
			}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	rt := &hookAgentRT{}
	rt.promptFn = func(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, _ dservice.Approver) error {
		if p.OnStarted != nil {
			p.OnStarted()
		}
		if _, err := box.SubmitBefore(valueobject.UserInput{Text: "blocked steer", InputID: "st-1", Origin: enum.TurnOriginWeb}, 0, nil); err != nil {
			return err
		}
		untilTrue(t, "the steer loop to judge the entry", func() bool { return len(runner.requests(enum.HookEventUserPromptSubmit)) >= 1 })
		replyAgent(t, p.Conversation, "went on")
		return nil
	}
	d := agentHookDeps(t, rt, store, runner)
	queue := &hookQueue{state: map[string]string{}}
	d.Inputs = queue
	conv, input := agentRoom(t, d, "agent-steer", "hello")
	log := &eventLog{}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, log.handle, box, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatalf("runAgentTurn: %v", err)
	}
	if rt.steerCount() != 0 {
		t.Fatalf("Steer was called %d times for a blocked entry", rt.steerCount())
	}
	if got := queue.state["st-1"]; got != "recalled" {
		t.Fatalf("durable input state = %q, want recalled", got)
	}
	var recalled, notice bool
	for _, ev := range log.of(enum.TurnEventSteerRecalled) {
		if ev.SteerInputID() == "st-1" {
			recalled = true
		}
	}
	for _, ev := range log.of(enum.TurnEventNotice) {
		if ev.NoticeSeverity() == enum.NoticeWarning && strings.Contains(ev.Delta(), "steer refused") {
			notice = true
		}
	}
	if !recalled || !notice {
		t.Fatalf("events: recalled=%v notice=%v", recalled, notice)
	}
	loaded, _ := d.Convs.Load(t.Context(), "agent-steer")
	if last := loaded.Last(); last == nil || last.Content() != "went on" {
		t.Fatalf("the turn did not go on: %+v", loaded.Last())
	}

	// A recorded entry: not steered, its acceptance persisted, the line stays.
	record, err := entity.NewUserMessage(valueobject.UserInput{Text: "blocked steer with record", InputID: "st-2", Relay: &valueobject.Relay{ID: "msg_1", Title: "lead"}})
	if err != nil {
		t.Fatal(err)
	}
	record.SetUserType(enum.LLMUserTypeRelay)
	rt2 := &hookAgentRT{}
	box2 := NewSteeringInput()
	box2.bindGate(func(valueobject.UserInput) bool { return true })
	var receipt2 *SteeringReceipt
	var submitErr error
	rt2.promptFn = func(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, _ dservice.Approver) error {
		if p.OnStarted != nil {
			p.OnStarted()
		}
		receipt2, submitErr = box2.SubmitBefore(valueobject.UserInput{Text: "blocked steer with record", InputID: "st-2", Relay: &valueobject.Relay{ID: "msg_1", Title: "lead"}}, 0, &record)
		untilTrue(t, "the steer loop to judge the recorded entry", func() bool {
			return receipt2 != nil && receipt2.State() != SteeringPending && len(runner.requests(enum.HookEventUserPromptSubmit)) >= 2
		})
		replyAgent(t, p.Conversation, "went on too")
		return nil
	}
	d2 := agentHookDeps(t, rt2, store, runner)
	queue2 := &hookQueue{state: map[string]string{}}
	d2.Inputs = queue2
	conv2, input2 := agentRoom(t, d2, "agent-steer-record", "hello again")
	conv2.Append(record)
	if _, aerr := d2.Convs.AppendMessage(t.Context(), conv2.ID(), record); aerr != nil {
		t.Fatal(aerr)
	}
	log2 := &eventLog{}
	if err := d2.runAgentTurn(t.Context(), conv2.ID(), conv2, nil, input2, log2.handle, box2, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatalf("runAgentTurn (record): %v", err)
	}
	if submitErr != nil {
		t.Fatalf("submit: %v", submitErr)
	}
	if rt2.steerCount() != 0 {
		t.Fatalf("Steer was called for a blocked recorded entry: %d", rt2.steerCount())
	}
	if receipt2 == nil || receipt2.State() != SteeringPersisted {
		t.Fatalf("receipt = %v, want persisted", receipt2)
	}
	if got := queue2.state["st-2"]; got != "persisted" {
		t.Fatalf("durable state = %q, want persisted", got)
	}
	loaded2, _ := d2.Convs.Load(t.Context(), conv2.ID())
	found := false
	for _, m := range loaded2.Messages() {
		if m.ID() == record.ID() {
			found = true
		}
	}
	if !found {
		t.Fatal("a blocked recorded line left the room")
	}
	if notices := log2.of(enum.TurnEventNotice); len(notices) != 1 || notices[0].NoticeTitle() != "Message not sent" || !strings.Contains(notices[0].Delta(), "steer refused") {
		t.Fatalf("notices = %+v", notices)
	}
}

// 5. A steer the agent refuses mid-turn and gets as a follow-up is judged
// once.
func TestHookSteerFollowUpJudgedOnce(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{}
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	rt := &hookAgentRT{}
	rt.steerOK = func(valueobject.UserInput) bool { return false }
	rt.promptFn = func(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, _ dservice.Approver) error {
		if p.OnStarted != nil {
			p.OnStarted()
		}
		if p.Inputs[0].Content() == "hello" {
			if _, err := box.SubmitBefore(valueobject.UserInput{Text: "steer once", Origin: enum.TurnOriginWeb}, 0, nil); err != nil {
				return err
			}
			untilTrue(t, "Steer to refuse the entry", func() bool { return rt.steerCount() >= 1 })
		}
		replyAgent(t, p.Conversation, "reply to "+p.Inputs[0].Content())
		return nil
	}
	d := agentHookDeps(t, rt, store, runner)
	conv, input := agentRoom(t, d, "agent-steer-once", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, box, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatalf("runAgentTurn: %v", err)
	}
	if rt.promptCount() != 2 {
		t.Fatalf("prompts = %d, want 2 (the steer as a follow-up)", rt.promptCount())
	}
	runs := rt.promptRuns()
	if runs[1][0].Content() != "steer once" || !runs[1][0].Steer() {
		t.Fatalf("follow-up prompt = %+v", runs[1])
	}
	judged := hookPrompts(t, runner)
	steered := 0
	for _, p := range judged {
		if p == "steer once" {
			steered++
		}
	}
	if steered != 1 {
		t.Fatalf("the steer was judged %d times: %v", steered, judged)
	}
}

// permissionReq builds one permission request a prompt stub hands to the
// approver: an allow-once and a reject-once option.
func permissionReq(t *testing.T, id, callID, name, input string, action enum.ToolAction, paths ...string) valueobject.ApprovalRequest {
	t.Helper()
	req, err := valueobject.NewApprovalRequest(id, callID, name, input, action, []valueobject.ApprovalOption{
		{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce},
		{ID: "deny", Name: "Deny", Choice: enum.ApprovalRejectOnce},
	})
	if err != nil {
		t.Fatal(err)
	}
	return req.WithPaths(paths).WithName(name)
}

// 6. A permission request that the agent's policy would auto-approve is
// blocked: the answer is the reject option, one notice, and the owner broker
// is not asked.
func TestHookBlocksAutoApprovedPermissionRequest(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventPreToolUse && req.Command.Command == "pre.sh" {
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "no rm here"}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	rt := &hookAgentRT{}
	var answer string
	var aerr error
	rt.promptFn = func(ctx context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, approve dservice.Approver) error {
		req := permissionReq(t, "apr_1", "call_1", "Bash", `{"command":"rm -rf /tmp/x"}`, enum.ToolActionExecute)
		answer, aerr = approve(ctx, req)
		replyAgent(t, p.Conversation, "refused")
		return nil
	}
	d := agentHookDepsPolicy(t, rt, store, runner, enum.ApprovalPolicyAutoAll)
	d.Approvals = NewApprovals()
	conv, input := agentRoom(t, d, "agent-perm", "hello")
	log := &eventLog{}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, log.handle, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatalf("runAgentTurn: %v", err)
	}
	if aerr != nil {
		t.Fatalf("approve: %v", aerr)
	}
	if answer != "deny" {
		t.Fatalf("answer = %q, want the reject option", answer)
	}
	if n := len(d.Approvals.Pending(conv.ID())); n != 0 {
		t.Fatalf("the owner broker was asked: %d pending", n)
	}
	notices := log.of(enum.TurnEventNotice)
	if len(notices) != 1 || notices[0].NoticeTitle() != "A hook blocked a tool call" || notices[0].Delta() != "Bash: no rm here" || notices[0].NoticeSeverity() != enum.NoticeWarning {
		t.Fatalf("notices = %+v", notices)
	}
}

// 7. The same call id asked twice runs the hook once.
func TestHookPermissionDecisionOncePerCallID(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventPreToolUse {
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "not twice"}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	rt := &hookAgentRT{}
	var first, second string
	rt.promptFn = func(ctx context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, approve dservice.Approver) error {
		a, err := approve(ctx, permissionReq(t, "apr_1", "call_7", "Bash", `{"command":"ls"}`, enum.ToolActionExecute))
		if err != nil {
			return err
		}
		b, err := approve(ctx, permissionReq(t, "apr_2", "call_7", "Bash", `{"command":"ls"}`, enum.ToolActionExecute))
		if err != nil {
			return err
		}
		first, second = a, b
		replyAgent(t, p.Conversation, "done")
		return nil
	}
	d := agentHookDepsPolicy(t, rt, store, runner, enum.ApprovalPolicyAutoAll)
	conv, input := agentRoom(t, d, "agent-once", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatalf("runAgentTurn: %v", err)
	}
	if n := len(runner.requests(enum.HookEventPreToolUse)); n != 1 {
		t.Fatalf("PreToolUse ran %d times for one call id", n)
	}
	if first != "deny" || second != "deny" {
		t.Fatalf("answers = %q, %q; want the same reject twice", first, second)
	}
}

// 8. A permission request for a Relay server's tool runs no hook; one for
// another MCP server runs it.
func TestHookPermissionSkipsRelayedServerTool(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventPreToolUse {
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "external blocked"}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	rt := &hookAgentRT{}
	var relayed, external string
	rt.promptFn = func(ctx context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, approve dservice.Approver) error {
		relayed = mustApprove(t, approve, ctx, permissionReq(t, "apr_1", "call_1", "mcp__memory__recall", `{"query":"x"}`, enum.ToolActionSearch).WithTool("mcp__memory__recall").WithName("mcp__memory__recall"))
		external = mustApprove(t, approve, ctx, permissionReq(t, "apr_2", "call_2", "mcp__ext__do", `{"a":1}`, enum.ToolActionExecute).WithTool("mcp__ext__do").WithName("mcp__ext__do"))
		replyAgent(t, p.Conversation, "done")
		return nil
	}
	d := agentHookDepsPolicy(t, rt, store, runner, enum.ApprovalPolicyAutoAll)
	d.MCPServers = func(context.Context, string, string) ([]dservice.MCPServer, func()) {
		return []dservice.MCPServer{{Name: "memory", Relay: true}, {Name: "ext", Command: "ext-mcp"}}, nil
	}
	conv, input := agentRoom(t, d, "agent-relay-skip", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatalf("runAgentTurn: %v", err)
	}
	if relayed != "allow" {
		t.Fatalf("the relayed server's request = %q, want the policy's allow (no hook)", relayed)
	}
	if external != "deny" {
		t.Fatalf("the external server's request = %q, want blocked by the hook", external)
	}
	pre := runner.requests(enum.HookEventPreToolUse)
	if len(pre) != 1 {
		t.Fatalf("PreToolUse ran %d times, want 1 (only the external server's tool)", len(pre))
	}
	var payload hookPayload
	_ = json.Unmarshal(pre[0].Payload, &payload)
	if payload.ToolName != "mcp__ext__do" {
		t.Fatalf("hook tool_name = %q", payload.ToolName)
	}
}

func mustApprove(t *testing.T, approve dservice.Approver, ctx context.Context, req valueobject.ApprovalRequest) string {
	t.Helper()
	id, err := approve(ctx, req)
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	return id
}

// 9. A file write request with a non-object input gives the hook path and
// input.
func TestHookPermissionInputObject(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{}
	rt := &hookAgentRT{}
	rt.promptFn = func(ctx context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, approve dservice.Approver) error {
		req := permissionReq(t, "apr_1", "call_1", "Write", "just some raw text", enum.ToolActionEdit, "/tmp/a.txt")
		if _, err := approve(ctx, req); err != nil {
			return err
		}
		replyAgent(t, p.Conversation, "done")
		return nil
	}
	d := agentHookDepsPolicy(t, rt, store, runner, enum.ApprovalPolicyAutoAll)
	conv, input := agentRoom(t, d, "agent-input", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatalf("runAgentTurn: %v", err)
	}
	pre := runner.requests(enum.HookEventPreToolUse)
	if len(pre) != 1 {
		t.Fatalf("PreToolUse ran %d times", len(pre))
	}
	var payload hookPayload
	if err := json.Unmarshal(pre[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ToolName != "Write" || payload.ToolUseID != "call_1" {
		t.Fatalf("payload = %+v", payload)
	}
	var obj map[string]string
	if err := json.Unmarshal(payload.ToolInput, &obj); err != nil {
		t.Fatalf("tool_input = %s (%v)", payload.ToolInput, err)
	}
	if obj["path"] != "/tmp/a.txt" || obj["input"] != "just some raw text" {
		t.Fatalf("tool_input = %s", payload.ToolInput)
	}
}

// 10. Relay: what the hooks add comes back inside the call's own result —
// the pre context, the post context and a post block's reason as one entry
// list; a failed call runs no PostToolUse; with no live turn the file is read
// fresh for the call; a block is the call's failed result.
func TestRelayedToolHooksAroundOneCall(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		switch req.Event {
		case enum.HookEventPreToolUse:
			var payload hookPayload
			_ = json.Unmarshal(req.Payload, &payload)
			if strings.Contains(string(payload.ToolInput), "blockme") {
				return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "relay said no"}
			}
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK, Contexts: []string{"pre ctx"}}
		case enum.HookEventPostToolUse:
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "post why", Contexts: []string{"post ctx"}}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	d := agentHookDeps(t, &hookAgentRT{}, store, runner)
	conv, _ := agentRoom(t, d, "agent-relay", "hello")
	ctx := t.Context()

	refusal, after := d.RelayedToolHooks(ctx, nil, conv.ID(), "memory", "recall", json.RawMessage(`{"query":"x"}`))
	if refusal != "" || after == nil {
		t.Fatalf("relayed hooks = %q, after nil=%v", refusal, after == nil)
	}
	added := after("result text", false)
	want := entity.ReminderText(entity.RecordReminder("hook:PostToolUse",
		"The owner's hook added this about the tool results above:\n\nmcp__memory__recall: pre ctx\n\nmcp__memory__recall: post ctx\n\nmcp__memory__recall: post why"))
	if added != want {
		t.Fatalf("added = %q, want %q", added, want)
	}
	pre := runner.requests(enum.HookEventPreToolUse)
	if len(pre) != 1 {
		t.Fatalf("PreToolUse ran %d times", len(pre))
	}
	var payload hookPayload
	_ = json.Unmarshal(pre[0].Payload, &payload)
	if payload.ToolName != "mcp__memory__recall" || payload.ToolUseID != "" || string(payload.ToolInput) != `{"query":"x"}` {
		t.Fatalf("pre payload = %+v", payload)
	}
	if payload.Cwd != conv.Workspace() {
		t.Fatalf("cwd = %q, want the room's workspace %q", payload.Cwd, conv.Workspace())
	}
	post := runner.requests(enum.HookEventPostToolUse)
	if len(post) != 1 {
		t.Fatalf("PostToolUse ran %d times", len(post))
	}
	var postPayload hookPayload
	_ = json.Unmarshal(post[0].Payload, &postPayload)
	if postPayload.ToolResponse == nil || postPayload.ToolResponse.Output != "result text" || postPayload.ToolResponse.Truncated {
		t.Fatalf("post payload = %+v", postPayload)
	}

	// A failed call runs no PostToolUse hooks; the pre context still comes
	// back, under the PreToolUse record name.
	_, afterFailed := d.RelayedToolHooks(ctx, nil, conv.ID(), "memory", "recall", json.RawMessage(`{"query":"y"}`))
	failedAdded := afterFailed("boom", true)
	wantFailed := entity.ReminderText(entity.RecordReminder("hook:PreToolUse", "The owner's hook added this about the tool results above:\n\nmcp__memory__recall: pre ctx"))
	if failedAdded != wantFailed {
		t.Fatalf("failed-call added = %q, want %q", failedAdded, wantFailed)
	}
	if n := len(runner.requests(enum.HookEventPostToolUse)); n != 1 {
		t.Fatalf("PostToolUse ran for a failed call: %d", n)
	}

	// A block is the call's failed result: no after ran.
	refusal, after = d.RelayedToolHooks(ctx, nil, conv.ID(), "memory", "write", json.RawMessage(`{"q":"blockme"}`))
	if refusal != "error: a PreToolUse hook blocked this call: relay said no" || after != nil {
		t.Fatalf("block = %q, after nil=%v", refusal, after == nil)
	}

	// A confined turn adds nothing.
	turn := dservice.WithContactAccess(ctx, valueobject.AccessRules{})
	_, afterConfined := d.RelayedToolHooks(ctx, turn, conv.ID(), "memory", "recall", json.RawMessage(`{"query":"z"}`))
	if afterConfined == nil {
		t.Fatal("no after for the confined call")
	}
	if added := afterConfined("result", false); added != "" {
		t.Fatalf("a confined turn added %q", added)
	}
}

// TestRelayedToolHooksLiveTurnUsesSnapshotAndSkipsAsync: with a live turn the
// relay reads the turn's one snapshot — an edit made after it started does
// not reach the call — and the live turn's snapshot is used rather than the
// file.
func TestRelayedToolHooksLiveTurnUsesSnapshot(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{}
	rt := &hookAgentRT{}
	var refusalFromCall string
	var d Deps
	rt.promptFn = func(ctx context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, _ dservice.Approver) error {
		// The file changes mid-turn: the snapshot still holds pre.sh.
		file, err := store.Load(ctx)
		if err != nil {
			return err
		}
		if _, err := store.Save(ctx, `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"new.sh"}]}]}}`, file.Revision); err != nil {
			return err
		}
		refusalFromCall, _ = d.RelayedToolHooks(ctx, nil, p.Conversation.ID(), "memory", "recall", json.RawMessage(`{}`))
		replyAgent(t, p.Conversation, "done")
		return nil
	}
	d = agentHookDeps(t, rt, store, runner)
	conv, input := agentRoom(t, d, "agent-relay-live", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatalf("runAgentTurn: %v", err)
	}
	pre := runner.requests(enum.HookEventPreToolUse)
	if len(pre) != 1 || pre[0].Command.Command != "pre.sh" {
		t.Fatalf("PreToolUse hooks = %+v, want the live turn's pre.sh", pre)
	}
	if refusalFromCall != "" {
		t.Fatalf("refusal = %q", refusalFromCall)
	}
	// No live turn now: the file edited mid-turn is read fresh.
	if _, after := d.RelayedToolHooks(t.Context(), nil, conv.ID(), "memory", "recall", json.RawMessage(`{}`)); after == nil {
		t.Fatal("no after")
	}
	pre = runner.requests(enum.HookEventPreToolUse)
	if len(pre) != 2 || pre[1].Command.Command != "new.sh" {
		t.Fatalf("the call outside a turn did not read the file fresh: %+v", pre)
	}
}

// 11. An agent-run tool that succeeded runs PostToolUse once; a failed one
// runs none; the hook's block has no effect.
func TestHookPostToolUseForAgentRunTool(t *testing.T) {
	store := hookStore(t, `{"hooks":{"PostToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"post.sh"}]}]}}`)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "dropped", Contexts: []string{"dropped ctx"}}
	}}
	rt := &hookAgentRT{}
	rt.promptFn = func(_ context.Context, p dservice.AgentPrompt, on event.TurnEventHandler, _ dservice.Approver) error {
		ok, err := entity.NewToolCall("c1", "Bash", `{"command":"ls"}`, enum.TooltypeDelegated)
		if err != nil {
			return err
		}
		ok.SetOutput("README.md")
		on(event.NewToolResultEvent(ok, false))
		bad, err := entity.NewToolCall("c2", "Bash", `{"command":"false"}`, enum.TooltypeDelegated)
		if err != nil {
			return err
		}
		bad.SetOutput("exit 1")
		on(event.NewToolResultEvent(bad, true))
		replyAgent(t, p.Conversation, "done")
		return nil
	}
	d := agentHookDeps(t, rt, store, runner)
	conv, input := agentRoom(t, d, "agent-post", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatalf("runAgentTurn: %v", err)
	}
	post := runner.requests(enum.HookEventPostToolUse)
	if len(post) != 1 {
		t.Fatalf("PostToolUse ran %d times, want 1 (the successful call)", len(post))
	}
	var payload hookPayload
	_ = json.Unmarshal(post[0].Payload, &payload)
	if payload.ToolName != "Bash" || payload.ToolUseID != "c1" || payload.ToolResponse == nil || payload.ToolResponse.Output != "README.md" {
		t.Fatalf("post payload = %+v", payload)
	}
	var obj map[string]string
	if err := json.Unmarshal(payload.ToolInput, &obj); err != nil || obj["command"] != "ls" {
		t.Fatalf("tool_input = %s (%v)", payload.ToolInput, err)
	}
	// The block's reason and context had no effect: the reply is the last
	// line and no reminder was stored.
	loaded, _ := d.Convs.Load(t.Context(), conv.ID())
	msgs := loaded.Messages()
	if len(msgs) != 2 || msgs[1].Content() != "done" {
		t.Fatalf("history = %+v", msgs)
	}
}

// 12. Stop blocks once: the runtime gets a second prompt with the reason, and
// the room's last line is the second reply.
func TestHookStopPromptsAgentAgain(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	stopRuns := 0
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventStop {
			stopRuns++
			if stopRuns == 1 {
				return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "keep going"}
			}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	rt := &hookAgentRT{}
	rt.promptFn = func(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, _ dservice.Approver) error {
		replyAgent(t, p.Conversation, "reply "+p.Inputs[0].Content())
		return nil
	}
	d := agentHookDeps(t, rt, store, runner)
	conv, input := agentRoom(t, d, "agent-stop", "hello")
	log := &eventLog{}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, log.handle, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatalf("runAgentTurn: %v", err)
	}
	runs := rt.promptRuns()
	if len(runs) != 2 {
		t.Fatalf("prompts = %d, want 2", len(runs))
	}
	want := entity.ReminderText(entity.RecordReminder("hook:Stop", "The owner's Stop hook asks you to keep going before you finish:\n\nkeep going"))
	if runs[1][0].Content() != want {
		t.Fatalf("second prompt = %q, want the stop reminder", runs[1][0].Content())
	}
	loaded, _ := d.Convs.Load(t.Context(), conv.ID())
	msgs := loaded.Messages()
	if len(msgs) != 4 || msgs[1].Content() != "reply hello" || msgs[2].Content() != want || msgs[3].Content() != "reply "+want {
		t.Fatalf("history = %+v", msgs)
	}
	if last := loaded.Last(); last.Role() != enum.RoleAssistant || !strings.HasPrefix(last.Content(), "reply ") || last == &msgs[1] {
		t.Fatalf("last line = %+v", last)
	}
	if n := len(runner.requests(enum.HookEventStop)); n != 2 {
		t.Fatalf("Stop ran %d times, want 2", n)
	}
	// The Stop payload names the reply it judged and stop_hook_active.
	var firstPayload hookPayload
	_ = json.Unmarshal(runner.requests(enum.HookEventStop)[0].Payload, &firstPayload)
	if firstPayload.LastAssistantMessage != "reply hello" || firstPayload.StopHookActive == nil || *firstPayload.StopHookActive {
		t.Fatalf("stop payload = %+v", firstPayload)
	}
}

// TestHookStopBlocksAtMostThreeTimes pins the cap: the fourth block is not
// applied and the turn ends on the fourth reply.
func TestHookStopBlocksAtMostThreeTimes(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventStop {
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "again"}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	rt := &hookAgentRT{}
	rt.promptFn = func(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, _ dservice.Approver) error {
		replyAgent(t, p.Conversation, "reply")
		return nil
	}
	d := agentHookDeps(t, rt, store, runner)
	conv, input := agentRoom(t, d, "agent-stop-cap", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatalf("runAgentTurn: %v", err)
	}
	if got := rt.promptCount(); got != 4 {
		t.Fatalf("prompts = %d, want 4 (three Stop continuations, then complete)", got)
	}
	if n := len(runner.requests(enum.HookEventStop)); n != 4 {
		t.Fatalf("Stop ran %d times, want 4", n)
	}
	loaded, _ := d.Convs.Load(t.Context(), conv.ID())
	reminders := 0
	replies := 0
	for _, m := range loaded.Messages() {
		if m.Reminder() {
			reminders++
		}
		if m.Role() == enum.RoleAssistant {
			replies++
		}
	}
	if reminders != 3 || replies != 4 {
		t.Fatalf("reminders = %d, replies = %d", reminders, replies)
	}
}

// TestHookStopWaitsForSteeredMessage pins that a steered message waiting goes
// before the Stop hooks: the follow-up prompt carries it, and Stop runs after
// that reply.
func TestHookStopWaitsForSteeredMessage(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{}
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	rt := &hookAgentRT{}
	rt.steerOK = func(valueobject.UserInput) bool { return false }
	rt.promptFn = func(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, _ dservice.Approver) error {
		if p.OnStarted != nil {
			p.OnStarted()
		}
		if p.Inputs[0].Content() == "hello" {
			if _, err := box.SubmitBefore(valueobject.UserInput{Text: "late message", Origin: enum.TurnOriginWeb}, 0, nil); err != nil {
				return err
			}
			untilTrue(t, "Steer to refuse the entry", func() bool { return rt.steerCount() >= 1 })
		}
		replyAgent(t, p.Conversation, "reply "+p.Inputs[0].Content())
		return nil
	}
	d := agentHookDeps(t, rt, store, runner)
	conv, input := agentRoom(t, d, "agent-stop-steer", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, box, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatalf("runAgentTurn: %v", err)
	}
	runs := rt.promptRuns()
	if len(runs) != 2 || runs[1][0].Content() != "late message" {
		t.Fatalf("prompt runs = %+v", runs)
	}
	if n := len(runner.requests(enum.HookEventStop)); n != 1 {
		t.Fatalf("Stop ran %d times, want 1 (after the steer's reply)", n)
	}
	loaded, _ := d.Convs.Load(t.Context(), conv.ID())
	msgs := loaded.Messages()
	// The Stop hook ran on the steer's reply: the reply carries its input.
	if last := loaded.Last(); last.Content() != "reply "+runs[1][0].Content() {
		t.Fatalf("last = %q", last.Content())
	}
	for _, m := range msgs {
		if m.Reminder() && strings.Contains(m.Content(), "hook:Stop") {
			t.Fatal("a Stop reminder was stored before the steer was handled")
		}
	}
}

// 13. Context noted by a permission hook with no later prompt in the turn
// goes with the room's next message, once, and the reply stays the last line
// of the first turn.
func TestHookPermissionContextGoesWithNextMessage(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventPreToolUse {
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK, Contexts: []string{"note from permission"}}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	rt := &hookAgentRT{}
	rt.promptFn = func(ctx context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, approve dservice.Approver) error {
		if strings.HasPrefix(p.Inputs[0].Content(), "hello") {
			if _, err := approve(ctx, permissionReq(t, "apr_1", "call_1", "Write", `{"path":"a.txt"}`, enum.ToolActionEdit, "/tmp/a.txt")); err != nil {
				return err
			}
		}
		replyAgent(t, p.Conversation, "reply to "+p.Inputs[0].Content())
		return nil
	}
	d := agentHookDepsPolicy(t, rt, store, runner, enum.ApprovalPolicyAutoAll)
	conv, input := agentRoom(t, d, "agent-held", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	loaded, _ := d.Convs.Load(t.Context(), conv.ID())
	msgs := loaded.Messages()
	if len(msgs) != 2 || msgs[1].Content() != "reply to hello" {
		t.Fatalf("turn 1 history = %+v", msgs)
	}
	for _, m := range msgs {
		if m.Reminder() {
			t.Fatal("turn 1 stored a reminder before any prompt took it")
		}
	}
	// The next message takes what waited, after it.
	send2 := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), Message: "next", Opts: SendOptions{Agent: "claude"}}
	send2.Result = make(chan error, 1)
	send2.Bind(conv.ID(), nil)
	if err := send2.Execute(t.Context()); err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	runs := rt.promptRuns()
	if len(runs) != 2 || len(runs[1]) != 2 {
		t.Fatalf("turn 2 prompt inputs = %+v", runs)
	}
	want := entity.ReminderText(entity.RecordReminder("hook:PreToolUse", "The owner's hook added this about the tool results above:\n\nWrite: note from permission"))
	if runs[1][0].Content() != "next" || runs[1][1].Content() != want {
		t.Fatalf("turn 2 inputs = %q, %q", runs[1][0].Content(), runs[1][1].Content())
	}
	loaded, _ = d.Convs.Load(t.Context(), conv.ID())
	count := 0
	for _, m := range loaded.Messages() {
		if m.Reminder() && m.Content() == want {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("the held reminder is stored %d times, want 1", count)
	}
	// A third message takes nothing more.
	send3 := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), Message: "third", Opts: SendOptions{Agent: "claude"}}
	send3.Result = make(chan error, 1)
	send3.Bind(conv.ID(), nil)
	if err := send3.Execute(t.Context()); err != nil {
		t.Fatalf("turn 3: %v", err)
	}
	runs = rt.promptRuns()
	if len(runs) != 3 || len(runs[2]) != 1 {
		t.Fatalf("turn 3 prompt inputs = %+v", runs)
	}
}

// 14. A slash command is sent alone, and the context waits for the message
// after it.
func TestHookContextSkipsSlashCommand(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		if req.Event == enum.HookEventUserPromptSubmit {
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK, Contexts: []string{"after the command"}}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	rt := &hookAgentRT{}
	rt.promptFn = func(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, _ dservice.Approver) error {
		replyAgent(t, p.Conversation, "ok")
		return nil
	}
	d := agentHookDeps(t, rt, store, runner)
	conv, input := agentRoom(t, d, "agent-slash", "/compact")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	runs := rt.promptRuns()
	if len(runs) != 1 || len(runs[0]) != 1 || runs[0][0].Content() != "/compact" {
		t.Fatalf("slash command prompt = %+v", runs)
	}
	loaded, _ := d.Convs.Load(t.Context(), conv.ID())
	for _, m := range loaded.Messages() {
		if m.Reminder() {
			t.Fatal("a reminder was stored for a slash command")
		}
	}
	// The next message takes the context.
	send2 := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), Message: "now the real message", Opts: SendOptions{Agent: "claude"}}
	send2.Result = make(chan error, 1)
	send2.Bind(conv.ID(), nil)
	if err := send2.Execute(t.Context()); err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	runs = rt.promptRuns()
	if len(runs) != 2 || len(runs[1]) != 2 {
		t.Fatalf("turn 2 inputs = %+v", runs)
	}
	want := entity.ReminderText(entity.RecordReminder("hook:UserPromptSubmit", "The owner's hook added this for the message above:\n\nafter the command"))
	if runs[1][1].Content() != want {
		t.Fatalf("turn 2 reminder = %q", runs[1][1].Content())
	}
}

// 15. Retry after a failed agent turn that had a hook reminder works and
// sends message and reminder again.
func TestHookResumeAfterFailedAgentTurnResendsReminder(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{}
	rt := &hookAgentRT{}
	rt.promptFn = func(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, _ dservice.Approver) error {
		replyAgent(t, p.Conversation, "the answer")
		return nil
	}
	d := agentHookDeps(t, rt, store, runner)
	conv, input := agentRoom(t, d, "agent-retry", "hello")
	// A hook reminder stored after the owner's message, and the failed turn.
	reminder, err := d.appendHookReminder(t.Context(), conv.ID(), conv, "hook:UserPromptSubmit", hookPromptReminder+"\n\nctx again")
	if err != nil {
		t.Fatal(err)
	}
	conv, err = d.Convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	conv.Fail(valueobject.TurnFailure{Message: "agent died", At: time.Now()})
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	surface := &factSurface{turnID: "t_1"}
	d.TurnSurface = surface
	j := &Resume{Deps: d, Ctx: t.Context(), Opts: SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}}
	j.Result = make(chan error, 1)
	j.Bind("agent-retry", nil)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatalf("resume: %v", err)
	}
	runs := rt.promptRuns()
	if len(runs) != 1 || len(runs[0]) != 2 {
		t.Fatalf("resume prompt inputs = %+v", runs)
	}
	if runs[0][0].ID() != input.ID() || runs[0][1].Content() != reminder.Content() {
		t.Fatalf("resume inputs = %q, %q", runs[0][0].Content(), runs[0][1].Content())
	}
	loaded, _ := d.Convs.Load(t.Context(), conv.ID())
	if last := loaded.Last(); last == nil || last.Content() != "the answer" {
		t.Fatalf("last = %+v", loaded.Last())
	}
	// A second resume of the completed, answered turn still refuses.
	j2 := &Resume{Deps: d, Ctx: t.Context(), Opts: SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}}
	j2.Result = make(chan error, 1)
	j2.Bind("agent-retry", nil)
	if err := j2.Execute(t.Context()); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("second resume = %v, want 409", err)
	}
}

// 16. A confined contact turn: a block works, no context is added, no Stop
// hooks, and what an earlier turn left waiting stays for a turn that may read
// it.
func TestHookConfinedAgentTurnBlocksWithoutContextOrStop(t *testing.T) {
	store := hookStore(t, oneHookEverywhere)
	runner := &fakeHookRunner{respond: func(_ context.Context, req dservice.HookRunRequest) valueobject.HookVerdict {
		switch req.Event {
		case enum.HookEventPreToolUse:
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "confined no", Contexts: []string{"should not appear"}}
		case enum.HookEventStop:
			return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeBlocked, Block: true, Reason: "stop should not run"}
		}
		return valueobject.HookVerdict{Outcome: valueobject.HookOutcomeOK}
	}}
	rt := &hookAgentRT{}
	var answer string
	rt.promptFn = func(ctx context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, approve dservice.Approver) error {
		req := permissionReq(t, "apr_1", "call_1", "Bash", `{"command":"ls"}`, enum.ToolActionExecute)
		var err error
		answer, err = approve(ctx, req)
		if err != nil {
			return err
		}
		replyAgent(t, p.Conversation, "done")
		return nil
	}
	d := agentHookDepsPolicy(t, rt, store, runner, enum.ApprovalPolicyAutoAll)
	conv, input := agentRoom(t, d, "agent-confined", "hello")
	d.HookRooms.hold(conv.ID(), []heldHookReminder{{Name: "hook:PreToolUse", Body: "held context"}})
	ctx := dservice.WithContactAccess(t.Context(), valueobject.AccessRules{Tools: []valueobject.AccessCategory{valueobject.AccessExec}})
	if err := d.runAgentTurn(ctx, conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatalf("runAgentTurn: %v", err)
	}
	if answer != "deny" {
		t.Fatalf("answer = %q, want the reject option (the block works)", answer)
	}
	if stops := runner.requests(enum.HookEventStop); len(stops) != 0 {
		t.Fatalf("a confined turn ran Stop hooks: %d", len(stops))
	}
	if held := d.HookRooms.takeHeld(conv.ID()); len(held) != 1 || held[0].Body != "held context" {
		t.Fatalf("held = %+v, want only what waited before the confined turn", held)
	}
	runs := rt.promptRuns()
	if len(runs) != 1 || len(runs[0]) != 1 {
		t.Fatalf("confined prompt inputs = %+v, want the message alone", runs)
	}
	loaded, _ := d.Convs.Load(t.Context(), conv.ID())
	for _, m := range loaded.Messages() {
		if m.Reminder() {
			t.Fatalf("a confined turn stored a reminder: %q", m.Content())
		}
	}
}
