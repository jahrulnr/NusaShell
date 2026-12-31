package job

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// steerCompCall is one Steer invocation the fake recorded: the input it
// carried and the app-context block the job attached, if any.
type steerCompCall struct {
	input      valueobject.UserInput
	appContext string
}

// steerCompRT is an AgentRuntime whose Prompt runs the test's promptFn on
// the job goroutine — the test drives OnStarted, steer submissions, and
// the reply from inside it — while Steer records each call and answers
// acceptance the way an admitted ACP steer does: delivered runs, true
// returns. steerFn overrides that answer for the refusal cases.
type steerCompRT struct {
	dservice.AgentRuntime
	mu       sync.Mutex
	promptFn func(p dservice.AgentPrompt) error
	calls    []steerCompCall
	steerFn  func(delivered func()) bool
	steered  chan struct{}
}

func (s *steerCompRT) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}

func (s *steerCompRT) Prompt(_ context.Context, p dservice.AgentPrompt, _ event.TurnEventHandler, _ dservice.Approver) error {
	if s.promptFn != nil {
		return s.promptFn(p)
	}
	return nil
}

func (s *steerCompRT) Steer(_ context.Context, _ string, in valueobject.UserInput, _ *entity.Message, appContext string, delivered func()) bool {
	s.mu.Lock()
	s.calls = append(s.calls, steerCompCall{input: in, appContext: appContext})
	s.mu.Unlock()
	select {
	case s.steered <- struct{}{}:
	default:
	}
	if s.steerFn != nil {
		return s.steerFn(delivered)
	}
	if delivered != nil {
		delivered()
	}
	return true
}

func (s *steerCompRT) Yield(context.Context, string) bool { return false }

func (s *steerCompRT) steerCalls() []steerCompCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]steerCompCall(nil), s.calls...)
}

// safeCompletions is the pending-completion store these tests drive from
// two goroutines — the job's prompt boundary and the steering loop — so
// every field sits under the mutex, and an acknowledgement drops the keys
// it names like the real sidecar does.
type safeCompletions struct {
	mu      sync.Mutex
	pending []dservice.Completion
	cleared [][]string
}

func (s *safeCompletions) setPending(list []dservice.Completion) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending = append([]dservice.Completion(nil), list...)
}

func (s *safeCompletions) PendingCompletions(string) []dservice.Completion {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]dservice.Completion(nil), s.pending...)
}

func (s *safeCompletions) AcknowledgeCompletions(_ string, list []dservice.Completion) {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(list))
	drop := make(map[string]bool, len(list))
	for _, c := range list {
		keys = append(keys, c.Key())
		drop[c.Key()] = true
	}
	s.cleared = append(s.cleared, keys)
	kept := s.pending[:0]
	for _, c := range s.pending {
		if !drop[c.Key()] {
			kept = append(kept, c)
		}
	}
	s.pending = kept
}

func (s *safeCompletions) WakeDone(string, []dservice.Completion) {}

func (s *safeCompletions) pendingCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pending)
}

func (s *safeCompletions) clearCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.cleared)
}

func steerCompDeps(t *testing.T, rt *steerCompRT, comp *safeCompletions) Deps {
	t.Helper()
	d := honestDeps(t, rt)
	d.Completions = comp
	return d
}

// waitSteered blocks until the fake's Steer recorded a call, so the test's
// prompt can finish only after the mid-turn delivery happened.
func (s *steerCompRT) waitSteered(t *testing.T) {
	t.Helper()
	select {
	case <-s.steered:
	case <-time.After(5 * time.Second):
		t.Fatal("the running turn never took the steer")
	}
}

func replyDone(t *testing.T, p dservice.AgentPrompt) {
	t.Helper()
	m, err := entity.NewMessage(enum.RoleAssistant, "done")
	if err != nil {
		t.Fatal(err)
	}
	m.SetFinishReason(enum.FinishReasonStop)
	p.Conversation.Append(m)
}

// harnessReminderLines counts the stored user lines that are harness
// context reminders — the shape a carried completion snapshot persists as.
func harnessReminderLines(t *testing.T, d Deps, convID, needle string) []entity.Message {
	t.Helper()
	loaded, err := d.Convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	var out []entity.Message
	for _, m := range loaded.Messages() {
		if m.Role() == enum.RoleUser && m.Reminder() && strings.Contains(m.Content(), needle) {
			out = append(out, m)
		}
	}
	return out
}

