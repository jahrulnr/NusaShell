package job

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// claimOnceQueue lets an input's first durable claim succeed and every
// later one report the acceptance gone — the deterministic stand-in for
// "the owner withdrew the input between the refused steer and the
// follow-up claim that would have made it an owner carrier".
type claimOnceQueue struct {
	drepo.InputQueue
	mu      sync.Mutex
	claimed map[string]int
}

func (q *claimOnceQueue) Claim(_ context.Context, inputID, _ string, _ time.Time) (entity.AcceptedInput, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.claimed == nil {
		q.claimed = map[string]int{}
	}
	q.claimed[inputID]++
	if q.claimed[inputID] > 1 {
		return entity.AcceptedInput{}, fmt.Errorf("%w: recalled", entity.ErrInputTransition)
	}
	return entity.AcceptedInput{}, nil
}

func (q *claimOnceQueue) ReleaseClaim(context.Context, string, string) error { return nil }

func (q *claimOnceQueue) MarkPersisted(context.Context, string, time.Time) error { return nil }

// A confined turn is never a completion carrier: it is handed no
// completions closure at all, an owner-looking steer rides with no app
// context, and the turn's success releases nothing — the held records
// stay pending for a turn that can show them.
func TestConfinedAgentTurnNeverCarriesCompletions(t *testing.T) {
	comp := &safeCompletions{}
	rt := &steerCompRT{steered: make(chan struct{}, 4)}
	d := steerCompDeps(t, rt, comp)
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	conv, input := agentRoom(t, d, "room-confined-comp", "hello")

	conv.Fail(valueobject.TurnFailure{Status: 500})
	if err := d.Convs.SaveOutcome(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	comp.setPending(steerCompPending)

	var completionsSet bool
	rt.promptFn = func(p dservice.AgentPrompt) error {
		completionsSet = p.Completions != nil
		if p.OnStarted != nil {
			p.OnStarted()
		}
		if _, err := box.SubmitBefore(valueobject.UserInput{Text: "also this", Origin: enum.TurnOriginWeb}, 0, nil); err != nil {
			return err
		}
		rt.waitSteered(t)
		replyDone(t, p)
		return nil
	}
	// Even marked as the owner's own act, a confined turn carries nothing.
	rules := valueobject.AccessRules{Runtimes: []enum.Runtime{enum.RuntimeAgent}}
	ctx := withOwnerCarrier(dservice.WithContactAccess(t.Context(), rules), true)
	if err := d.runAgentTurn(ctx, conv.ID(), conv, nil, input, nil, box,
		valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation}, ""); err != nil {
		t.Fatal(err)
	}

	if completionsSet {
		t.Fatal("a confined turn was handed a completions closure")
	}
	calls := rt.steerCalls()
	if len(calls) != 1 {
		t.Fatalf("steer calls = %d, want 1", len(calls))
	}
	if calls[0].appContext != "" {
		t.Fatalf("confined steer appContext = %q, want empty — no completion rides it", calls[0].appContext)
	}
	if comp.pendingCount() != 1 || comp.clearCount() != 0 {
		t.Fatalf("pending = %d cleared = %v, want the held record untouched", comp.pendingCount(), comp.cleared)
	}
	if lines := harnessReminderLines(t, d, conv.ID(), "reportSeq 9"); len(lines) != 0 {
		t.Fatalf("confined turn persisted %d reminder lines", len(lines))
	}
	info, err := d.Convs.Info(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if !info.CompletionWakeHeld() {
		t.Fatal("a confined turn released the completion hold")
	}
}

// A completion that lands after the turn went running is not the turn's
// to spend: the prompt reads only the turn-start snapshot, so the record
// stays pending — unrendered, unacknowledged — until the next turn's own
// snapshot picks it up and delivers it exactly once.
func TestAgentPromptReadsOnlyTheTurnStartSnapshot(t *testing.T) {
	comp := &safeCompletions{}
	rt := &steerCompRT{steered: make(chan struct{}, 4)}
	d := steerCompDeps(t, rt, comp)
	conv, input := agentRoom(t, d, "room-late-comp", "hello")

	var firstAnswer string
	prompts := 0
	rt.promptFn = func(p dservice.AgentPrompt) error {
		prompts++
		if prompts == 1 {
			// The finish lands inside the running window — after the
			// turn-start snapshot, before the prompt's read.
			comp.setPending(steerCompPending)
			if p.Completions != nil {
				firstAnswer = p.Completions()
			}
		}
		if p.OnStarted != nil {
			p.OnStarted()
		}
		replyDone(t, p)
		return nil
	}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, nil,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
	if prompts != 1 {
		t.Fatalf("prompts = %d, want 1", prompts)
	}
	if firstAnswer != "" {
		t.Fatalf("first prompt completions = %q, want empty — the late record is not this turn's", firstAnswer)
	}
	if comp.pendingCount() != 1 || comp.clearCount() != 0 {
		t.Fatalf("pending = %d cleared = %v, want the late record kept", comp.pendingCount(), comp.cleared)
	}
	if lines := harnessReminderLines(t, d, conv.ID(), "reportSeq 9"); len(lines) != 0 {
		t.Fatalf("the turn persisted %d reminder lines for a record it never showed", len(lines))
	}

	// The owner's next turn snapshots the record as pending and delivers
	// it once — the same durable reminder and acknowledgement a prompt
	// boundary always produced.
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
	var secondAnswer string
	rt.promptFn = func(p dservice.AgentPrompt) error {
		if p.Completions != nil {
			secondAnswer = p.Completions()
		}
		replyDone(t, p)
		return nil
	}
	if err := d.runAgentTurn(t.Context(), conv.ID(), reopened, nil, next, nil, nil,
		valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(secondAnswer, "reportSeq 9") {
		t.Fatalf("second prompt completions = %q, want the kept record", secondAnswer)
	}
	if comp.pendingCount() != 0 {
		t.Fatalf("pending = %d, want the delivered record acknowledged", comp.pendingCount())
	}
	if comp.clearCount() != 1 {
		t.Fatalf("cleared batches = %d, want one acknowledgement", comp.clearCount())
	}
	if lines := harnessReminderLines(t, d, conv.ID(), "reportSeq 9"); len(lines) != 1 {
		t.Fatalf("harness reminder lines = %d, want exactly 1", len(lines))
	}
}

// An owner steer the runtime truly accepts is the carrier: the newly
// arrived finish folds into the same request as app context, the accepted
// snapshot acknowledges once, and the turn's success releases the hold —
// the machine turn's own start earned none of it.
func TestAgentAcceptedOwnerSteerReleasesHeldCompletions(t *testing.T) {
	comp := &safeCompletions{}
	rt := &steerCompRT{steered: make(chan struct{}, 4)}
	d := steerCompDeps(t, rt, comp)
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	conv, input := agentRoom(t, d, "room-held-accepted-steer", "hello")

	conv.Fail(valueobject.TurnFailure{Status: 500})
	if err := d.Convs.SaveOutcome(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	rt.promptFn = func(p dservice.AgentPrompt) error {
		if p.OnStarted != nil {
			p.OnStarted()
		}
		// The finish lands mid-turn; only the accepted steer may carry it.
		comp.setPending(steerCompPending)
		if _, err := box.SubmitBefore(valueobject.UserInput{Text: "also this", Origin: enum.TurnOriginWeb}, 0, nil); err != nil {
			return err
		}
		rt.waitSteered(t)
		replyDone(t, p)
		return nil
	}
	if err := d.runAgentTurn(t.Context(), conv.ID(), conv, nil, input, nil, box,
		valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation}, ""); err != nil {
		t.Fatal(err)
	}

	calls := rt.steerCalls()
	if len(calls) != 1 {
		t.Fatalf("steer calls = %d, want 1", len(calls))
	}
	if !strings.Contains(calls[0].appContext, "reportSeq 9") {
		t.Fatalf("steer appContext = %q, want the newly arrived completion", calls[0].appContext)
	}
	if comp.pendingCount() != 0 || comp.clearCount() != 1 {
		t.Fatalf("pending = %d cleared = %v, want the carried record acknowledged once", comp.pendingCount(), comp.cleared)
	}
	if lines := harnessReminderLines(t, d, conv.ID(), "reportSeq 9"); len(lines) != 1 {
		t.Fatalf("harness reminder lines = %d, want exactly 1", len(lines))
	}
	info, err := d.Convs.Info(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if info.CompletionWakeHeld() {
		t.Fatal("the accepted owner steer's success left the hold standing")
	}
}

// A refused owner steer is no carrier, and one withdrawn before the
// follow-up claim is no carrier either: the turn's success releases
// nothing, the held record stays pending, and no reminder pretends the
// agent saw it.
func TestAgentWithdrawnOwnerSteerKeepsCompletionHold(t *testing.T) {
	comp := &safeCompletions{}
	rt := &steerCompRT{steered: make(chan struct{}, 4)}
	rt.steerFn = func(delivered func()) bool { return false }
	d := steerCompDeps(t, rt, comp)
	d.Inputs = &claimOnceQueue{}
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	conv, input := agentRoom(t, d, "room-withdrawn-steer", "hello")

	conv.Fail(valueobject.TurnFailure{Status: 500})
	if err := d.Convs.SaveOutcome(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	comp.setPending(steerCompPending)

	prompts := 0
	rt.promptFn = func(p dservice.AgentPrompt) error {
		prompts++
		if p.OnStarted != nil {
			p.OnStarted()
		}
		if prompts == 1 {
			// The live claim succeeds; the owner withdraws the input
			// before the refused steer's follow-up claim reaches it.
			if _, err := box.SubmitBefore(valueobject.UserInput{
				Text: "also this", Origin: enum.TurnOriginWeb, InputID: "in-steer1",
			}, 0, nil); err != nil {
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

	if prompts != 1 {
		t.Fatalf("prompts = %d, want 1 — the withdrawn input became no follow-up", prompts)
	}
	calls := rt.steerCalls()
	if len(calls) != 1 {
		t.Fatalf("steer calls = %d, want 1", len(calls))
	}
	if !strings.Contains(calls[0].appContext, "reportSeq 9") {
		t.Fatalf("steer appContext = %q, want the pending snapshot offered", calls[0].appContext)
	}
	if comp.pendingCount() != 1 || comp.clearCount() != 0 {
		t.Fatalf("pending = %d cleared = %v, want the refused snapshot's records kept", comp.pendingCount(), comp.cleared)
	}
	if lines := harnessReminderLines(t, d, conv.ID(), "reportSeq 9"); len(lines) != 0 {
		t.Fatalf("a steer that never delivered persisted %d reminder lines", len(lines))
	}
	info, err := d.Convs.Info(t.Context(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if !info.CompletionWakeHeld() {
		t.Fatal("a refused-then-withdrawn steer released the completion hold")
	}
}

// Owner-carrier status is per-prompt, not per-turn: an accepted owner
// steer makes the turn an owner carrier, but a later follow-up prompt
// that carries no owner input still spends only the turn-start snapshot.
// A finish that landed mid-turn stays pending for the wake — the earlier
// owner steer does not leak its privilege into an unrelated prompt.
func TestAgentNonOwnerFollowUpLeavesLateCompletionsPending(t *testing.T) {
	comp := &safeCompletions{}
	rt := &steerCompRT{steered: make(chan struct{}, 4)}
	// The owner's live steer is accepted; the contact's is refused and
	// becomes the follow-up prompt.
	steerCalls := 0
	rt.steerFn = func(delivered func()) bool {
		steerCalls++
		if steerCalls == 1 {
			if delivered != nil {
				delivered()
			}
			return true
		}
		return false
	}
	d := steerCompDeps(t, rt, comp)
	box := NewSteeringInput()
	box.bindGate(func(valueobject.UserInput) bool { return true })
	conv, input := agentRoom(t, d, "room-late-nonowner", "hello")

	prompts := 0
	var answers []string
	rt.promptFn = func(p dservice.AgentPrompt) error {
		prompts++
		if prompts == 2 {
			// The finish lands inside the follow-up prompt's window —
			// after the turn-start snapshot, before its read.
			comp.setPending(steerCompPending)
		}
		if p.Completions != nil {
			answers = append(answers, p.Completions())
		}
		if p.OnStarted != nil {
			p.OnStarted()
		}
		if prompts == 1 {
			if _, err := box.SubmitBefore(valueobject.UserInput{Text: "owner steer", Origin: enum.TurnOriginWeb}, 0, nil); err != nil {
				return err
			}
			rt.waitSteered(t)
			if _, err := box.SubmitBefore(valueobject.UserInput{
				Text: "status?", Origin: enum.TurnOriginChannel,
				Chat: chatOf("whatsapp", false, "contact-1", false),
			}, 0, nil); err != nil {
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
		t.Fatalf("prompts = %d, want the refused contact steer to become one follow-up", prompts)
	}
	if len(answers) != 2 || answers[0] != "" || answers[1] != "" {
		t.Fatalf("completions answers = %q, want both empty — the non-owner follow-up may not spend the late record", answers)
	}
	calls := rt.steerCalls()
	if len(calls) != 2 {
		t.Fatalf("steer calls = %d, want 2", len(calls))
	}
	for i, c := range calls {
		if c.appContext != "" {
			t.Fatalf("steer call %d appContext = %q, want empty — no completion had a carrier yet", i, c.appContext)
		}
	}
	if comp.pendingCount() != 1 || comp.clearCount() != 0 {
		t.Fatalf("pending = %d cleared = %v, want the late record kept for the wake", comp.pendingCount(), comp.cleared)
	}
	if lines := harnessReminderLines(t, d, conv.ID(), "reportSeq 9"); len(lines) != 0 {
		t.Fatalf("harness reminder lines = %d, want none — the agent was never shown the record", len(lines))
	}
}
