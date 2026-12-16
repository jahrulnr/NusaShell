package conversation

import (
	"encoding/json"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// History toolCalls carry the activity description the domain projects: one
// bounded line, always present, never the raw argument string.
func TestHistoryToolCallsCarryTheActivityDescription(t *testing.T) {
	execCall, err := entity.NewToolCall("call-1", "exec", `{"description":"Run the control package tests","command":"go test ./application/control/"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	// A description that is only the command still reads as the command, not
	// as the input's JSON.
	pathCall, err := entity.NewToolCall("call-2", "read_file", `{"path":"docs/api/contract.md"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := entity.NewMessage(enum.RoleAssistant, "done")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []entity.ToolCall{execCall, pathCall} {
		if err := msg.AddToolCall(tc); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := json.Marshal(toMessage(msg, nil))
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		ToolCalls []struct {
			ID          string  `json:"id"`
			Name        string  `json:"name"`
			Description *string `json:"description"`
			Input       string  `json:"input"`
		} `json:"toolCalls"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"call-1": "Run the control package tests", "call-2": "Read docs/api/contract.md"}
	for _, row := range body.ToolCalls {
		if row.Description == nil {
			t.Fatalf("%s carries no description field: %s", row.ID, raw)
		}
		if *row.Description != want[row.ID] {
			t.Fatalf("%s description = %q, want %q", row.ID, *row.Description, want[row.ID])
		}
		if *row.Description == row.Input {
			t.Fatalf("%s description is the raw input", row.ID)
		}
	}
}