var steerCompPending = []dservice.Completion{{
	Source: "sidekick", ID: "c_side", Occurrence: "turn:t_1",
	Status: "completed", Detail: "conversationId c_side, reportSeq 9",
}}

// An owner steer into a live agent turn carries the room's unread finishes
// as app context on the same request — the reminder text is exactly the
// record a prompt boundary would render — and the accepted snapshot
// persists once as a harness line and acknowledges its keys after the
// turn saves. The owner's words ride untouched.
func TestAgentSteerCarriesPendingCompletions(t *testing.T) {
	comp := &safeCompletions{}
	rt := &steerCompRT{steered: make(chan struct{}, 4)}
	d := steerCompDeps(t, rt, comp)
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	conv, input := agentRoom(t, d, "room-steer-comp", "hello")

	var promptAnswer string
	rt.promptFn = func(p dservice.AgentPrompt) error {
		if p.Completions != nil {
			promptAnswer = p.Completions()
		}
		if p.OnStarted != nil {
			p.OnStarted()
		}
		comp.setPending(steerCompPending)
		if _, err := box.SubmitBefore(valueobject.UserInput{Text: "also this"}, 0, nil); err != nil {
			return err
		}
		rt.waitSteered(t)
		replyDone(t, p)
		return nil
	}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, box,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}

	// The prompt boundary ran while nothing was pending, so the steer is
	// the snapshot's only carrier.
	if promptAnswer != "" {
		t.Fatalf("prompt completions = %q, want empty — the steer must carry them", promptAnswer)
	}
	calls := rt.steerCalls()
	if len(calls) != 1 {
		t.Fatalf("steer calls = %d, want 1", len(calls))
	}
	want := entity.ReminderText(entity.RecordReminder(CompletionRecord, RenderCompletions(steerCompPending)))
	if calls[0].appContext != want {
		t.Fatalf("appContext = %q, want the completion reminder %q", calls[0].appContext, want)
	}
	if calls[0].input.Text != "also this" {
		t.Fatalf("steer input text = %q — the owner's words must ride untouched", calls[0].input.Text)
	}
	lines := harnessReminderLines(t, d, conv.ID(), "reportSeq 9")
	if len(lines) != 1 {
		t.Fatalf("harness reminder lines = %d, want exactly 1", len(lines))
	}
	if lines[0].UserType() != enum.LLMUserTypeHarness || lines[0].Content() != want {
		t.Fatalf("stored reminder = type %q content %q", lines[0].UserType(), lines[0].Content())
	}
	if comp.clearCount() != 1 || !slices.Equal(comp.cleared[0], []string{"sidekick\x00c_side\x00turn:t_1"}) {
		t.Fatalf("cleared = %v, want one acknowledgement of the carried keys", comp.cleared)
	}
	if comp.pendingCount() != 0 {
		t.Fatalf("pending = %d, want the carried records acknowledged", comp.pendingCount())
	}
}

// A steer the agent refuses keeps every pending record for the fallback —
// the follow-up prompt or the wake still reads them — and persists no
// reminder line for a delivery that never happened.
func TestAgentSteerRejectionKeepsCompletionsPending(t *testing.T) {
	comp := &safeCompletions{}
	rt := &steerCompRT{steered: make(chan struct{}, 4)}
	rt.steerFn = func(delivered func()) bool { return false }
	d := steerCompDeps(t, rt, comp)
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	conv, input := agentRoom(t, d, "room-steer-reject", "hello")

	comp.setPending(steerCompPending)
	prompts := 0
	rt.promptFn = func(p dservice.AgentPrompt) error {
		prompts++
		if p.OnStarted != nil {
			p.OnStarted()
		}
		if prompts == 1 {
			if _, err := box.SubmitBefore(valueobject.UserInput{Text: "also this"}, 0, nil); err != nil {
				return err
			}
			rt.waitSteered(t)
		}
		replyDone(t, p)
		return nil
	}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, box,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}

	calls := rt.steerCalls()
	if len(calls) != 1 {
		t.Fatalf("steer calls = %d, want 1", len(calls))
	}
	if !strings.Contains(calls[0].appContext, "reportSeq 9") {
		t.Fatalf("appContext = %q, want the pending snapshot offered", calls[0].appContext)
	}
	if comp.clearCount() != 0 {
		t.Fatalf("a refused steer acknowledged %v", comp.cleared)
	}
	if comp.pendingCount() != 1 {
		t.Fatalf("pending = %d, want the refused snapshot's records kept", comp.pendingCount())
	}
	if lines := harnessReminderLines(t, d, conv.ID(), "reportSeq 9"); len(lines) != 0 {
		t.Fatalf("a refused steer persisted %d reminder lines", len(lines))
	}
}

