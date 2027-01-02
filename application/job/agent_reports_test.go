package job

import (
	"context"
	"errors"
	"fmt"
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
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	appserviceagent "github.com/jahrulnr/nusashell/infrastructure/service/agent"
)

// The agent's callback runs on the runtime's own goroutines; the room's
// aggregate belongs to the turn's goroutine for the whole turn. These tests
// pin that contract: the callback records the events that would write the
// room and the job replays them, in arrival order, when Prompt returns.

// promptStub is an AgentRuntime whose Prompt hands the test the whole
// AgentPrompt — the room included — so the test can watch what the callback
// did and did not write while the prompt ran.
type promptStub struct {
	dservice.AgentRuntime
	mu    sync.Mutex
	calls int
	fn    func(p dservice.AgentPrompt, n int, onEvent event.TurnEventHandler) error
}

func (s *promptStub) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}

func (s *promptStub) Prompt(_ context.Context, p dservice.AgentPrompt, onEvent event.TurnEventHandler, _ dservice.Approver) error {
	s.mu.Lock()
	n := s.calls
	s.calls++
	s.mu.Unlock()
	if s.fn == nil {
		return nil
	}
	return s.fn(p, n, onEvent)
}

func (s *promptStub) Steer(context.Context, string, valueobject.UserInput, *entity.Message, string, func()) bool {
	return false
}

func (s *promptStub) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// agentRoom builds a saved agent-bound conversation holding one user line —
// the room every runAgentTurn test starts from — and returns the line as
// the turn's input, as production hands it over.
func agentRoom(t *testing.T, d Deps, convID, text string) (*aggregate.Conversation, entity.Message) {
	t.Helper()
	conv, err := aggregate.NewConversation(convID)
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.BindAgent("claude"); err != nil {
		t.Fatal(err)
	}
	conv.SetWorkspace(t.TempDir())
	user, err := entity.NewMessage(enum.RoleUser, text)
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Convs.AppendMessage(t.Context(), convID, user); err != nil {
		t.Fatal(err)
	}
	return conv, user
}

