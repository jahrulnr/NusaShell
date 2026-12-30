package appcontrol

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

func TestSidekickWaitReleasesAfterTerminalFailure(t *testing.T) {
	app, _, turns, _ := setupFusionRooms(t, &fakeSteers{})
	gate := make(chan struct{})
	turns.mu.Lock()
	turns.gate = gate
	turns.endErr = errors.New("provider unavailable")
	turns.mu.Unlock()
	wait := false
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "recover", Wait: &wait}, false); err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	done := make(chan map[string]any, 1)
	go func() {
		out, err := app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, false)
		if err != nil {
			t.Errorf("sidekick_wait: %v", err)
		}
		done <- out
	}()
	close(gate)
	select {
	case out := <-done:
		if out["status"] != "failed" {
			t.Fatalf("terminal failure release = %v", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("sidekick_wait did not release after terminal failure")
	}
}

// sidekickRoom is the id of the sidekick room the lead's first handoff opened.
func sidekickRoom(t *testing.T, rooms *fakeRooms) string {
	t.Helper()
	rooms.mu.Lock()
	defer rooms.mu.Unlock()
	for _, i := range rooms.infos {
		if i.Marks.SidekickOf == "c_self" {
			return i.ID
		}
	}
	t.Fatal("no sidekick room")
	return ""
}

// roomLen is how many messages a room holds.
func roomLen(rooms *fakeRooms, convID string) int {
	rooms.mu.Lock()
	defer rooms.mu.Unlock()
	return len(rooms.msgs[convID])
}

// injectReply appends a sidekick reply to its room, with the parts an ACP agent
// records, or with none for an API reply.
func injectReply(rooms *fakeRooms, convID, content string, parts ...entity.MessagePart) {
	m, _ := entity.NewMessage(enum.RoleAssistant, content)
	if len(parts) > 0 {
		m.SetParts(parts)
	}
	rooms.mu.Lock()
	rooms.msgs[convID] = append(rooms.msgs[convID], m)
	rooms.mu.Unlock()
}

// The report of an ACP-style turn is its closing text, even when the turn's
// progress narration alone is longer than the report limit.
func TestHandoffReportIsTheClosingTextOfAnACPReply(t *testing.T) {
	app, rooms, turns, _ := setupFusionRooms(t, &fakeSteers{})
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false); err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	side := sidekickRoom(t, rooms)
	progress := strings.Repeat("Now the next step of the work, in detail. ", 20)
	var parts []entity.MessagePart
	for i := range 20 {
		parts = append(parts, entity.MessagePart{Kind: entity.MessagePartText, Text: progress})
		parts = append(parts, entity.MessagePart{Kind: entity.MessagePartToolCall, ToolCallID: "c" + string(rune('a'+i))})
	}
	parts = append(parts, entity.MessagePart{Kind: entity.MessagePartText, Text: "FINAL"})
	injectReply(rooms, side, progress+"…", parts...)
	if total := len(progress) * 20; total <= maxHandoffReport {
		t.Fatalf("fixture too short: %d", total)
	}
	out, err := app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["report"] != "FINAL" || out["status"] != "completed" || out["reportCut"] != nil {
		t.Fatalf("report = %q (status %v, reportCut %v), want FINAL", out["report"], out["status"], out["reportCut"])
	}
	if seq, ok := out["reportSeq"].(int); !ok || seq != roomLen(rooms, side)-1 {
		t.Fatalf("reportSeq = %v, want the reply's seq %d", out["reportSeq"], roomLen(rooms, side)-1)
	}
}

// An API-style turn is several replies, the last without tool calls: the report
// is the last reply that has text.
func TestHandoffReportIsTheLastAPIReply(t *testing.T) {
	app, rooms, turns, _ := setupFusionRooms(t, &fakeSteers{})
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false); err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	side := sidekickRoom(t, rooms)
	injectReply(rooms, side, "Let me check the file.")
	injectReply(rooms, side, "Checked: all tests pass.")
	out, err := app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["report"] != "Checked: all tests pass." || out["reportSeq"] != roomLen(rooms, side)-1 {
		t.Fatalf("report = %v seq %v", out["report"], out["reportSeq"])
	}
}

// A report longer than the limit is cut, and the answer names the reply to read
// whole.
func TestLongHandoffReportIsCutAndNamesItsSeq(t *testing.T) {
	app, rooms, turns, _ := setupFusionRooms(t, &fakeSteers{})
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false); err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	side := sidekickRoom(t, rooms)
	long := strings.Repeat("x", maxHandoffReport+500)
	injectReply(rooms, side, long, entity.MessagePart{Kind: entity.MessagePartText, Text: long})
	out, err := app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["reportCut"] != true || len([]rune(out["report"].(string))) > maxHandoffReport+1 {
		t.Fatalf("reportCut %v, report %d runes", out["reportCut"], len([]rune(out["report"].(string))))
	}
	next, _ := out["next"].(string)
	if !strings.Contains(next, "read it whole") || !strings.Contains(next, side) {
		t.Fatalf("next = %q", next)
	}
}

