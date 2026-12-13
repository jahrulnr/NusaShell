package appconversation

import (
	"fmt"
	"sync"
	"testing"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// followSurface is a TurnSurface that records each opened turn's kind and
// origin and signals on the job's seal — the moment the follow job has
// fully finished, outcome restore included.
type followSurface struct {
	mu     sync.Mutex
	seq    int
	opens  []followOpen
	facts  []valueobject.TurnFact
	sealed chan string
}

type followOpen struct {
	kind   string
	origin valueobject.TurnOrigin
}

func (s *followSurface) Open(_ string, kind string, origin valueobject.TurnOrigin) (event.TurnEventHandler, func(bool, error), string) {
	s.mu.Lock()
	s.seq++
	id := fmt.Sprintf("t_follow_%d", s.seq)
	s.opens = append(s.opens, followOpen{kind: kind, origin: origin})
	s.mu.Unlock()
	return func(event.TurnEvent) {}, func(bool, error) { s.sealed <- id }, id
}

func (s *followSurface) PublishTurnFact(_ string, fact valueobject.TurnFact) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.facts = append(s.facts, fact)
	return true
}

func (s *followSurface) opensOf(kind string) []followOpen {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []followOpen
	for _, o := range s.opens {
		if o.kind == kind {
			out = append(out, o)
		}
	}
	return out
}

func (s *followSurface) factCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.facts)
}

// OnAgentRun posts one follow job through the room's ordinary queue: the
// runtime's held run becomes an assistant message recorded under the
// agent origin, journaled as a follow turn.
func TestOnAgentRunFollowsHeldRun(t *testing.T) {
	app, rt, _ := agentFixture(t, enum.ApprovalPolicyAutoAll)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_follow", "", "", "look around", nil, appjob.SendOptions{Agent: "fake"}, nil); err != nil {
		t.Fatal(err)
	}
	surface := &followSurface{sealed: make(chan string, 4)}
	app.UseTurnSurface(surface)
	rt.mu.Lock()
	rt.followText = "the background job finished"
	rt.mu.Unlock()

	app.OnAgentRun("c_follow")
	<-surface.sealed

	rt.mu.Lock()
	follows := rt.follows
	rt.mu.Unlock()
	if follows != 1 {
		t.Fatalf("Follow ran %d times, want once", follows)
	}
	opens := surface.opensOf("follow")
	if len(opens) != 1 || opens[0].origin.Kind != enum.TurnOriginAgent {
		t.Fatalf("follow opens = %+v, want one agent-origin turn", opens)
	}
	if got := surface.factCount(); got != 1 {
		t.Fatalf("facts published = %d, want the follow's one", got)
	}
	msgs, err := app.History(ctx, "c_follow", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 || msgs[2].Role() != enum.RoleAssistant || msgs[2].Content() != "the background job finished" {
		t.Fatalf("history = %+v", msgs)
	}
}

// A follow that finds no held run leaves the room exactly as it stood: no
// appended line, no outcome written, and no fact a listener could announce.
func TestOnAgentRunWithNothingHeldLeavesNoTrace(t *testing.T) {
	app, rt, _ := agentFixture(t, enum.ApprovalPolicyAutoAll)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_idle", "", "", "look around", nil, appjob.SendOptions{Agent: "fake"}, nil); err != nil {
		t.Fatal(err)
	}
	surface := &followSurface{sealed: make(chan string, 4)}
	app.UseTurnSurface(surface)
	before, err := app.History(ctx, "c_idle", 0, 10)
	if err != nil {
		t.Fatal(err)
	}

	app.OnAgentRun("c_idle")
	<-surface.sealed

	rt.mu.Lock()
	follows := rt.follows
	rt.mu.Unlock()
	if follows != 1 {
		t.Fatalf("Follow ran %d times, want once", follows)
	}
	if got := surface.factCount(); got != 0 {
		t.Fatalf("a follow that did nothing published %d facts", got)
	}
	after, err := app.History(ctx, "c_idle", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("history grew from %d to %d messages", len(before), len(after))
	}
	conv, err := app.deps.Convs.Load(ctx, "c_idle")
	if err != nil {
		t.Fatal(err)
	}
	if conv.Terminal() != "completed" {
		t.Fatalf("terminal = %q, want the send's completed restored", conv.Terminal())
	}
	if _, ok := conv.Failure(); ok {
		t.Fatal("a follow that did nothing recorded a failure")
	}
	if _, ok := conv.Interruption(); ok {
		t.Fatal("a follow that did nothing recorded an interruption")
	}
}

// An agent-origin turn is a machine turn the owner never asked for: like a
// completion wake it must not reset the machine-turn budget.
func TestAgentFollowDoesNotResetMachineTurnBudget(t *testing.T) {
	app, rt, _ := agentFixture(t, enum.ApprovalPolicyAutoAll)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_budget", "", "", "look around", nil, appjob.SendOptions{Agent: "fake"}, nil); err != nil {
		t.Fatal(err)
	}
	surface := &followSurface{sealed: make(chan string, 4)}
	app.UseTurnSurface(surface)
	rt.mu.Lock()
	rt.followText = "done"
	rt.mu.Unlock()
	app.mu.Lock()
	app.machineTurns["c_budget"] = maxMachineTurns
	app.mu.Unlock()

	app.OnAgentRun("c_budget")
	<-surface.sealed

	app.mu.Lock()
	got := app.machineTurns["c_budget"]
	app.mu.Unlock()
	if got != maxMachineTurns {
		t.Fatalf("machine turn budget = %d after an agent follow, want %d untouched", got, maxMachineTurns)
	}
}
