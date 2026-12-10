package agent

import (
	"context"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
)

// An ACP tool call keeps the agent's title and kind beside a machine identity:
// the name the agent reports when it reports one, else its ACP kind — and the
// activity line falls back to the raw input when the title only names the kind
// of action, with the verb that kind carries.
func TestDelegatedCallNameTitleAndActivity(t *testing.T) {
	var events []event.TurnEvent
	sink := newTurnSink(context.Background(), func(ev event.TurnEvent) { events = append(events, ev) }, nil)

	sink.update(usageUpdate(t, `{"sessionUpdate":"tool_call","toolCallId":"c1","title":"Read file","kind":"read","status":"in_progress","rawInput":{"file_path":"/x"}}`))
	sink.update(usageUpdate(t, `{"sessionUpdate":"tool_call","toolCallId":"c2","name":"grep_search","title":"Searched the tree","kind":"search","status":"in_progress","rawInput":{"pattern":"TODO"}}`))
	sink.update(usageUpdate(t, `{"sessionUpdate":"tool_call","toolCallId":"c3","title":"Ran grep","kind":"other","status":"in_progress"}`))
	sink.update(usageUpdate(t, `{"sessionUpdate":"tool_call","toolCallId":"c4","title":"grep TODO in api/","kind":"search","status":"in_progress","rawInput":{"pattern":"TODO"}}`))
	// An agent that reports a machine name with a generic title: the kind is
	// what keeps the read comparable with the API tool of the same name.
	sink.update(usageUpdate(t, `{"sessionUpdate":"tool_call","toolCallId":"c5","name":"read_file","title":"Read file","kind":"read","status":"in_progress","rawInput":{"path":"/y.go"}}`))

	// A title made only of words names the kind of action ("Read file"), so a
	// salient input or the title itself carries the description; a title with
	// specifics in it wins outright.
	want := map[string]struct{ name, title, kind, activity string }{
		"c1": {"read", "Read file", "read", "Read /x"},
		"c2": {"grep_search", "Searched the tree", "search", "Searched TODO"},
		"c3": {"other", "Ran grep", "other", "Ran grep"},
		"c4": {"search", "grep TODO in api/", "search", "grep TODO in api/"},
		"c5": {"read_file", "Read file", "read", "Read /y.go"},
	}
	if len(events) != len(want) {
		t.Fatalf("events = %d, want one call each", len(events))
	}
	for _, ev := range events {
		if ev.Kind() != enum.TurnEventToolCall {
			t.Fatalf("event kind = %v", ev.Kind())
		}
		tc := ev.ToolCall()
		w, ok := want[tc.ID()]
		if !ok {
			t.Fatalf("unexpected call %q", tc.ID())
		}
		if tc.Name() != w.name || tc.Title() != w.title || tc.Kind() != w.kind || tc.Activity() != w.activity {
			t.Fatalf("%s = name %q title %q kind %q activity %q, want %q/%q/%q/%q",
				tc.ID(), tc.Name(), tc.Title(), tc.Kind(), tc.Activity(), w.name, w.title, w.kind, w.activity)
		}
	}
}

// A tool_call_update replaces the title, kind, and input the record is
// projected from: the turn finishes with the updated identity and kind, and
// the activity line they now produce. The call itself was already announced
// when it started running — the update reaches the stored record and history,
// not a second live frame.
func TestDelegatedCallActivityFollowsAnUpdate(t *testing.T) {
	sink := newTurnSink(context.Background(), func(event.TurnEvent) {}, nil)
	sink.update(usageUpdate(t, `{"sessionUpdate":"tool_call","toolCallId":"c1","title":"Read file","kind":"read","status":"in_progress","rawInput":{"file_path":"/a"}}`))
	sink.update(usageUpdate(t, `{"sessionUpdate":"tool_call_update","toolCallId":"c1","title":"Edited /a","kind":"edit","status":"completed","rawInput":{"file_path":"/a"}}`))
	sink.mu.Lock()
	tc, err := sink.calls["c1"].entity()
	sink.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if tc.Name() != "edit" || tc.Title() != "Edited /a" || tc.Kind() != "edit" || tc.Activity() != "Edited /a" {
		t.Fatalf("updated call = name %q title %q kind %q activity %q", tc.Name(), tc.Title(), tc.Kind(), tc.Activity())
	}
}

// The adapter announces a call once, when it starts running, and again only to
// re-announce subagent keys: an ordinary update after that produces no second
// tool-call event, so a live row keeps the description it was drawn with while
// history and the fusion report read the finished record.
func TestToolCallUpdateDoesNotReannounceTheCall(t *testing.T) {
	var events []event.TurnEvent
	sink := newTurnSink(context.Background(), func(ev event.TurnEvent) { events = append(events, ev) }, nil)
	sink.update(usageUpdate(t, `{"sessionUpdate":"tool_call","toolCallId":"c1","title":"Read file","kind":"read","status":"in_progress","rawInput":{"file_path":"/a"}}`))
	calls := 0
	for _, ev := range events {
		if ev.Kind() == enum.TurnEventToolCall {
			calls++
		}
	}
	sink.update(usageUpdate(t, `{"sessionUpdate":"tool_call_update","toolCallId":"c1","title":"Edited /a","kind":"edit","status":"completed","rawInput":{"file_path":"/a"}}`))
	again := 0
	for _, ev := range events {
		if ev.Kind() == enum.TurnEventToolCall {
			again++
		}
	}
	if calls != 1 {
		t.Fatalf("opening tool-call events = %d, want one", calls)
	}
	if again != calls {
		t.Fatalf("an update re-announced the call: %d tool-call events after it started with %d", again, calls)
	}
}
