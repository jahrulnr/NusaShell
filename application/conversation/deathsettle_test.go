package appconversation

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// seedDeadRoom writes the shape an ungraceful death leaves: the turn's
// running word still stored, no interruption record (nothing survived to
// write one), and a tail chosen by kind — "toolcall" is an assistant
// tool_calls step whose origin call never got output, "input" an
// unanswered owner line from a death mid-stream.
func seedDeadRoom(t *testing.T, app *ConversationApp, convID string, tail string, on bool) {
	t.Helper()
	conv, err := aggregate.NewConversation(convID)
	if err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	user, err := entity.NewMessage(enum.RoleUser, "the prompt")
	if err != nil {
		t.Fatal(err)
	}
	user.SetUserType(enum.LLMUserTypeOrigin)
	conv.Append(user)
	if tail == "toolcall" {
		reply, err := entity.NewMessage(enum.RoleAssistant, "")
		if err != nil {
			t.Fatal(err)
		}
		reply.SetFinishReason(enum.FinishReasonToolCalls)
		call, err := entity.NewToolCall("call_dead", "exec", `{"command":"make deploy"}`, enum.TooltypeOrigin)
		if err != nil {
			t.Fatal(err)
		}
		reply.AddToolCall(call)
		conv.Append(reply)
	} else {
		input, err := entity.NewMessage(enum.RoleUser, "the unanswered line")
		if err != nil {
			t.Fatal(err)
		}
		input.SetUserType(enum.LLMUserTypeOrigin)
		conv.Append(input)
	}
	conv.SetTerminal("running")
	if on {
		conv.SetAutoContinue(enum.AutoContinueOn)
	}
	if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	persistMessages(t, app, convID, conv)
}

// deadRoomOutputs reads the stored tail's tool outputs back.
func deadRoomOutputs(t *testing.T, app *ConversationApp, convID string) []string {
	t.Helper()
	conv, err := app.deps.Convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range conv.Messages() {
		for _, c := range m.ToolCalls() {
			if c.HasOutput() {
				out = append(out, c.Output())
			}
		}
	}
	return out
}

// The death the window never saw: the process was killed mid-tool, so no
// interruption record exists and the call has no output. The boot sweep
// stamps the call with the died marker — the same truth the graceful
// teardown writes — and the now-safe tail auto-continues in the same pass.
func TestDeadToolCutTurnSettlesAndContinues(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))
	seedDeadRoom(t, app, "c_dead", "toolcall", true)

	app.ContinueSweep(t.Context())
	waitFor(t, "the continuation of the dead turn", func() bool { return hits.Load() == 1 })

	outputs := deadRoomOutputs(t, app, "c_dead")
	if len(outputs) != 1 || outputs[0] != diedToolMarker {
		t.Fatalf("stored tool outputs = %v, want the died marker", outputs)
	}
	if n := harnessNudges(t, app, "c_dead"); len(n) != 0 {
		t.Fatalf("tool-cut tail got a nudge: %v", n)
	}
}

// Stamping is truth repair, not continuation: a room that never opted in
// gets its dead call stamped all the same — the alternative is a call
// rendering as pending forever — and simply is not continued.
func TestDeadToolCallStampedWithoutPermission(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))
	seedDeadRoom(t, app, "c_silent", "toolcall", false)

	app.ContinueSweep(t.Context())
	time.Sleep(300 * time.Millisecond)
	if got := hits.Load(); got != 0 {
		t.Fatalf("a room without permission posted %d turns", got)
	}
	outputs := deadRoomOutputs(t, app, "c_silent")
	if len(outputs) != 1 || outputs[0] != diedToolMarker {
		t.Fatalf("stored tool outputs = %v, want the died marker even without permission", outputs)
	}

	// The stored running word hydrates as the died interruption with no
	// boot write: power loss, a kill, and a crash share the one signature.
	loaded, err := app.deps.Convs.Load(t.Context(), "c_silent")
	if err != nil {
		t.Fatal(err)
	}
	i, ok := loaded.Interruption()
	if !ok || i.Cause != enum.InterruptCauseDied {
		t.Fatalf("interruption = %+v, %v; want died", i, ok)
	}
}

// A crash mid-settle leaves the rest for the next boot: stamping is
// idempotent because a stamped call has output, so a second pass changes
// nothing and writes nothing new.
func TestDeadSettleIdempotent(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))
	seedDeadRoom(t, app, "c_twice", "toolcall", false)

	app.ContinueSweep(t.Context())
	time.Sleep(200 * time.Millisecond)
	first := deadRoomOutputs(t, app, "c_twice")
	app.ContinueSweep(t.Context())
	time.Sleep(200 * time.Millisecond)
	second := deadRoomOutputs(t, app, "c_twice")
	if len(first) != 1 || len(second) != 1 || first[0] != second[0] {
		t.Fatalf("outputs across passes: %v then %v — stamping must be stable", first, second)
	}
}

// A death mid-stream leaves nothing to stamp — the unanswered input is
// already the continuable tail — and the sweep resumes it plain.
func TestDeadMidStreamTurnContinues(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))
	seedDeadRoom(t, app, "c_stream", "input", true)

	app.ContinueSweep(t.Context())
	waitFor(t, "the continuation of the stream-cut turn", func() bool { return hits.Load() == 1 })
	if outs := deadRoomOutputs(t, app, "c_stream"); len(outs) != 0 {
		t.Fatalf("a stream-cut room gained outputs: %v", outs)
	}
}
