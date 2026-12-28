package skill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// NominateFunc is the application/skill.Nominate seam, injected by
// composition: the tool owns the schema and the call shape, the use case
// owns the evidence proof, the caps, and the build launch.
type NominateFunc func(ctx context.Context, topic, brief string, ev ManageEvidence) (roomID string, err error)

// SkillNominateTool lets a review pass hand a recurring class of task to
// the skill builder (#318). It exists only inside a bound tool allowlist —
// AllowlistOnlyTool keeps it unreachable for every ordinary room — and it
// starts the builder's own room rather than writing anything itself.
type SkillNominateTool struct {
	nominate NominateFunc
	schema   valueobject.ToolSchema
}

func NewSkillNominateTool(nominate NominateFunc) (dservice.Tool, error) {
	if nominate == nil {
		return nil, errors.New("a skill nominate function is required")
	}
	schema, err := valueobject.NewToolSchema(
		"skill_nominate",
		"Ask a skill builder to build a professional skill for one class of task the evidence shows recurring: one that needs research, scripts that have actually run, and references, more than a create from this evidence can carry. The builder runs separately in its own sandbox and submits through the normal lifecycle; do not wait for it. topic is the class in one line (at most 200 characters, with no project ids, hosts, or ticket numbers); brief says what the owner did, what worked, what failed, and what the builder should research; evidence cites the owner's words or a call in the evidence, as for skill_manage. Refused while a build is already running, when today's nomination limit is spent, or when the learned library has no room for a new skill.",
		json.RawMessage(`{"type":"object","properties":{"topic":{"type":"string"},"brief":{"type":"string"},"evidence":{"type":"object","properties":{"kind":{"type":"string","enum":["quote","call","repeat"]},"quote":{"type":"string"},"call":{"type":"string","description":"tool-call id, e.g. #12"},"tool":{"type":"string"},"turns":{"type":"array","items":{"type":"string"}}},"required":["kind"]}},"required":["topic","brief","evidence"]}`),
		true,
		enum.ToolPermissionAgent,
	)
	if err != nil {
		return nil, err
	}
	return &SkillNominateTool{nominate: nominate, schema: schema}, nil
}

func (tool *SkillNominateTool) Schema() valueobject.ToolSchema { return tool.schema }

func (tool *SkillNominateTool) Execute(ctx context.Context, call entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return dservice.ToolResult{}, err
	}
	var in struct {
		Topic    string         `json:"topic"`
		Brief    string         `json:"brief"`
		Evidence ManageEvidence `json:"evidence"`
	}
	if err := json.Unmarshal([]byte(call.Input()), &in); err != nil {
		return dservice.ToolResult{}, fmt.Errorf("invalid skill_nominate input: %w", err)
	}
	roomID, err := tool.nominate(ctx, strings.TrimSpace(in.Topic), in.Brief, in.Evidence)
	if err != nil {
		return dservice.ToolResult{}, err
	}
	return dservice.ToolResult{Text: fmt.Sprintf("nominated: the skill build runs in room %s", roomID)}, nil
}
