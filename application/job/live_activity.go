package job

import (
	"sync"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
)

// liveActivityCap bounds one live turn's retained tool calls — the window a
// cross-thread reader cares about, not a transcript.
const liveActivityCap = 12

// LiveToolCall is the metadata of one tool call a running turn made: enough
// for a reader to see what the turn is doing, never the call's input or
// output.
type LiveToolCall struct {
	ID          string
	Name        string
	Description string
	Status      string // "pending" | "completed" | "failed"
}

// LiveActivity retains the bounded tool-call progress of each room's active
// turn. application/job owns it because both turn runtimes — harness and
// ACP — stream their TurnEvents through the job layer, so one observer sees
// every call either way. A reader that needs "what is this turn doing right
// now" (a fusion sidekick_wait, say) reads Calls instead of re-deriving
// progress from stored history, which an agent turn only writes at its end.
//
// The record is callback-path state: agent runtimes call the observe
// handler from their own goroutines, so one mutex guards the whole map. It
// is a leaf lock — nothing under it calls a Conversation or domain method —
// and Calls copies out under the same lock, so a reader never aliases the
// record.
//
// A room's entry lives exactly as long as its turn: begin installs a fresh
// record (a new turn replaces any stale one), and the returned end removes
// the room's entry only while it still names that same record. A late end
// or event from an old turn can therefore never erase a newer turn's
// record, and end is idempotent — a second call finds the entry gone or
// replaced and does nothing.
type LiveActivity struct {
	mu    sync.Mutex
	turns map[string]*liveTurnActivity
}

// NewLiveActivity returns an empty registry.
func NewLiveActivity() *LiveActivity {
	return &LiveActivity{turns: map[string]*liveTurnActivity{}}
}

// Calls answers the room's active turn's calls, oldest first, as a copy —
// nil when no turn is recording.
func (a *LiveActivity) Calls(convID string) []LiveToolCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	turn := a.turns[convID]
	if turn == nil {
		return nil
	}
	out := make([]LiveToolCall, 0, len(turn.order))
	for _, id := range turn.order {
		out = append(out, turn.calls[id])
	}
	return out
}

// begin installs a fresh record for the room's new turn and answers the
// event observer that feeds it plus the end that retires it. Package job
// only: liveTurn is the one caller, on the job's own goroutine.
func (a *LiveActivity) begin(convID string) (event.TurnEventHandler, func()) {
	turn := &liveTurnActivity{calls: map[string]LiveToolCall{}}
	a.mu.Lock()
	a.turns[convID] = turn
	a.mu.Unlock()

	observe := func(ev event.TurnEvent) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.turns[convID] != turn {
			return // a newer turn owns the room's record now
		}
		turn.observe(ev)
	}
	end := func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.turns[convID] == turn {
			delete(a.turns, convID)
		}
	}
	return observe, end
}

// liveTurnActivity is one turn's record: its calls in first-observation
// order, upserted by call id so a re-announced or updated call refreshes in
// place instead of appending.
type liveTurnActivity struct {
	order []string
	calls map[string]LiveToolCall
}

// observe folds one turn event into the record. Only tool events carry
// anything worth keeping; every other kind returns before touching state.
func (t *liveTurnActivity) observe(ev event.TurnEvent) {
	switch ev.Kind() {
	case enum.TurnEventToolCall, enum.TurnEventToolOutput:
		// Call and output events refresh metadata and open a pending
		// entry when the call is first seen — an output chunk can beat
		// its call's announcement — and neither ever downgrades a
		// terminal status.
		t.record(ev.ToolCall(), "")
	case enum.TurnEventToolResult:
		status := "completed"
		if ev.ToolFailed() {
			status = "failed"
		}
		t.record(ev.ToolCall(), status)
	}
}

// record upserts the call's display metadata under its id, keeping
// first-observation order — updates never move an entry. status "" keeps
// an existing entry's status (a terminal verdict survives late call or
// output events) while a new entry always opens pending; a non-empty
// status is the tool_result's terminal word and settles the entry.
func (t *liveTurnActivity) record(tc entity.ToolCall, status string) {
	id := tc.ID()
	call, seen := t.calls[id]
	if !seen {
		call = LiveToolCall{ID: id, Status: "pending"}
		t.order = append(t.order, id)
		if len(t.order) > liveActivityCap {
			delete(t.calls, t.order[0])
			t.order = t.order[1:]
		}
	}
	if status != "" {
		call.Status = status
	}
	call.Name = tc.Name()
	call.Description = tc.Activity()
	t.calls[id] = call
}
