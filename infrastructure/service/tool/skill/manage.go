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
// Skill and Digest are the read citation's target: the learned skill and
// the manifest digest a merge or delete was read at.
type ManageEvidence struct {
	Kind   string   `json:"kind"`
	Quote  string   `json:"quote"`
	Call   string   `json:"call"`
	Tool   string   `json:"tool"`
	Turns  []string `json:"turns"`
	Skill  string   `json:"skill"`
	Digest string   `json:"digest"`
}

// ManageSource is one learned skill a merge removes, as the call cites it:
// the name and the manifest digest the pass's read showed.
type ManageSource struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

// ManageRequest is one skill_manage call as the tool parsed it. Action is
// create | patch | write_file | remove_file | merge | delete; the rest are
// the fields that action reads. Files items carry their own evidence — the
// citation a supporting file's content rests on.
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
	Sources     []ManageSource          `json:"sources"`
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
		"Create or change a learned skill through the proposal lifecycle. Actions: create (name, kind, genre, description, body, files), patch (name, old_string, new_string — the span must appear exactly once), write_file (name, file_path under references/, templates/, assets/ or scripts/, file_content), remove_file (name, file_path), merge (name = the surviving learned skill that keeps the broadest source's name, description, body, files, sources = every other learned skill it absorbs — each read in full this pass), delete (name = the learned skill to remove). Genre is procedure (ordered steps plus a verify section, the default) or manual (a reference document: routing sections, a verify section, and every file it names shipped in files). A learned body may end with one \"## Verified\" section saying how it was verified; write it only when a check ran. Every action needs evidence — a quote of an owner line, a call id of a tool call this pass made, or turns — for merge and delete a read citation naming the skill and the manifest digest this pass read it at — and each supporting file a create or write introduces carries its own evidence: scripts/ cite the call that ran; references/, templates/ and assets/ cite the owner's words or the web_fetch, web_search, or read_file call that sourced them. A patch or an overwrite of existing text requires reading that exact path earlier in this pass; a merge or delete requires read_skill on SKILL.md and a read of every manifest file of every skill it touches.",
		json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["create","patch","write_file","remove_file","merge","delete"]},"kind":{"type":"string","enum":["tool","method"],"description":"create only; a patch, merge, or delete keeps the target's kind"},"name":{"type":"string","description":"new skill name for create; the learned skill to change, the merge survivor, or the delete target otherwise"},"description":{"type":"string","description":"create and merge"},"body":{"type":"string","description":"create and merge: the whole SKILL.md body; patch: ignored"},"old_string":{"type":"string","description":"patch: exact text to replace, exactly once"},"new_string":{"type":"string"},"file_path":{"type":"string","description":"write_file/remove_file: path inside references/, templates/, assets/ or scripts/"},"file_content":{"type":"string","description":"write_file only"},"files":{"type":"array","items":{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"},"evidence":{"type":"object","properties":{"kind":{"type":"string","enum":["quote","call","repeat","rewrite"]},"quote":{"type":"string"},"call":{"type":"string","description":"tool-call id, e.g. #12"},"tool":{"type":"string"},"turns":{"type":"array","items":{"type":"string"}}},"required":["kind"]}},"required":["path","content"]},"description":"create and merge: supporting manifest files, each with the evidence its content rests on; a file carried unchanged from a touched skill keeps its own evidence"},"sources":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"digest":{"type":"string","description":"the manifest digest this pass read the skill at"}},"required":["name","digest"]},"description":"merge only: every other learned skill the merged content absorbs"},"genre":{"type":"string","enum":["procedure","manual"],"description":"create and merge; default procedure — manual for a reference document with no required step order"},"evidence":{"type":"object","properties":{"kind":{"type":"string","enum":["quote","call","repeat","rewrite","read"]},"quote":{"type":"string"},"call":{"type":"string","description":"tool-call id, e.g. #12"},"tool":{"type":"string"},"turns":{"type":"array","items":{"type":"string"}},"skill":{"type":"string","description":"read kind: the learned skill read"},"digest":{"type":"string","description":"read kind: the manifest digest read_skill showed"}},"required":["kind"]},"reason":{"type":"string","description":"why the change, shown to the owner; merge and delete must name the quality ground"}},"required":["action","name","evidence"]}`),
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
