package transcript

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// An exported thread carries the activity description beside each tool call,
// and the exported line still names the machine tool.
func TestWriteCarriesToolActivity(t *testing.T) {
	reply, err := entity.NewMessage(enum.RoleAssistant, "done")
	if err != nil {
		t.Fatal(err)
	}
	execCall, err := entity.NewToolCall("call-1", "exec", `{"description":"Run the control package tests","command":"go test ./application/control/"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	execCall.SetOutput("ok")
	readCall, err := entity.NewToolCall("call-2", "read_file", `{"path":"README.md"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	readCall.SetOutput("readme")
	for _, tc := range []entity.ToolCall{execCall, readCall} {
		if err := reply.AddToolCall(tc); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	if _, err := Write(&buf, "c_1", "Site", []entity.Message{reply}, true); err != nil {
		t.Fatal(err)
	}
	var row struct {
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Input       string `json:"input"`
			Output      string `json:"output"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &row); err != nil {
		t.Fatalf("exported line is not JSON: %v\n%s", err, buf.String())
	}
	if len(row.Tools) != 2 {
		t.Fatalf("tools = %+v", row.Tools)
	}
	if row.Tools[0].Name != "exec" || row.Tools[0].Description != "Run the control package tests" ||
		row.Tools[1].Name != "read_file" || row.Tools[1].Description != "Read README.md" {
		t.Fatalf("tools = %+v", row.Tools)
	}
	if strings.Contains(row.Tools[0].Input, "Run the control package tests") && row.Tools[0].Input == row.Tools[0].Description {
		t.Fatalf("the description replaced the exact input: %+v", row.Tools[0])
	}
	if row.Tools[0].Output != "ok" {
		t.Fatalf("exact output missing: %+v", row.Tools[0])
	}
}
