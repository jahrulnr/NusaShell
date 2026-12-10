package appcontrol

import (
	"context"
	"testing"
	"time"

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
	if _, err := app.Sidekick(t.Context(), "c_self", HandoffInput{Message: "run the tests", Wait: &wait}); err != nil {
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
	running, err := app.SidekickWait(waitCtx, "c_self")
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

	// Finishing the turn answers the identical shape under toolCalls.
	close(gate)
	doneCtx, stopDone := context.WithTimeout(t.Context(), 10*time.Second)
	defer stopDone()
	done, err := app.SidekickWait(doneCtx, "c_self")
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
	// A lead reads one entry as the transcript draws it, not as a bare name.
	if calls[0].Name == calls[0].Description {
		t.Fatalf("entry reads as a bare tool name: %+v", calls[0])
	}
}
