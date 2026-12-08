package wsconversation

import (
	"context"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// The fact a job publishes by turn id is the fact finish posts: both seal
// paths — a turn the hub admitted and one a room job opened — carry the same
// value to the finished hooks.
func TestPublishedFactReachesFinish(t *testing.T) {
	h := NewHub(t.Context(), nil)
	t.Cleanup(h.Shutdown)
	got := make(chan valueobject.TurnFact, 4)
	h.OnFinishedInOrder(func(_, _ string, _ valueobject.TurnOrigin, _ bool, _ error, fact valueobject.TurnFact) {
		got <- fact
	})
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}

	// A job-opened turn publishes its fact before it seals.
	_, seal, turnID := h.Open("c_fact", "send", origin)
	if seal == nil {
		t.Fatal("the hub refused a turn")
	}
	want := valueobject.TurnFact{Resolution: enum.TurnFactResolved, ProviderID: "p", ModelID: "m", Title: "Room"}
	if !h.PublishTurnFact(turnID, want) {
		t.Fatal("the hub refused a live turn's fact")
	}
	seal(true, nil)
	if fact := <-got; fact != want {
		t.Fatalf("finish carried %+v, want %+v", fact, want)
	}

	// A turn that never publishes keeps the admission default: the one
	// deliberate silence, factsLost false.
	_, seal, _ = h.Open("c_quiet", "send", origin)
	seal(true, nil)
	if fact := <-got; fact.Resolution != enum.TurnFactNoneBeforeLoad || fact.FactsLost {
		t.Fatalf("unpublished turn's fact = %+v; want none-before-load, not lost", fact)
	}
}

// A publish that finds its turn already sealed marks the held fact lost and
// answers false — the job logs and counts the miss, and the value the turn
// holds still stands: the listener never receives nothing.
func TestPublishAfterSealMarksFactsLost(t *testing.T) {
	h := NewHub(t.Context(), nil)
	t.Cleanup(h.Shutdown)
	_, seal, turnID := h.Open("c_late", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb})
	if seal == nil {
		t.Fatal("the hub refused a turn")
	}
	seal(true, nil)
	if h.PublishTurnFact(turnID, valueobject.TurnFact{Resolution: enum.TurnFactResolved, ProviderID: "p"}) {
		t.Fatal("a publish to a sealed turn reported success")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	tt := h.turns[turnID]
	if tt == nil {
		t.Fatal("the sealed turn was evicted before the late publish")
	}
	if !tt.fact.FactsLost {
		t.Fatalf("sealed fact = %+v; want factsLost", tt.fact)
	}
	if tt.fact.Resolution != enum.TurnFactNoneBeforeLoad {
		t.Fatalf("sealed fact resolution = %q; the held value must stand", tt.fact.Resolution)
	}
}

// A publish naming no turn at all is the same miss with nothing to mark.
func TestPublishToMissingTurnMisses(t *testing.T) {
	h := NewHub(t.Context(), nil)
	t.Cleanup(h.Shutdown)
	if h.PublishTurnFact("t_nobody", valueobject.TurnFact{Resolution: enum.TurnFactResolved}) {
		t.Fatal("a publish to no turn reported success")
	}
}

// The ordered hook's watchdog is a timer, not a post-hoc log: armed before
// the listener runs, it warns once — with the listener's identity, the room
// and kind, and the elapsed — while a slow call is still running, and a
// fast call never warns.
func TestOrderedFinishHookWarnsWhileTheListenerRuns(t *testing.T) {
	h := NewHub(t.Context(), nil)
	t.Cleanup(h.Shutdown)
	h.finishWarnAfter = 20 * time.Millisecond
	type warn struct {
		listener, convID, kind string
		elapsed                time.Duration
	}
	warned := make(chan warn, 2)
	h.onSlowFinish = func(listener, convID, kind string, elapsed time.Duration) {
		warned <- warn{listener, convID, kind, elapsed}
	}
	block := make(chan struct{})
	h.OnFinishedInOrder(func(convID, kind string, _ valueobject.TurnOrigin, _ bool, _ error, _ valueobject.TurnFact) {
		<-block
	})
	settle := func() {
		t.Helper()
		if !h.finished[0].settle(context.Background()) {
			t.Fatal("the ordered hook did not settle")
		}
	}
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}

	_, seal, _ := h.Open("c_slow", "send", origin)
	seal(true, nil)
	select {
	case w := <-warned:
		if w.convID != "c_slow" || w.kind != "send" || w.listener == "" || w.elapsed < 20*time.Millisecond {
			t.Fatalf("warn = %+v; want listener identity, room, kind, elapsed ≥ threshold", w)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a listener held past the threshold never warned")
	}
	close(block)
	settle()
	// The same listener, now fast: settle waits for the call to finish, so
	// any warn it earned already fired — the timer was stopped on return.
	_, seal, _ = h.Open("c_fast", "send", origin)
	seal(true, nil)
	settle()
	select {
	case w := <-warned:
		t.Fatalf("a fast listener warned: %+v", w)
	default:
	}
}

// afterText rides the published fact into the failed terminal — and only a
// real failure carries it: a cancellation keeps the flag off even when the
// fact says the turn had answered.
func TestFailedTerminalCarriesFactAfterText(t *testing.T) {
	h := newHub(t, stubSender{})
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}

	_, seal, turnID := h.Open("c_answered", "send", origin)
	if !h.PublishTurnFact(turnID, valueobject.TurnFact{Resolution: enum.TurnFactResolved, AfterText: true}) {
		t.Fatal("the hub refused the fact")
	}
	seal(true, apperror.New(500, "provider exploded", nil))
	tr := mustTurn(t, h, "c_answered")
	if tr.outcome == nil || tr.outcome.typ != "failed" || !tr.outcome.payload.AfterText {
		t.Fatalf("outcome = %+v; want failed with afterText", tr.outcome)
	}

	_, seal, turnID = h.Open("c_stopped", "send", origin)
	if !h.PublishTurnFact(turnID, valueobject.TurnFact{Resolution: enum.TurnFactResolved, AfterText: true}) {
		t.Fatal("the hub refused the fact")
	}
	seal(true, apperror.New(408, "turn canceled", nil))
	tr = mustTurn(t, h, "c_stopped")
	if tr.outcome == nil || tr.outcome.payload.AfterText {
		t.Fatalf("a canceled turn's outcome = %+v; want no afterText", tr.outcome)
	}
}