// A refused steer leaves the records pending, and the follow-up prompt the
// refused input becomes is the fallback carrier: when that prompt actually
// contains the claimed owner input it spends every fresh pending record —
// including one that landed after the turn-start snapshot — renders the
// kept record, and its success persists the same durable reminder and
// acknowledges.
func TestAgentFallbackPromptPersistsCompletionReminder(t *testing.T) {
	comp := &safeCompletions{}
	rt := &steerCompRT{steered: make(chan struct{}, 4)}
	rt.steerFn = func(delivered func()) bool { return false }
	d := steerCompDeps(t, rt, comp)
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	conv, input := agentRoom(t, d, "room-steer-fallback", "hello")

	prompts := 0
	var answers []string
	rt.promptFn = func(p dservice.AgentPrompt) error {
		prompts++
		if p.Completions != nil {
			answers = append(answers, p.Completions())
		}
		if p.OnStarted != nil {
			p.OnStarted()
		}
		if prompts == 1 {
			// The pending set lands after the turn-start snapshot and after
			// the prompt's read, so only an owner carrier could spend it —
			// the refused steer could not, but the follow-up prompt it
			// becomes does.
			comp.setPending(steerCompPending)
			if _, err := box.SubmitBefore(valueobject.UserInput{Text: "also this"}, 0, nil); err != nil {
				return err
			}
			rt.waitSteered(t)
		}
		replyDone(t, p)
		return nil
	}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, box,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
	if prompts != 2 {
		t.Fatalf("prompt calls = %d, want the refused steer to become one follow-up", prompts)
	}
	if len(answers) != 2 || answers[0] != "" || !strings.Contains(answers[1], "reportSeq 9") {
		t.Fatalf("completions answers = %q, want empty then the kept record", answers)
	}
	lines := harnessReminderLines(t, d, conv.ID(), "reportSeq 9")
	if len(lines) != 1 {
		t.Fatalf("harness reminder lines = %d, want exactly 1", len(lines))
	}
	if comp.clearCount() != 1 {
		t.Fatalf("cleared batches = %d, want one acknowledgement", comp.clearCount())
	}
	if comp.pendingCount() != 0 {
		t.Fatalf("pending = %d, want the fallback delivery acknowledged", comp.pendingCount())
	}
}

// Two owner steers in one turn cannot carry the same finish twice: the
// first accepted snapshot reserves its keys, so the second steer rides
// with no app context, one reminder line persists, and the keys clear once.
func TestAgentRepeatedSteersDoNotDuplicateCompletions(t *testing.T) {
	comp := &safeCompletions{}
	rt := &steerCompRT{steered: make(chan struct{}, 4)}
	d := steerCompDeps(t, rt, comp)
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	conv, input := agentRoom(t, d, "room-steer-twice", "hello")

	rt.promptFn = func(p dservice.AgentPrompt) error {
		if p.OnStarted != nil {
			p.OnStarted()
		}
		comp.setPending(steerCompPending)
		for _, text := range []string{"first steer", "second steer"} {
			if _, err := box.SubmitBefore(valueobject.UserInput{Text: text}, 0, nil); err != nil {
				return err
			}
		}
		for range 2 {
			rt.waitSteered(t)
		}
		replyDone(t, p)
		return nil
	}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, box,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}

	calls := rt.steerCalls()
	if len(calls) != 2 {
		t.Fatalf("steer calls = %d, want 2", len(calls))
	}
	want := entity.ReminderText(entity.RecordReminder(CompletionRecord, RenderCompletions(steerCompPending)))
	if calls[0].appContext != want {
		t.Fatalf("first steer appContext = %q, want the completion reminder", calls[0].appContext)
	}
	if calls[1].appContext != "" {
		t.Fatalf("second steer appContext = %q, want empty — the finish already has a carrier", calls[1].appContext)
	}
	if lines := harnessReminderLines(t, d, conv.ID(), "reportSeq 9"); len(lines) != 1 {
		t.Fatalf("harness reminder lines = %d, want exactly 1", len(lines))
	}
	if comp.clearCount() != 1 {
		t.Fatalf("cleared batches = %d, want one", comp.clearCount())
	}
	if comp.pendingCount() != 0 {
		t.Fatalf("pending = %d, want acknowledged", comp.pendingCount())
	}
}