func mustUsage(t *testing.T, input, cacheRead, cacheWrite, output int) valueobject.Usage {
	t.Helper()
	u, err := valueobject.NewUsage(input, cacheRead, cacheWrite, output)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func mustAgentContext(t *testing.T, used, size int) valueobject.AgentContext {
	t.Helper()
	c, err := valueobject.NewAgentContext(used, size, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The callback's three aggregate-bound events are recorded, not written:
// while Prompt runs the room still shows its pre-turn state, and the job's
// own goroutine replays them — usage summed, the last context and title
// reports winning — when Prompt returns.
func TestAgentTurnReportsWaitForPromptReturn(t *testing.T) {
	u := mustUsage(t, 10, 0, 0, 5)
	cSeed := mustAgentContext(t, 50, 200000)
	c1 := mustAgentContext(t, 100, 200000)
	c2 := mustAgentContext(t, 300, 200000)
	stub := &promptStub{}
	stub.fn = func(p dservice.AgentPrompt, _ int, on event.TurnEventHandler) error {
		on(event.NewFinishedEvent(enum.FinishReasonStop, u))
		on(event.NewContextEvent(c1))
		on(event.NewTitleEvent("first agent title"))
		on(event.NewContextEvent(c2))
		on(event.NewTitleEvent("second agent title"))
		conv := p.Conversation
		if got := conv.AgentContext(); got.Used() != cSeed.Used() {
			t.Errorf("mid-turn context used = %d, want the seeded %d", got.Used(), cSeed.Used())
		}
		if conv.Title() != "" {
			t.Errorf("mid-turn title = %q, want untouched", conv.Title())
		}
		if conv.Usage().Total() != 0 {
			t.Errorf("mid-turn usage = %d, want 0", conv.Usage().Total())
		}
		return nil
	}
	d := honestDeps(t, stub)
	conv, input := agentRoom(t, d, "room-guard", "hello")
	conv.SetAgentSession("sess-live")
	conv.ReportAgentContext(cSeed)
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
	if got := conv.Usage().Total(); got != u.Total() {
		t.Errorf("usage = %d, want %d", got, u.Total())
	}
	if got := conv.AgentContext(); got.Used() != c2.Used() {
		t.Errorf("context used = %d, want the last report %d", got.Used(), c2.Used())
	}
	if conv.Title() != "second agent title" {
		t.Errorf("title = %q, want the last report", conv.Title())
	}
}

// Every Prompt return replays the turn's records exactly once — a success,
// a plain failure, a canceled turn, and a rate limit that retries. The
// retried attempt finds the first attempt's reports already applied;
// nothing lands twice and nothing waits for a later persist.
func TestAgentTurnAppliesReportsOnEveryPromptReturn(t *testing.T) {
	usage := func(n int) valueobject.Usage { return mustUsage(t, 10*n, 0, 0, 5*n) }
	ctxReport := func(n int) valueobject.AgentContext { return mustAgentContext(t, 100*n, 200000) }
	report := func(on event.TurnEventHandler, n int) {
		on(event.NewFinishedEvent(enum.FinishReasonStop, usage(n)))
		on(event.NewContextEvent(ctxReport(n)))
		on(event.NewTitleEvent(fmt.Sprintf("agent title %d", n)))
	}
	wantRoom := func(t *testing.T, conv *aggregate.Conversation, usageTotal, contextUsed int, title string) {
		t.Helper()
		if got := conv.Usage().Total(); got != usageTotal {
			t.Errorf("usage = %d, want %d", got, usageTotal)
		}
		if got := conv.AgentContext().Used(); got != contextUsed {
			t.Errorf("context used = %d, want %d", got, contextUsed)
		}
		if conv.Title() != title {
			t.Errorf("title = %q, want %q", conv.Title(), title)
		}
	}

	t.Run("success", func(t *testing.T) {
		stub := &promptStub{}
		stub.fn = func(p dservice.AgentPrompt, _ int, on event.TurnEventHandler) error {
			p.Conversation.SetAgentSession("sess-1")
			report(on, 1)
			m, err := entity.NewMessage(enum.RoleAssistant, "agent reply")
			if err != nil {
				return err
			}
			m.SetFinishReason(enum.FinishReasonStop)
			p.Conversation.Append(m)
			return nil
		}
		d := honestDeps(t, stub)
		conv, input := agentRoom(t, d, "room-ok", "hello")
		if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
			t.Fatal(err)
		}
		wantRoom(t, conv, usage(1).Total(), ctxReport(1).Used(), "agent title 1")
	})

	t.Run("plain failure", func(t *testing.T) {
		stub := &promptStub{}
		stub.fn = func(p dservice.AgentPrompt, _ int, on event.TurnEventHandler) error {
			p.Conversation.SetAgentSession("sess-1")
			report(on, 1)
			return apperror.New(502, "agent turn failed", errors.New("the agent exploded"))
		}
		d := honestDeps(t, stub)
		conv, input := agentRoom(t, d, "room-fail", "hello")
		if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err == nil {
			t.Fatal("a failed prompt returned nil")
		}
		wantRoom(t, conv, usage(1).Total(), ctxReport(1).Used(), "agent title 1")
	})

	t.Run("canceled", func(t *testing.T) {
		stub := &promptStub{}
		ctx, cancel := context.WithCancel(t.Context())
		stub.fn = func(p dservice.AgentPrompt, _ int, on event.TurnEventHandler) error {
			p.Conversation.SetAgentSession("sess-1")
			report(on, 1)
			cancel()
			return apperror.New(408, "turn canceled", context.Canceled)
		}
		d := honestDeps(t, stub)
		conv, input := agentRoom(t, d, "room-cancel", "hello")
		if err := d.runAgentTurn(ctx, conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err == nil {
			t.Fatal("a canceled prompt returned nil")
		}
		wantRoom(t, conv, usage(1).Total(), ctxReport(1).Used(), "agent title 1")
	})

	t.Run("rate limit then success", func(t *testing.T) {
		shortenBackoff(t, time.Millisecond)
		stub := &promptStub{}
		stub.fn = func(p dservice.AgentPrompt, n int, on event.TurnEventHandler) error {
			p.Conversation.SetAgentSession("sess-1")
			if n > 0 {
				// The retried attempt opens on a room that already
				// carries the first attempt's reports — they were
				// applied when its Prompt returned, not stranded
				// for this attempt's persist.
				wantRoom(t, p.Conversation, usage(1).Total(), ctxReport(1).Used(), "agent title 1")
			}
			report(on, n+1)
			if n == 0 {
				return rateLimited("rate limit exceeded", 0)
			}
			return nil
		}
		d := honestDeps(t, stub)
		conv, input := agentRoom(t, d, "room-retry", "hello")
		if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
			t.Fatal(err)
		}
		if stub.callCount() != 2 {
			t.Fatalf("prompts = %d, want the limited call plus the retry", stub.callCount())
		}
		wantRoom(t, conv, usage(1).Total()+usage(2).Total(), ctxReport(2).Used(), "agent title 2")
	})
}

// A session the agent no longer has ends the turn the way it always did:
// the reports of that attempt still land — usage and the agent's title are
// facts about the room — while the context report, which described the dead
// session, is dropped with the handle. The terminal error keeps the same
// status and message the room saw before the ordering moved.
func TestAgentTurnSessionLostKeepsRoomAndFrame(t *testing.T) {
	a, err := aggregate.NewAgent("fake", "Fake", liveFake(t), nil, enum.ApprovalPolicyAutoAll)
	if err != nil {
		t.Fatal(err)
	}
	agents := repoagent.New(t.TempDir(), nil)
	if err := agents.Save(t.Context(), &a); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	conv, err := aggregate.NewConversation("lost-room")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.BindAgent(a.ID()); err != nil {
		t.Fatal(err)
	}
	conv.SetWorkspace(t.TempDir())
	conv.RestoreAgentTitle("Earlier agent title")
	conv.SetTitle("Earlier agent title")
	seed := mustUsage(t, 100, 20, 10, 40)
	conv.AddUsage(seed)
	user, err := entity.NewMessage(enum.RoleUser, "please run the session-lost-test scenario")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	if err := convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if _, err := convs.AppendMessage(t.Context(), conv.ID(), user); err != nil {
		t.Fatal(err)
	}
	rt := appserviceagent.New(appserviceagent.Options{ClientName: "nusashell-lost", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), Agents: agents, AgentRuntime: rt, Convs: convs}
	err = d.runAgentTurn(t.Context(), conv.ID(), conv, nil, user, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, "")
	if err == nil {
		t.Fatal("a lost session returned nil")
	}
	ae := apperror.As(err)
	if ae == nil || ae.StatusCode() != 502 || ae.Error() != "the agent lost this session" {
		t.Fatalf("terminal error = %v, want 502 \"the agent lost this session\"", err)
	}
	t.Logf("terminal frame: status=%d code=%q message=%q", ae.StatusCode(), ae.Code(), ae.Error())
	if !conv.AgentContext().IsZero() {
		t.Fatalf("context survived the lost session: %+v", conv.AgentContext())
	}
	if conv.AgentSession() != "" {
		t.Fatalf("agent session = %q, want cleared", conv.AgentSession())
	}
	if got := conv.Usage().Total(); got != seed.Total() {
		t.Fatalf("usage = %d, want the seeded %d", got, seed.Total())
	}
	if conv.Title() != "Session lost title" || conv.AgentTitle() != "Session lost title" {
		t.Fatalf("title = %q agent title = %q, want the agent's report kept", conv.Title(), conv.AgentTitle())
	}
}

// A turn whose agent reports usage, context and title persists all three:
// the replay lands before the room is saved, so a reload reads them back.
func TestAgentTurnPersistsUsageContextAndTitle(t *testing.T) {
	u := mustUsage(t, 12, 3, 2, 7)
	c := mustAgentContext(t, 640, 200000)
	stub := &promptStub{}
	stub.fn = func(p dservice.AgentPrompt, _ int, on event.TurnEventHandler) error {
		p.Conversation.SetAgentSession("sess-1")
		on(event.NewFinishedEvent(enum.FinishReasonStop, u))
		on(event.NewContextEvent(c))
		on(event.NewTitleEvent("persisted title"))
		m, err := entity.NewMessage(enum.RoleAssistant, "agent reply")
		if err != nil {
			return err
		}
		m.SetFinishReason(enum.FinishReasonStop)
		p.Conversation.Append(m)
		return nil
	}
	d := honestDeps(t, stub)
	conv, input := agentRoom(t, d, "room-persist", "hello")
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
	reloaded, err := d.Convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Usage().Total(); got != u.Total() {
		t.Errorf("persisted usage = %d, want %d", got, u.Total())
	}
	if got := reloaded.AgentContext(); got.Used() != c.Used() || got.Size() != c.Size() {
		t.Errorf("persisted context = %+v, want used %d size %d", got, c.Used(), c.Size())
	}
	if reloaded.Title() != "persisted title" {
		t.Errorf("persisted title = %q, want %q", reloaded.Title(), "persisted title")
	}
}

// The statistical half of the concurrency proof — a mechanism
// reproduction, not the guard (TestAgentTurnReportsWaitForPromptReturn is):
// the real runtime against the fake ACP binary, which reports context and
// title updates continuously from the moment the session opens — inside
// the window where the turn goroutine renders the prompt from the
// aggregate. Under -race a callback that writes the room fails here; one
// that only records passes. Measured: red on every one of 10 separate
// -count=1 runs against the pre-change code (DATA RACE in recap's
// ModelReplay read against ReportAgentContext/AdoptAgentTitle writes),
// green on 10 of 10 after.
func TestAgentTurnReportsNeverRaceTheRoom(t *testing.T) {
	a, err := aggregate.NewAgent("fake", "Fake", liveFake(t), nil, enum.ApprovalPolicyAutoAll)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_ACP_UPDATE_SPAM", "1")
	if err := a.SetEnv(map[string]string{"FAKE_ACP_UPDATE_SPAM": "env:FAKE_ACP_UPDATE_SPAM"}); err != nil {
		t.Fatal(err)
	}
	agents := repoagent.New(t.TempDir(), nil)
	if err := agents.Save(t.Context(), &a); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	conv, err := aggregate.NewConversation("race-room")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.BindAgent(a.ID()); err != nil {
		t.Fatal(err)
	}
	conv.SetWorkspace(t.TempDir())
	// A long room widens the render: the recap walks every message while
	// the agent's updates keep arriving.
	for i := range 300 {
		u, err := entity.NewMessage(enum.RoleUser, fmt.Sprintf("user message %d — please keep going with the work", i))
		if err != nil {
			t.Fatal(err)
		}
		reply, err := entity.NewMessage(enum.RoleAssistant, fmt.Sprintf("assistant reply %d — the work continues here", i))
		if err != nil {
			t.Fatal(err)
		}
		reply.SetFinishReason(enum.FinishReasonStop)
		conv.Append(u)
		conv.Append(reply)
	}
	input, err := entity.NewMessage(enum.RoleUser, "hello")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(input)
	if err := convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	rt := appserviceagent.New(appserviceagent.Options{ClientName: "nusashell-race", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), Agents: agents, AgentRuntime: rt, Convs: convs}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
}

// The agent turn binds the room's identity for the local-models-only gate
// exactly as runTurn does for provider turns: without it every agent turn
// reads as undeclared content and is refused while any project is on.
func TestAgentTurnBindsRoomIdentityForGate(t *testing.T) {
	var gotID, gotProject string
	var gotBound, gotProjectBound bool
	stub := &promptStub{}
	stub.fn = func(_ dservice.AgentPrompt, _ int, _ event.TurnEventHandler) error {
		return nil
	}
	// Wrap Prompt to capture the ctx — promptStub drops it, so observe via
	// a runtime that records before delegating.
	rec := &ctxRecordRuntime{stub: stub, id: &gotID, bound: &gotBound, project: &gotProject, projectBound: &gotProjectBound}
	d := honestDeps(t, rec)
	conv, input := agentRoom(t, d, "room-gate", "hello")
	if err := conv.SetProject("proj1"); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil, valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
	if !gotBound || gotID != conv.ID() {
		t.Fatalf("gate ctx conversation = %q bound=%v, want %q bound", gotID, gotBound, conv.ID())
	}
	if !gotProjectBound || gotProject != "proj1" {
		t.Fatalf("gate ctx project = %q bound=%v, want proj1 bound", gotProject, gotProjectBound)
	}
}

// ctxRecordRuntime captures the context Prompt receives, then delegates.
type ctxRecordRuntime struct {
	dservice.AgentRuntime
	stub                *promptStub
	id, project         *string
	bound, projectBound *bool
}

func (r *ctxRecordRuntime) Prompt(ctx context.Context, p dservice.AgentPrompt, onEvent event.TurnEventHandler, a dservice.Approver) error {
	*r.id = dservice.ConversationID(ctx)
	*r.bound = *r.id != ""
	*r.project, *r.projectBound = dservice.RoomProject(ctx)
	return r.stub.Prompt(ctx, p, onEvent, a)
}
