package appcontrol

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// injectCallReply records one sidekick reply carrying tool calls.
func injectCallReply(t *testing.T, rooms *fakeRooms, convID string, calls ...entity.ToolCall) {
	t.Helper()
	m, err := entity.NewMessage(enum.RoleAssistant, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range calls {
		if err := m.AddToolCall(c); err != nil {
			t.Fatal(err)
		}
	}
	rooms.mu.Lock()
	rooms.msgs[convID] = append(rooms.msgs[convID], m)
	rooms.mu.Unlock()
}

// A fusion report names each tool call by what it did, not by its bare tool
// name: a running answer and a completed one carry the same structured
// entries, and the status says how each call ended.
func TestSidekickReportsCarryToolActivity(t *testing.T) {
	app, rooms, turns, _ := setupFusionRooms(t, &fakeSteers{})
	gate := make(chan struct{})
	turns.mu.Lock()
	turns.gate = gate
	turns.mu.Unlock()
	wait := false
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "run the tests", Wait: &wait}, false); err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	side := sidekickRoom(t, rooms)

	execCall, err := entity.NewToolCall("call-1", "exec", `{"description":"Run the control package tests","command":"go test ./application/control/"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	execCall.SetOutput("ok github.com/jahrulnr/nusashell/application/control")
	readCall, err := entity.NewToolCall("call-2", "read_file", `{"path":"infrastructure/domain/entity/toolactivity.go"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	readCall.SetOutput("package entity")
	pending, err := entity.NewToolCall("call-3", "exec", `{"command":"go vet ./..."}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	failed, err := entity.NewToolCall("call-4", "read_file", `{"path":"/nope"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	failed.SetOutput("no such file")
	failed.SetFailed(true)
	injectCallReply(t, rooms, side, execCall, readCall, pending, failed)

	want := []toolEntry{
		{Name: "exec", Description: "Run the control package tests", Status: "completed"},
		{Name: "read_file", Description: "Read infrastructure/domain/entity/toolactivity.go", Status: "completed"},
		{Name: "exec", Description: "Ran go vet ./...", Status: "pending"},
		{Name: "read_file", Description: "Read /nope", Status: "failed"},
	}

	// While the sidekick works, a permission it newly raises releases the wait
	// with the running entries.
	req, err := valueobject.NewApprovalRequest("apr_1", "call-1", "Run tests", "", enum.ToolActionExecute,
		[]valueobject.ApprovalOption{{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce}})
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(400*time.Millisecond, func() {
		rooms.mu.Lock()
		rooms.approvals = map[string][]valueobject.ApprovalRequest{side: {req}}
		rooms.mu.Unlock()
	})
	waitCtx, stopWait := context.WithTimeout(t.Context(), 5*time.Second)
	defer stopWait()
	running, err := app.AwaitHandoff(waitCtx, "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	if running["status"] != "running" || running["released"] != "waiting_on_owner" {
		t.Fatalf("running answer = %v", running)
	}
	recent, ok := running["recentToolCalls"].([]toolEntry)
	if !ok || len(recent) != len(want) {
		t.Fatalf("recentToolCalls = %#v", running["recentToolCalls"])
	}
	for i, w := range want {
		if recent[i] != w {
			t.Fatalf("running entry %d = %+v, want %+v", i, recent[i], w)
		}
	}
	if running["activity"] != "tool_calls_observed" {
		t.Fatalf("running activity = %v", running["activity"])
	}

	// Finishing the turn answers the identical shape under toolCalls.
	close(gate)
	doneCtx, stopDone := context.WithTimeout(t.Context(), 10*time.Second)
	defer stopDone()
	done, err := app.AwaitHandoff(doneCtx, "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	calls, ok := done["toolCalls"].([]toolEntry)
	if !ok || len(calls) != len(want) {
		t.Fatalf("toolCalls = %#v", done["toolCalls"])
	}
	for i, w := range want {
		if calls[i] != w {
			t.Fatalf("completed entry %d = %+v, want %+v", i, calls[i], w)
		}
	}
	// The finished report is history-only: no live record, no activity word.
	if _, ok := done["activity"]; ok {
		t.Fatalf("done payload carries activity: %v", done["activity"])
	}
	// A lead reads one entry as the transcript draws it, not as a bare name.
	if calls[0].Name == calls[0].Description {
		t.Fatalf("entry reads as a bare tool name: %+v", calls[0])
	}
}

// mergeToolActivity keeps history primary: a live entry with a stored call's
// id refreshes it in place — newer status and metadata, never a duplicate —
// a call history never saw appends in live order, and the merged list caps
// at the last 12.
func TestMergeToolActivity(t *testing.T) {
	entry := func(name, desc, status string) toolEntry {
		return toolEntry{Name: name, Description: desc, Status: status}
	}
	obs := func(id string, e toolEntry) toolObservation {
		return toolObservation{id: id, entry: e}
	}

	history := []toolObservation{
		obs("call-1", entry("exec", "Ran ls", "completed")),
		obs("call-2", entry("read_file", "Read a.go", "pending")),
	}
	live := []toolObservation{
		obs("call-2", entry("read_file", "Read a.go and b.go", "completed")),
		obs("call-9", entry("write_file", "Wrote c.go", "pending")),
	}
	want := []toolEntry{
		entry("exec", "Ran ls", "completed"),
		entry("read_file", "Read a.go and b.go", "completed"),
		entry("write_file", "Wrote c.go", "pending"),
	}
	if got := mergeToolActivity(history, live); !slices.Equal(got, want) {
		t.Fatalf("merge = %+v, want %+v", got, want)
	}

	var bigHistory, bigLive []toolObservation
	for i := range 10 {
		id := fmt.Sprintf("h%d", i)
		bigHistory = append(bigHistory, obs(id, entry("exec", id, "completed")))
	}
	for i := range 5 {
		id := fmt.Sprintf("l%d", i)
		bigLive = append(bigLive, obs(id, entry("exec", id, "pending")))
	}
	got := mergeToolActivity(bigHistory, bigLive)
	wantIDs := []string{"h3", "h4", "h5", "h6", "h7", "h8", "h9", "l0", "l1", "l2", "l3", "l4"}
	if len(got) != len(wantIDs) {
		t.Fatalf("merged cap kept %d entries, want %d", len(got), len(wantIDs))
	}
	for i, id := range wantIDs {
		if got[i].Description != id {
			t.Fatalf("entry %d = %q, want %q", i, got[i].Description, id)
		}
	}
}

// An agent-runtime sidekick persists its tool calls only when the turn ends,
// so a running report reads the job layer's live record: calls the runtime
// emitted but history has not stored yet still reach the lead, in order.
func TestSidekickWaitMergesLiveToolActivity(t *testing.T) {
	app, rooms, turns, _ := setupFusionRooms(t, &fakeSteers{})
	gate := make(chan struct{})
	defer close(gate)
	turns.mu.Lock()
	turns.gate = gate
	turns.mu.Unlock()
	wait := false
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "run the suite", Wait: &wait}, false); err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	side := sidekickRoom(t, rooms)

	rooms.mu.Lock()
	rooms.activity = map[string][]appjob.LiveToolCall{side: {
		{ID: "acp-1", Name: "exec", Description: "Ran go test ./...", Status: "completed"},
		{ID: "acp-2", Name: "read_file", Description: "Read main.go", Status: "pending"},
	}}
	rooms.mu.Unlock()

	req, err := valueobject.NewApprovalRequest("apr_1", "acp-1", "Run tests", "", enum.ToolActionExecute,
		[]valueobject.ApprovalOption{{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce}})
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(400*time.Millisecond, func() {
		rooms.mu.Lock()
		rooms.approvals = map[string][]valueobject.ApprovalRequest{side: {req}}
		rooms.mu.Unlock()
	})
	waitCtx, stopWait := context.WithTimeout(t.Context(), 5*time.Second)
	defer stopWait()
	out, err := app.AwaitHandoff(waitCtx, "c_self", enum.RoomSidekick, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["status"] != "running" || out["released"] != "waiting_on_owner" {
		t.Fatalf("running answer = %v", out)
	}
	if out["activity"] != "tool_calls_observed" {
		t.Fatalf("activity = %v", out["activity"])
	}
	want := []toolEntry{
		{Name: "exec", Description: "Ran go test ./...", Status: "completed"},
		{Name: "read_file", Description: "Read main.go", Status: "pending"},
	}
	recent, ok := out["recentToolCalls"].([]toolEntry)
	if !ok || !slices.Equal(recent, want) {
		t.Fatalf("recentToolCalls = %#v, want %+v", out["recentToolCalls"], want)
	}
}

// A wait_window release over a turn that has not called a tool yet says so:
// empty recentToolCalls means nothing was observed, not a stall.
func TestAwaitReportWindowNotesNoToolCallsYet(t *testing.T) {
	app, _, turns, _ := setupFusionRooms(t, &fakeSteers{})
	wait := false
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick, HandoffInput{Message: "one", Wait: &wait}, false); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	out, err := app.awaitReport(ctx, "c_self", enum.RoomSidekick, first.conv, 0, 1200*time.Millisecond, false)
	if err != nil {
		t.Fatal(err)
	}
	if out["released"] != "wait_window" || out["status"] != "running" {
		t.Fatalf("out = %v", out)
	}
	if out["activity"] != "no_tool_calls_yet" {
		t.Fatalf("activity = %v", out["activity"])
	}
	if recent, ok := out["recentToolCalls"].([]toolEntry); !ok || len(recent) != 0 {
		t.Fatalf("recentToolCalls = %#v", out["recentToolCalls"])
	}
	next, _ := out["next"].(string)
	if !strings.Contains(next, "No tool calls have been observed yet") || !strings.Contains(next, "not a stall") {
		t.Fatalf("next = %q", next)
	}
}
