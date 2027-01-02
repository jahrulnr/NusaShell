package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func recapMessage(t *testing.T, role enum.Role, text string, at time.Time) entity.Message {
	t.Helper()
	m, err := entity.NewMessage(role, text)
	if err != nil {
		t.Fatal(err)
	}
	m.SetCreatedAt(at)
	return m
}

func wantInRecap(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Fatalf("recap lacks %q:\n%s", want, got)
		}
	}
}

// A reply names who wrote it, its calls are traced without their output,
// seqs match the history folder, and a long silence is pointed out.
func TestRecapAttributesTracesAndDates(t *testing.T) {
	start := time.Date(2026, 11, 29, 9, 0, 0, 0, time.Local)
	ask := recapMessage(t, enum.RoleUser, "why is it slow", start)
	reply := recapMessage(t, enum.RoleAssistant, "", start.Add(time.Minute))
	reply.SetAuthor(valueobject.Author{AgentID: "devin", ModelID: "swe"})
	call, err := entity.NewToolCall("t1", "Ran ls", `{"path":"."}`, enum.TooltypeDelegated)
	if err != nil {
		t.Fatal(err)
	}
	call.SetOutput("SECRET-OUTPUT")
	call.SetFailed(true)
	if err := reply.AddToolCall(call); err != nil {
		t.Fatal(err)
	}
	reply.SetParts([]entity.MessagePart{{Kind: entity.MessagePartSteer, Text: "check the cache too"}})
	followUp := recapMessage(t, enum.RoleUser, "and now?", start.Add(20*time.Hour))
	input := recapMessage(t, enum.RoleUser, "go on", start.Add(20*time.Hour))

	got := renderRecap([]entity.Message{ask, reply, followUp, input}, input.ID(),
		dservice.ThreadHistory{Dir: "/t/history", Seqs: map[string]int{ask.ID(): 30, reply.ID(): 31, followUp.ID(): 32}}, false, start.Add(23*time.Hour))
	wantInRecap(t, got, "/t/history", "index.md",
		"[seq 30 · 2026-11-29 09:00", "[seq 31 · 2026-11-29 09:01",
		"Assistant (devin · swe): ", `- Ran ls {"path":"."} (failed)`, "[the user, mid-turn]: check the cache too",
		"— 19h 59m passed —", "3h 0m after the last message above")
	if strings.Contains(got, "SECRET-OUTPUT") || strings.Contains(got, "jq") {
		t.Fatalf("tool output, or a jq the agent does not have, is in the recap:\n%s", got)
	}
}

// The checkpoint is all the live context keeps of the sealed history, and
// a relayed prompt is part of the dialogue; a server note is not.
func TestRecapKeepsCheckpointAndRelayedPrompts(t *testing.T) {
	now := time.Now()
	checkpoint := recapMessage(t, enum.RoleUser, "SUMMARY-OF-SEALED", now)
	checkpoint.SetUserType(enum.LLMUserTypeCompaction)
	note := recapMessage(t, enum.RoleUser, "SERVER-NOTE", now)
	note.SetUserType(enum.LLMUserTypeSystem)
	relayed := recapMessage(t, enum.RoleUser, "please review", now)
	relayed.SetUserType(enum.LLMUserTypeRelay)
	relayed.SetRelay(valueobject.NewRelay("c_other", "boss", "Boss"))
	input := recapMessage(t, enum.RoleUser, "go on", now)

	got := renderRecap([]entity.Message{checkpoint, note, relayed, input}, input.ID(), dservice.ThreadHistory{}, false, now)
	wantInRecap(t, got, "SUMMARY-OF-SEALED", "Thread @boss Boss (c_other): ", "please review")
	if strings.Contains(got, "SERVER-NOTE") || strings.Contains(got, "seq ") {
		t.Fatalf("a server note, or a seq with no folder to match, is in the recap:\n%s", got)
	}
}

// The budget drops the oldest stretch, says how much, and clips a single
// long message in the middle so its conclusion survives.
func TestRecapBoundsAreSaid(t *testing.T) {
	now := time.Now()
	var msgs []entity.Message
	for i := range 30 {
		msgs = append(msgs, recapMessage(t, enum.RoleAssistant, fmt.Sprintf("reply-%02d ", i)+strings.Repeat("é", recapEntryMax)+fmt.Sprintf(" end-%02d", i), now))
	}
	input := recapMessage(t, enum.RoleUser, "go on", now)
	msgs = append(msgs, input)
	seqs := map[string]int{}
	for i, m := range msgs {
		seqs[m.ID()] = i
	}
	got := renderRecap(msgs, input.ID(), dservice.ThreadHistory{Dir: "/t/history", Seqs: seqs}, true, now)
	if len(got) > recapBudget+4<<10 {
		t.Fatalf("recap is %d bytes, over its budget", len(got))
	}
	shown := strings.Count(got, "reply-")
	if shown == 0 || shown == 30 {
		t.Fatalf("%d replies shown", shown)
	}
	wantInRecap(t, got, fmt.Sprintf("(%d older messages are not shown here; they are in the folder, before seq %d.)", 30-shown, 30-shown),
		"reply-29", "end-29", "bytes clipped", "jq -c")
	if strings.Contains(got, "reply-00") || strings.ContainsRune(got, '\uFFFD') {
		t.Fatal("the oldest reply is still there, or a rune was cut")
	}
}