// A report over the handoff limit spills its full text beside the
// sidekick's tool output and names the file — the lead reads the whole
// report there, with the seq pointer kept as the alternative.
func TestLongHandoffReportSpillsItsFullText(t *testing.T) {
	app, rooms, turns, _ := setupFusionRooms(t, &fakeSteers{})
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false); err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	side := sidekickRoom(t, rooms)
	root := t.TempDir()
	outputs, err := repoconversation.NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	app.outputs = outputs
	if err := os.MkdirAll(filepath.Join(root, side), 0o755); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("r", maxHandoffReport+500)
	injectReply(rooms, side, long, entity.MessagePart{Kind: entity.MessagePartText, Text: long})
	out, err := app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["reportCut"] != true {
		t.Fatalf("reportCut = %v", out["reportCut"])
	}
	spill, _ := out["reportSpill"].(string)
	if spill == "" {
		t.Fatalf("reportSpill missing: %v", out)
	}
	data, err := os.ReadFile(spill)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != long {
		t.Fatalf("spill file = %d bytes, want the full %d", len(data), len(long))
	}
	report, _ := out["report"].(string)
	for _, want := range []string{"full report: " + spill, "(read it with read_file or grep it with exec)"} {
		if !strings.Contains(report, want) {
			t.Fatalf("report missing %q: %q", want, report)
		}
	}
	next, _ := out["next"].(string)
	if !strings.Contains(next, spill) || !strings.Contains(next, "seq") {
		t.Fatalf("next = %q", next)
	}
}

// wait false returns as soon as the brief is delivered; sidekick_wait then
// returns the report of that handoff.
func TestAsyncHandoffReturnsRunningThenWaitReturnsTheReport(t *testing.T) {
	app, _, turns := setupFusion(t, &fakeSteers{})
	wait := false
	out, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "add the endpoint", Wait: &wait}, false)
	if err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	if out["status"] != "running" || out["delivery"] != "opened" || out["runtime"] != "agent codex · model gpt-x" {
		t.Fatalf("async answer = %v", out)
	}
	if out["report"] != nil {
		t.Fatalf("an async answer carries no report: %v", out)
	}
	if !strings.Contains(out["next"].(string), "sidekick_wait") {
		t.Fatalf("next = %v", out["next"])
	}
	waited, err := app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	if waited["status"] != "completed" || !strings.Contains(waited["report"].(string), "add the endpoint") || waited["runtime"] != "agent codex · model gpt-x" {
		t.Fatalf("waited = %v", waited)
	}
}

// sidekick_wait while the sidekick still works blocks until it finishes.
func TestSidekickWaitBlocksUntilTheSidekickFinishes(t *testing.T) {
	app, _, turns := setupFusion(t, &fakeSteers{})
	gate := make(chan struct{})
	turns.mu.Lock()
	turns.gate = gate
	turns.mu.Unlock()
	wait := false
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "slow brief", Wait: &wait}, false); err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	done := make(chan map[string]any, 1)
	go func() {
		out, err := app.AwaitHandoff(t.Context(), "c_self", enum.RoomSidekick, false)
		if err != nil {
			t.Error(err)
		}
		done <- out
	}()
	select {
	case out := <-done:
		t.Fatalf("sidekick_wait returned while the sidekick works: %v", out)
	case <-time.After(700 * time.Millisecond):
	}
	close(gate)
	select {
	case out := <-done:
		if out["status"] != "completed" || !strings.Contains(out["report"].(string), "slow brief") {
			t.Fatalf("waited = %v", out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("sidekick_wait did not return after the sidekick finished")
	}
}

// Every sidekick answer names the runtime the fusion launched the sidekick with.
func TestSidekickResultsNameTheRuntime(t *testing.T) {
	app, _, turns := setupFusion(t, &fakeSteers{})
	out, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one"}, false)
	if err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	if out["runtime"] != "agent codex · model gpt-x" {
		t.Fatalf("runtime = %v", out["runtime"])
	}
	stop, err := app.StopHandoff(t.Context(), "c_self", enum.RoomSidekick)
	if err != nil {
		t.Fatal(err, enum.RoomSidekick)
	}
	if stop["runtime"] != "agent codex · model gpt-x" {
		t.Fatalf("stop runtime = %v", stop["runtime"])
	}
}

// The owner's stop names the exact sidekick the row showed: an attached
// sidekick with no live turn is a conflict, a stale or foreign id is
// not-found and cancels nothing, and only the running turn's room reaches
// Cancel — the same tail the side stop tool shares.
func TestStopSideRequiresTheAttachedLiveTurn(t *testing.T) {
	app, rooms, turns := setupFusion(t, &fakeSteers{})
	sidekickInfo(rooms)
	if err := app.StopSide(t.Context(), "c_self", "c_side"); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("idle sidekick stop = %v, want 409", err)
	}
	turns.mu.Lock()
	if turns.busy == nil {
		turns.busy = map[string]bool{}
	}
	turns.busy["c_side"] = true
	turns.mu.Unlock()
	if err := app.StopSide(t.Context(), "c_self", "c_side"); err != nil {
		t.Fatalf("live sidekick stop = %v", err)
	}
	// Cancel is the cancellability probe: the idle attempt above recorded
	// one refused call, the accepted stop one more — both on c_side.
	cancels := turns.cancels()
	if len(cancels) != 2 || cancels[1] != "c_side" {
		t.Fatalf("cancels = %v, want the probe and the stop on c_side", cancels)
	}
	// A stale row's id cannot stop the replacement the index now names,
	// and a room that leads no sidekick answers the same not-found —
	// neither reaches Cancel.
	for _, lead := range []string{"c_self", "c_other"} {
		id := "c_old"
		if lead == "c_other" {
			id = "c_side"
		}
		if err := app.StopSide(t.Context(), lead, id); apperror.As(err).StatusCode() != 404 {
			t.Fatalf("stop(%s, %s) = %v, want 404", lead, id, err)
		}
	}
	if got := turns.cancels(); len(got) != 2 {
		t.Fatalf("refused stops still cancelled: %v", got)
	}
}
