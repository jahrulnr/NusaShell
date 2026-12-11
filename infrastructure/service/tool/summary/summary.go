// Package summary provides the compaction checkpoint contract tool.
// Its schema rides every room's agent-facing catalog — the turn and the
// fold build their request from the same list so the provider sees a
// byte-identical tools array — but it is never registered in a driver's
// Tools map and only the fold executes it: the compaction job reads the
// checkpoint back out of the model's call (the call input IS the result,
// so Execute only extracts it), while a turn's summary call is refused
// in dispatch before any executor could run.
package summary

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ToolName is the harness contract compaction.md mandates: the model
// answers only through this tool's `text` field.
const ToolName = "summary"

// SummaryTool carries the checkpoint schema and input contract; the
// compaction job owns the dialogue around it.
type SummaryTool struct {
	schema valueobject.ToolSchema
}

func NewSummaryTool() (dservice.Tool, error) {
	schema, err := valueobject.NewToolSchema(
		ToolName,
		"Write the compaction handoff checkpoint in the text field.",
		json.RawMessage(`{"type":"object","properties":{"text":{"type":"string","description":"The complete handover checkpoint"}}, "required":["text"]}`),
		true,
		enum.ToolPermissionAgent,
	)
	if err != nil {
		return nil, err
	}
	return &SummaryTool{schema: schema}, nil
}

func (tool *SummaryTool) Schema() valueobject.ToolSchema {
	return tool.schema
}

func (tool *SummaryTool) Execute(ctx context.Context, call entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return dservice.ToolResult{}, err
	}
	var input struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(call.Input()), &input); err != nil || strings.TrimSpace(input.Text) == "" {
		return dservice.ToolResult{}, fmt.Errorf("the text field must hold the checkpoint")
	}
	return dservice.ToolResult{Text: input.Text}, nil
}