// The recap reads the room's ReplayWindow, not the model fold: a delegated
// call stays one traced line, its output stays in the history folder, and
// nothing spells the fold's markers into the room's text.
func TestRecapKeepsDelegatedCallOutputsOut(t *testing.T) {
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	conv := mustRoom(t)
	start := time.Now()
	ask := recapMessage(t, enum.RoleUser, "run the job", start)
	conv.Append(ask)
	reply := recapMessage(t, enum.RoleAssistant, "working on it", start.Add(time.Minute))
	reply.SetAuthor(valueobject.Author{AgentID: "devin", ModelID: "swe"})
	call, err := entity.NewToolCall("t1", "shell", `{"cmd":"make"}`, enum.TooltypeDelegated)
	if err != nil {
		t.Fatal(err)
	}
	call.SetOutput("RECAP-OUTPUT-SECRET " + strings.Repeat("z", 3000))
	if err := reply.AddToolCall(call); err != nil {
		t.Fatal(err)
	}
	reply.SetParts([]entity.MessagePart{
		{Kind: entity.MessagePartToolCall, ToolCallID: "t1"},
		{Kind: entity.MessagePartSteer, Text: "also check the logs"},
	})
	conv.Append(reply)
	input := recapMessage(t, enum.RoleUser, "go on", start.Add(2*time.Minute))
	conv.Append(input)

	got := rt.recap(dservice.AgentPrompt{Conversation: conv, Inputs: []entity.Message{input}}, dservice.ThreadHistory{})
	wantInRecap(t, got, "Assistant (devin · swe): ", `- shell {"cmd":"make"}`, "[the user, mid-turn]: also check the logs")
	for _, banned := range []string{"RECAP-OUTPUT-SECRET", "output:", "[agent tool:", "[written by the agent"} {
		if strings.Contains(got, banned) {
			t.Fatalf("recap contains %q:\n%s", banned, got)
		}
	}
}

// The room replays less than it stores: a quiet heartbeat is left out. The
// seqs the recap shows are still the thread's own.
func TestRecapSeqsSurviveWhatTheReplayLeavesOut(t *testing.T) {
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	conv := mustRoom(t)
	now := time.Now()
	beat := recapMessage(t, enum.RoleUser, "tick", now)
	beat.SetUserType(enum.LLMUserTypeEvent)
	beat.SetEvent(valueobject.SystemEvent{Key: "k", Source: valueobject.EventSourceHeartbeat, Title: "Heartbeat"})
	quiet := recapMessage(t, enum.RoleAssistant, "HEARTBEAT_OK", now)
	quiet.SetNoReply(true)
	ask := recapMessage(t, enum.RoleUser, "what broke", now)
	input := recapMessage(t, enum.RoleUser, "go on", now)
	seqs := map[string]int{}
	for i, m := range []entity.Message{beat, quiet, ask, input} {
		conv.Append(m)
		seqs[m.ID()] = 40 + i
	}
	if n := len(conv.ReplayWindow()); n != 2 {
		t.Fatalf("the replay holds %d messages, want the quiet heartbeat left out", n)
	}
	_, in := setup(t, "hello")
	agent := in.Agent
	got := rt.recap(dservice.AgentPrompt{Agent: agent, Conversation: conv, Inputs: []entity.Message{input}}, dservice.ThreadHistory{Dir: "/t/history", Seqs: seqs})
	wantInRecap(t, got, "[seq 42 · ")
}

// A folder that could not be written still leaves the agent its recap.
func TestRecapWithoutTheHistoryFolder(t *testing.T) {
	rt, in := setup(t, "hello")
	earlier := recapMessage(t, enum.RoleUser, "EARLIER-WORDS", time.Now())
	conv := mustRoom(t)
	conv.Append(earlier)
	conv.Append(in.Inputs[0])
	in.Conversation = conv
	in.History = func(context.Context) (dservice.ThreadHistory, error) {
		return dservice.ThreadHistory{}, errors.New("disk full")
	}
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := readTrace(t, trace); !strings.Contains(got, "EARLIER-WORDS") || strings.Contains(got, "index.md: it says") {
		t.Fatalf("prompt = %s", got)
	}
}

// The reply is stored under the agent that wrote it.
func TestPromptRecordsTheReplysAuthor(t *testing.T) {
	rt, in := setup(t, "hello")
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := in.Conversation.Last().Author(); got.AgentID != "fake" || got.ProviderID != "" {
		t.Fatalf("author = %+v", got)
	}
}
