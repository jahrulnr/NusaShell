package job

import (
	"fmt"
	"slices"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func liveToolCall(t *testing.T, id, name, input string) entity.ToolCall {
	t.Helper()
	tc, err := entity.NewToolCall(id, name, input, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	return tc
}

// With LiveActivity wired and nothing else subscribed — no socket handler,
// no surface — the tracker alone is the turn's subscriber, so the handler
// must exist anyway and the room's calls must read back while the turn runs.
func TestLiveActivityRecordsTheTurnsCalls(t *testing.T) {
	activity := NewLiveActivity()
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), LiveActivity: activity}

	handler, seal, turnID := liveTurn(d, "c_1", "send", valueobject.TurnOrigin{}, nil)
	if handler == nil {
		t.Fatal("live activity left a blind turn without a handler")
	}
	if turnID != "" {
		t.Fatalf("turn id = %q, want empty — the record mints none", turnID)
	}

	first := liveToolCall(t, "call-1", "exec", `{"command":"ls -la"}`)
	handler(event.NewToolCallEvent(first))
	calls := activity.Calls("c_1")
	if len(calls) != 1 {
		t.Fatalf("calls = %+v, want one pending entry", calls)
	}
	if calls[0].ID != "call-1" || calls[0].Name != "exec" || calls[0].Status != "pending" {
		t.Fatalf("call = %+v", calls[0])
	}
	if calls[0].Description != "Ran ls -la" {
		t.Fatalf("description = %q, want the bounded activity projection", calls[0].Description)
	}

	second := liveToolCall(t, "call-2", "read_file", `{"path":"/tmp/x"}`)
	handler(event.NewToolCallEvent(second))
	handler(event.NewToolResultEvent(first, false))
	handler(event.NewToolResultEvent(second, true))

	calls = activity.Calls("c_1")
	if len(calls) != 2 {
		t.Fatalf("calls = %+v, want both calls once each", calls)
	}
	if calls[0].ID != "call-1" || calls[0].Status != "completed" {
		t.Fatalf("first call = %+v, want completed in place", calls[0])
	}
	if calls[1].ID != "call-2" || calls[1].Status != "failed" {
		t.Fatalf("second call = %+v, want failed in place", calls[1])
	}

	seal(true, nil)
	if got := activity.Calls("c_1"); len(got) != 0 {
		t.Fatalf("after seal calls = %+v, want the room cleared", got)
	}
}

// The tracker observes ahead of the turn's own subscriber, which still
// receives every event unchanged.
func TestLiveActivityStillForwardsEveryEvent(t *testing.T) {
	activity := NewLiveActivity()
	var got []enum.TurnEventKind
	downstream := func(ev event.TurnEvent) { got = append(got, ev.Kind()) }

	handler, seal, _ := liveTurn(Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), LiveActivity: activity}, "c_1", "send", valueobject.TurnOrigin{}, downstream)
	tc := liveToolCall(t, "call-1", "exec", `{"command":"pwd"}`)
	handler(event.NewToolCallEvent(tc))
	handler(event.NewDeltaEvent("hi"))
	handler(event.NewToolResultEvent(tc, false))
	seal(true, nil)

	want := []enum.TurnEventKind{enum.TurnEventToolCall, enum.TurnEventDelta, enum.TurnEventToolResult}
	if !slices.Equal(got, want) {
		t.Fatalf("downstream saw %v, want %v", got, want)
	}
}

// A call's later frames — a re-announcement, an output chunk, a terminal
// result — refresh its one entry in place: metadata updates, order holds,
// and a settled status is never downgraded.
func TestLiveActivityRefreshesCallsInPlace(t *testing.T) {
	activity := NewLiveActivity()
	observe, end := activity.begin("c_1")
	defer end()

	observe(event.NewToolCallEvent(liveToolCall(t, "call-1", "exec", `{"command":"ls"}`)))
	observe(event.NewToolCallEvent(liveToolCall(t, "call-1", "exec_session", `{"command":"npm test","description":"run the suite"}`)))
	calls := activity.Calls("c_1")
	if len(calls) != 1 {
		t.Fatalf("calls = %+v — a re-announced call must not duplicate", calls)
	}
	if calls[0].Name != "exec_session" || calls[0].Description != "run the suite" {
		t.Fatalf("call = %+v, want refreshed metadata", calls[0])
	}

	// An output chunk can be a call's first event; it opens a pending entry.
	out := liveToolCall(t, "call-2", "read_file", `{"path":"/a"}`)
	observe(event.NewToolOutputEvent(out, "chunk"))
	observe(event.NewToolResultEvent(out, false))
	observe(event.NewToolCallEvent(liveToolCall(t, "call-2", "read_file", `{"path":"/b"}`)))

	calls = activity.Calls("c_1")
	if len(calls) != 2 {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[1].Status != "completed" || calls[1].Description != "Read /b" {
		t.Fatalf("call-2 = %+v — terminal status must survive a late refresh", calls[1])
	}
}

// Past the cap the oldest call is evicted: the record keeps the last
// liveActivityCap unique calls in first-observation order.
func TestLiveActivityKeepsTheLastTwelveCalls(t *testing.T) {
	activity := NewLiveActivity()
	observe, end := activity.begin("c_1")
	defer end()

	for i := 1; i <= liveActivityCap+1; i++ {
		observe(event.NewToolCallEvent(liveToolCall(t, fmt.Sprintf("call-%d", i), "exec", `{"command":"true"}`)))
	}
	calls := activity.Calls("c_1")
	if len(calls) != liveActivityCap {
		t.Fatalf("calls = %d, want the cap %d", len(calls), liveActivityCap)
	}
	for i, c := range calls {
		if want := fmt.Sprintf("call-%d", i+2); c.ID != want {
			t.Fatalf("calls[%d].ID = %q, want %q — oldest first, call-1 evicted", i, c.ID, want)
		}
	}
}

// Two turns can hold the room's slot at once only by accident of timing —
// workers never overlap jobs — but the record must still be exact: a new
// begin replaces the old record, and the old turn's late events and end
// can neither write into nor clear the new one's.
func TestLiveActivityIsolatesAnOlderTurn(t *testing.T) {
	activity := NewLiveActivity()
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), LiveActivity: activity}

	oldHandler, oldSeal, _ := liveTurn(d, "c_1", "send", valueobject.TurnOrigin{}, nil)
	newHandler, newSeal, _ := liveTurn(d, "c_1", "send", valueobject.TurnOrigin{}, nil)

	oldHandler(event.NewToolCallEvent(liveToolCall(t, "old-1", "exec", `{"command":"old"}`)))
	newHandler(event.NewToolCallEvent(liveToolCall(t, "new-1", "exec", `{"command":"new"}`)))
	oldSeal(true, nil)
	// The old turn is done for good: even a straggler event stays out.
	oldHandler(event.NewToolCallEvent(liveToolCall(t, "old-2", "exec", `{"command":"late"}`)))

	calls := activity.Calls("c_1")
	if len(calls) != 1 || calls[0].ID != "new-1" {
		t.Fatalf("calls = %+v, want only the newer turn's call", calls)
	}
	newSeal(true, nil)
	if got := activity.Calls("c_1"); len(got) != 0 {
		t.Fatalf("after the newer seal calls = %+v, want cleared", got)
	}
}
