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

// ManageEvidence is the structured citation every mutation must carry —
// the same shape the learning loop's drafts use, declared here because a
// service adapter never imports the application layer that judges it.
type ManageEvidence struct {
	Kind  string   `json:"kind"`
	Quote string   `json:"quote"`
	Call  string   `json:"call"`
	Tool  string   `json:"tool"`
	Turns []string `json:"turns"`
}

// ManageRequest is one skill_manage call as the tool parsed it. Action is
// create | patch | write_file | remove_file; the rest are the fields that
// action reads. Files items carry their own evidence — the citation a
// supporting file's content rests on.
type ManageRequest struct {
	Action      string                  `json:"action"`
	Kind        string                  `json:"kind"`
	Name        string                  `json:"name"`
	Description string                  `json:"description"`
	Body        string                  `json:"body"`
	OldString   string                  `json:"old_string"`
	NewString   string                  `json:"new_string"`
	FilePath    string                  `json:"file_path"`
	FileContent string                  `json:"file_content"`
	Files       []valueobject.SkillFile `json:"files"`
	Genre       string                  `json:"genre"`
	Evidence    ManageEvidence          `json:"evidence"`
	Reason      string                  `json:"reason"`
}

// ManageViolation is one rule a refused call broke, already named for the
// model to read and fix.
type ManageViolation struct {
	Rule    string `json:"rule"`
	Message string `json:"message"`
}

// ManageResponse is the use case's answer: an applied change, or every
// violation that refused it plus advisory notes.
type ManageResponse struct {
	Applied    bool              `json:"applied"`
	ChangeID   string            `json:"change_id"`
	Digest     string            `json:"digest"`
	Violations []ManageViolation `json:"violations"`
	Notes      []string          `json:"notes"`
}

// ManageFunc is the application/skill.Manage seam, injected by composition:
// the tool owns the schema and the call shape, the use case owns the
// lifecycle. It must never write a file itself.
type ManageFunc func(ctx context.Context, in ManageRequest) (ManageResponse, error)

// SkillManageTool is the review pass's only write tool. It exists only
// inside a bound tool allowlist — AllowlistOnlyTool keeps it unreachable
// for every ordinary room — and every action it takes becomes a validated
// proposal applied through the skill lifecycle, never a direct write.
type SkillManageTool struct {
	manage ManageFunc
	schema valueobject.ToolSchema
}

func NewSkillManageTool(manage ManageFunc) (dservice.Tool, error) {
	if manage == nil {
		return nil, errors.New("a skill manage function is required")
	}
	schema, err := valueobject.NewToolSchema(
		"skill_manage",
		"Create or change a learned skill through the proposal lifecycle. Actions: create (name, kind, genre, description, body, files), patch (name, old_string, new_string — the span must appear exactly once), write_file (name, file_path under references/, templates/ or scripts/, file_content), remove_file (name, file_path). Genre is procedure (ordered steps plus a verify section, the default) or manual (a reference document: routing sections, a verify section, and every file it names shipped in files). Every learned body ends with one \"## Verified\" section saying how it was verified. Every action needs evidence — a quote of an owner line, a call id of a tool call this pass made, or turns — and each supporting file a create or write introduces carries its own evidence: scripts/ cite the call that ran, references/ and templates/ cite the owner's words. A patch or an overwrite of existing text requires reading that exact path earlier in this pass.",
		json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["create","patch","write_file","remove_file"]},"kind":{"type":"string","enum":["tool","method"],"description":"create only; a patch keeps the target's kind"},"name":{"type":"string","description":"new skill name for create; the learned skill to change otherwise"},"description":{"type":"string","description":"create only"},"body":{"type":"string","description":"create: the whole SKILL.md body; patch: ignored"},"old_string":{"type":"string","description":"patch: exact text to replace, exactly once"},"new_string":{"type":"string"},"file_path":{"type":"string","description":"write_file/remove_file: path inside references/, templates/ or scripts/"},"file_content":{"type":"string","description":"write_file only"},"files":{"type":"array","items":{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"},"evidence":{"type":"object","properties":{"kind":{"type":"string","enum":["quote","call","repeat","rewrite"]},"quote":{"type":"string"},"call":{"type":"string","description":"tool-call id, e.g. #12"},"tool":{"type":"string"},"turns":{"type":"array","items":{"type":"string"}}},"required":["kind"]}},"required":["path","content"]},"description":"create only: supporting manifest files, each with the evidence its content rests on"},"genre":{"type":"string","enum":["procedure","manual"],"description":"create only; default procedure — manual for a reference document with no required step order"},"evidence":{"type":"object","properties":{"kind":{"type":"string","enum":["quote","call","repeat","rewrite"]},"quote":{"type":"string"},"call":{"type":"string","description":"tool-call id, e.g. #12"},"tool":{"type":"string"},"turns":{"type":"array","items":{"type":"string"}}},"required":["kind"]},"reason":{"type":"string","description":"why the change, shown to the owner"}},"required":["action","name","evidence"]}`),
		true,
		enum.ToolPermissionAgent,
	)
	if err != nil {
		return nil, err
	}
	return &SkillManageTool{manage: manage, schema: schema}, nil
}

func (tool *SkillManageTool) Schema() valueobject.ToolSchema { return tool.schema }

func (tool *SkillManageTool) Execute(ctx context.Context, call entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return dservice.ToolResult{}, err
	}
	var in ManageRequest
	if err := json.Unmarshal([]byte(call.Input()), &in); err != nil {
		return dservice.ToolResult{}, fmt.Errorf("invalid skill_manage input: %w", err)
	}
	in.Action = strings.TrimSpace(in.Action)
	in.Name = strings.TrimSpace(in.Name)
	if in.Action == "" {
		return dservice.ToolResult{}, errors.New("action is required")
	}
	res, err := tool.manage(ctx, in)
	if err != nil {
		return dservice.ToolResult{}, err
	}
	return dservice.ToolResult{Text: manageText(in, res)}, nil
}

// manageText renders the answer the model reads: the applied change's id
// and digest, the notes the validator left, or every violation that refused
// the call — a refusal is a result the model can fix and retry, not a tool
// failure.
func manageText(in ManageRequest, res ManageResponse) string {
	var b strings.Builder
	if res.Applied {
		fmt.Fprintf(&b, "skill change applied: %s (%s)\nchange: %s\ndigest: %s\n", in.Name, in.Action, res.ChangeID, res.Digest)
	} else {
		b.WriteString("skill change refused:\n")
		for _, v := range res.Violations {
			fmt.Fprintf(&b, "- %s: %s\n", v.Rule, v.Message)
		}
		if len(res.Violations) == 0 {
			b.WriteString("- the change was not applied\n")
		}
	}
	for _, n := range res.Notes {
		fmt.Fprintf(&b, "note: %s\n", n)
	}
	return b.String()
}
