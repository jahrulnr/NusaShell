package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// failingConversations is the observer's whole view of the store. It fails
// every read, so a hook that reaches the store logs one failure line.
type failingConversations struct {
	drepo.Conversation
	loads int
}

func (f *failingConversations) Load(context.Context, string) (*aggregate.Conversation, error) {
	f.loads++
	return nil, errors.New("store down")
}

// The observe hook registers in every mode — the live mode read inside the
// observer is the gate. Off still returns the edit evidence, so a later
// switch to observe sees the rewrites recorded while it was off; the hook
// itself does nothing until the mode says observe.
func TestWireSkillObserveRegistersTheHookInEveryMode(t *testing.T) {
	for _, mode := range []string{"off", "observe", "suggest"} {
		var hooks []func(convID, kind string, origin valueobject.TurnOrigin, external bool, err error, _ valueobject.TurnFact)
		store := &failingConversations{}
		var buf bytes.Buffer
		edits := wireSkillObserve(func() string { return mode }, func(fn func(convID, kind string, origin valueobject.TurnOrigin, external bool, err error, _ valueobject.TurnFact)) {
			hooks = append(hooks, fn)
		}, store, slog.New(slog.NewTextHandler(&buf, nil)))
		if edits == nil || len(hooks) != 1 {
			t.Fatalf("%s: edit evidence %v and %d finished hooks; want evidence and one hook", mode, edits, len(hooks))
		}
		hooks[0]("room", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
		wantLoads := 0
		if mode == "observe" {
			wantLoads = 1
		}
		if store.loads != wantLoads {
			t.Fatalf("%s: the hook read the room %d times, want %d", mode, store.loads, wantLoads)
		}
	}
}

func TestWireSkillObserveOffDoesNoWork(t *testing.T) {
	var hooks []func(convID, kind string, origin valueobject.TurnOrigin, external bool, err error, _ valueobject.TurnFact)
	store := &failingConversations{}
	var buf bytes.Buffer
	edits := wireSkillObserve(func() string { return "off" }, func(fn func(convID, kind string, origin valueobject.TurnOrigin, external bool, err error, _ valueobject.TurnFact)) {
		hooks = append(hooks, fn)
	}, store, slog.New(slog.NewTextHandler(&buf, nil)))
	if edits == nil || len(hooks) != 1 {
		t.Fatalf("off: edit evidence %v and %d finished hooks; want evidence and one hook", edits, len(hooks))
	}
	hooks[0]("room", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	if store.loads != 0 {
		t.Fatalf("off read the room %d times, want none", store.loads)
	}
	if buf.Len() != 0 {
		t.Fatalf("off logged %q, want silence", buf.String())
	}
}

func TestWireSkillObserveFollowsTheLiveMode(t *testing.T) {
	mode := "off"
	var hooks []func(convID, kind string, origin valueobject.TurnOrigin, external bool, err error, _ valueobject.TurnFact)
	store := &failingConversations{}
	var buf bytes.Buffer
	wireSkillObserve(func() string { return mode }, func(fn func(convID, kind string, origin valueobject.TurnOrigin, external bool, err error, _ valueobject.TurnFact)) {
		hooks = append(hooks, fn)
	}, store, slog.New(slog.NewTextHandler(&buf, nil)))
	if len(hooks) != 1 {
		t.Fatalf("registered %d finished hooks, want one", len(hooks))
	}
	fire := func() {
		hooks[0]("room", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	}

	fire()
	if store.loads != 0 || buf.Len() != 0 {
		t.Fatalf("off: loads=%d log=%q, want neither", store.loads, buf.String())
	}
	mode = "observe"
	fire()
	if store.loads != 1 {
		t.Fatalf("observe: the hook read the room %d times, want once", store.loads)
	}
	if out := buf.String(); strings.Count(out, "\n") != 1 || !strings.Contains(out, "msg=skill_observe_failed conv=room") {
		t.Fatalf("the hook logged %q, want one skill_observe_failed line", out)
	}
	mode = "suggest"
	buf.Reset()
	fire()
	if store.loads != 1 || buf.Len() != 0 {
		t.Fatalf("suggest: loads=%d log=%q, want neither", store.loads, buf.String())
	}
}

// The review room's surface binds by the room's own mark: a conversation
// carrying reviewOf gets the read-and-manage tool set and the pass's
// compaction budget; every other room — and a nil one — stays unbound.
// The step cap is no override: review turns run under the shared
// conversation.max_turn_steps like every other turn.
func TestReviewResolversBindOnlyMarkedRooms(t *testing.T) {
	allow := roomToolAllowlister(func() bool { return true })
	live := func() (config.Config, error) {
		var c config.Config
		c.Skills.Review.BudgetPercent = 42
		return c, nil
	}
	limits := reviewTurnLimiter(live)
	review, err := aggregate.NewConversation("c_review")
	if err != nil {
		t.Fatal(err)
	}
	if err := review.SetReviewOf("conv:c_src"); err != nil {
		t.Fatal(err)
	}
	plain, err := aggregate.NewConversation("c_plain")
	if err != nil {
		t.Fatal(err)
	}

	names, ok := allow(review)
	if !ok || !slices.Equal(names, dservice.ReviewRoomTools) {
		t.Fatalf("allowlist for a review room = %v ok=%v, want ReviewRoomTools", names, ok)
	}
	if l, ok := limits(review); !ok || l.MaxSteps != 0 || l.CompactBudgetPct != 42 {
		t.Fatalf("turn limits for a review room = %+v ok=%v, want only the compaction budget bound", l, ok)
	}
	if _, ok := allow(plain); ok {
		t.Fatal("an ordinary room got the review allowlist")
	}
	if _, ok := limits(plain); ok {
		t.Fatal("an ordinary room got the review turn limits")
	}
	if _, ok := allow(nil); ok {
		t.Fatal("a nil room got the review allowlist")
	}
}