// A turn that fails after an accepted steer keeps the receipt the steer
// already earned: the reminder line is durable and its records
// acknowledge, because the agent received them — a Continue must not
// deliver the same finish a second time.
func TestAgentFailedTurnKeepsDeliveredSteerReceipt(t *testing.T) {
	comp := &safeCompletions{}
	rt := &steerCompRT{steered: make(chan struct{}, 4)}
	d := steerCompDeps(t, rt, comp)
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	conv, input := agentRoom(t, d, "room-steer-fail", "hello")

	rt.promptFn = func(p dservice.AgentPrompt) error {
		if p.OnStarted != nil {
			p.OnStarted()
		}
		comp.setPending(steerCompPending)
		if _, err := box.SubmitBefore(valueobject.UserInput{Text: "also this"}, 0, nil); err != nil {
			return err
		}
		rt.waitSteered(t)
		return errors.New("agent exploded")
	}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, box,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err == nil {
		t.Fatal("the turn succeeded, want the agent's failure")
	}

	calls := rt.steerCalls()
	if len(calls) != 1 || !strings.Contains(calls[0].appContext, "reportSeq 9") {
		t.Fatalf("steer calls = %+v, want the completion snapshot offered", calls)
	}
	lines := harnessReminderLines(t, d, conv.ID(), "reportSeq 9")
	if len(lines) != 1 {
		t.Fatalf("harness reminder lines = %d, want the delivery record persisted", len(lines))
	}
	if comp.clearCount() != 1 || !slices.Equal(comp.cleared[0], []string{"sidekick\x00c_side\x00turn:t_1"}) {
		t.Fatalf("cleared = %v, want one acknowledgement of the delivered keys", comp.cleared)
	}
	if comp.pendingCount() != 0 {
		t.Fatalf("pending = %d, want the delivered records acknowledged", comp.pendingCount())
	}

	// The owner's Continue reads an empty pending set: nothing resends.
	reopened, err := d.Convs.Load(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	next, err := entity.NewMessage(enum.RoleUser, "carry on")
	if err != nil {
		t.Fatal(err)
	}
	reopened.Append(next)
	if err := d.Convs.Save(t.Context(), reopened); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Convs.AppendMessage(t.Context(), conv.ID(), next); err != nil {
		t.Fatal(err)
	}
	var continueAnswer string
	rt.promptFn = func(p dservice.AgentPrompt) error {
		if p.Completions != nil {
			continueAnswer = p.Completions()
		}
		replyDone(t, p)
		return nil
	}
	if err := d.runAgentTurn(t.Context(), conv.ID(), reopened, nil, next, nil, nil,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
	if continueAnswer != "" {
		t.Fatalf("continue's completions = %q, want empty — the steer already delivered them", continueAnswer)
	}
	if lines := harnessReminderLines(t, d, conv.ID(), "reportSeq 9"); len(lines) != 1 {
		t.Fatalf("harness reminder lines after continue = %d, want still exactly 1", len(lines))
	}
}

// A non-owner steer — a relayed prompt another thread sent — never
// carries completions: the snapshot belongs to the owner's own input.
func TestAgentNonOwnerSteerCarriesNoCompletions(t *testing.T) {
	comp := &safeCompletions{}
	rt := &steerCompRT{steered: make(chan struct{}, 4)}
	d := steerCompDeps(t, rt, comp)
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	conv, input := agentRoom(t, d, "room-steer-relay", "hello")

	relay := valueobject.NewRelay("c_pa", "hawk", "Lead")
	record, err := entity.NewUserMessage(valueobject.UserInput{Text: "verdict from PA", Relay: &relay})
	if err != nil {
		t.Fatal(err)
	}
	record.SetUserType(enum.LLMUserTypeRelay)
	record.SetRelay(relay)
	conv.Append(record)
	if _, err := d.Convs.AppendMessage(t.Context(), conv.ID(), record); err != nil {
		t.Fatal(err)
	}
	rt.promptFn = func(p dservice.AgentPrompt) error {
		if p.OnStarted != nil {
			p.OnStarted()
		}
		comp.setPending(steerCompPending)
		if _, err := box.SubmitBefore(valueobject.UserInput{Text: "verdict from PA", Relay: &relay}, 0, &record); err != nil {
			return err
		}
		rt.waitSteered(t)
		replyDone(t, p)
		return nil
	}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, box,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}

	calls := rt.steerCalls()
	if len(calls) != 1 {
		t.Fatalf("steer calls = %d, want 1", len(calls))
	}
	if calls[0].appContext != "" {
		t.Fatalf("relay steer appContext = %q, want empty — completions ride owner input only", calls[0].appContext)
	}
	if comp.clearCount() != 0 {
		t.Fatalf("cleared = %v, want nothing — no carrier took the records", comp.cleared)
	}
	if comp.pendingCount() != 1 {
		t.Fatalf("pending = %d, want the records kept for an owner carrier", comp.pendingCount())
	}
}

// A room whose completions are held for the owner gives them to no machine
// turn: the prompt of a non-owner turn reads none of them, and an owner
// steer the live window refused becomes the follow-up prompt — an owner
// carrier that renders the held record once and releases the hold on
// success.
func TestAgentHeldCompletionsRideRefusedOwnerSteer(t *testing.T) {
	comp := &safeCompletions{}
	rt := &steerCompRT{steered: make(chan struct{}, 4)}
	rt.steerFn = func(delivered func()) bool { return false }
	d := steerCompDeps(t, rt, comp)
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	conv, input := agentRoom(t, d, "room-held-owner-steer", "hello")

	// The room's last turn failed with a public error: its completions are
	// held for the owner until an owner carrier's turn completes.
	conv.Fail(valueobject.TurnFailure{Status: 500})
	if err := d.Convs.SaveOutcome(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	comp.setPending(steerCompPending)

	prompts := 0
	var answers []string
	rt.promptFn = func(p dservice.AgentPrompt) error {
		prompts++
		if p.Completions != nil {
			answers = append(answers, p.Completions())
		}
		if p.OnStarted != nil {
			p.OnStarted()
		}
		if prompts == 1 {
			if _, err := box.SubmitBefore(valueobject.UserInput{Text: "also this", Origin: enum.TurnOriginWeb}, 0, nil); err != nil {
				return err
			}
			rt.waitSteered(t)
		}
		replyDone(t, p)
		return nil
	}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, box,
		valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation}, ""); err != nil {
		t.Fatal(err)
	}
	if prompts != 2 {
		t.Fatalf("prompt calls = %d, want the refused steer to become one follow-up", prompts)
	}
	if len(answers) != 2 || answers[0] != "" || !strings.Contains(answers[1], "reportSeq 9") {
		t.Fatalf("completions answers = %q, want the machine prompt empty and the owner follow-up carrying the held record", answers)
	}
	if comp.pendingCount() != 0 {
		t.Fatalf("pending = %d, want the carried record acknowledged", comp.pendingCount())
	}
	info, err := d.Convs.Info(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if info.CompletionWakeHeld() {
		t.Fatal("the owner carrier's success left the hold standing")
	}
}

// The same held room answered by a contact's steer: the follow-up prompt is
// no owner carrier, so it reads none of the held records, acknowledges
// nothing, and the hold stands for the owner's own turn.
func TestAgentHeldCompletionsSkipContactSteer(t *testing.T) {
	comp := &safeCompletions{}
	rt := &steerCompRT{steered: make(chan struct{}, 4)}
	rt.steerFn = func(delivered func()) bool { return false }
	d := steerCompDeps(t, rt, comp)
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	conv, input := agentRoom(t, d, "room-held-contact-steer", "hello")

	conv.Fail(valueobject.TurnFailure{Status: 500})
	if err := d.Convs.SaveOutcome(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	comp.setPending(steerCompPending)

	prompts := 0
	var answers []string
	rt.promptFn = func(p dservice.AgentPrompt) error {
		prompts++
		if p.Completions != nil {
			answers = append(answers, p.Completions())
		}
		if p.OnStarted != nil {
			p.OnStarted()
		}
		if prompts == 1 {
			steer := valueobject.UserInput{
				Text:   "status?",
				Origin: enum.TurnOriginChannel,
				Chat:   chatOf("whatsapp", false, "contact-1", false),
			}
			if _, err := box.SubmitBefore(steer, 0, nil); err != nil {
				return err
			}
			rt.waitSteered(t)
		}
		replyDone(t, p)
		return nil
	}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, box,
		valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation}, ""); err != nil {
		t.Fatal(err)
	}
	if prompts != 2 {
		t.Fatalf("prompt calls = %d, want the refused steer to become one follow-up", prompts)
	}
	for i, answer := range answers {
		if strings.Contains(answer, "reportSeq 9") {
			t.Fatalf("prompt %d carried the held record %q — a contact steer is no owner carrier", i, answer)
		}
	}
	if comp.pendingCount() != 1 {
		t.Fatalf("pending = %d, want the held record kept", comp.pendingCount())
	}
	if comp.clearCount() != 0 {
		t.Fatalf("cleared = %v, want nothing acknowledged", comp.cleared)
	}
	info, err := d.Convs.Info(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if !info.CompletionWakeHeld() {
		t.Fatal("a non-owner turn released the hold")
	}
}

// An accepted owner steer whose turn then dies on a public 5xx is a failed
// turn, not an interrupted one: the runtime seals the steered fold as an
// assistant line stamped interrupted, but the error outranks that partial —
// the room records failed with the public status, raises the completion
// hold, and a finish landing afterwards stays pending for the owner's next
// carrier instead of waking on its own.
func TestAgentSteerThenUpstreamFailureHoldsCompletions(t *testing.T) {
	comp := &safeCompletions{}
	rt := &steerCompRT{steered: make(chan struct{}, 4)}
	d := steerCompDeps(t, rt, comp)
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	conv, input := agentRoom(t, d, "room-steer-fail", "hello")

	rt.promptFn = func(p dservice.AgentPrompt) error {
		if p.OnStarted != nil {
			p.OnStarted()
		}
		comp.setPending(steerCompPending)
		if _, err := box.SubmitBefore(valueobject.UserInput{Text: "also this"}, 0, nil); err != nil {
			return err
		}
		rt.waitSteered(t)
		// The shape the ACP runtime leaves when the prompt dies after an
		// accepted steer: the fold's assistant line is already stamped
		// interrupted. The public error must still win the terminal word.
		partial, err := entity.NewMessage(enum.RoleAssistant, "")
		if err != nil {
			return err
		}
		partial.SetFinishReason(enum.FinishReasonInterrupted)
		p.Conversation.Append(partial)
		return apperror.New(502, "upstream died", errors.New("boom"))
	}
	err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, box,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, "")
	if err == nil {
		t.Fatal("the failed prompt returned no error")
	}
	if got := apperror.As(err).StatusCode(); got != 502 {
		t.Fatalf("turn error status = %d, want 502", got)
	}
	if got := conv.Terminal(); got != "failed" {
		t.Fatalf("terminal = %q, want failed — an interrupted partial must not mask a public error", got)
	}
	failure, ok := conv.Failure()
	if !ok || failure.Status != 502 {
		t.Fatalf("stored failure = %+v ok=%v, want status 502", failure, ok)
	}
	if !conv.CompletionHeld() {
		t.Fatal("completion hold not raised on the public 5xx")
	}
	// The partial keeps its own finish reason — the precedence fix changes
	// the room's word, never the message the owner watched.
	for i := len(conv.Messages()) - 1; i >= 0; i-- {
		if m := conv.Messages()[i]; m.Role() == enum.RoleAssistant {
			if m.FinishReason() != enum.FinishReasonInterrupted {
				t.Fatalf("partial finish reason = %q, want interrupted preserved", m.FinishReason())
			}
			break
		}
	}
	// A finish landing after the failure stays pending: nothing in the job
	// drains it — the owner's resume or send is the only carrier left.
	comp.setPending([]dservice.Completion{{
		Source: "sidekick", ID: "c_side", Occurrence: "turn:t_2",
		Status: "completed", Detail: "conversationId c_side, reportSeq 10",
	}})
	if comp.pendingCount() != 1 {
		t.Fatalf("pending = %d, want the later finish held for an owner carrier", comp.pendingCount())
	}
}
