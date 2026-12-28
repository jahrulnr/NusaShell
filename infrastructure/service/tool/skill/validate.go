package skill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ValidateResponse is the use case's answer: the draft's name, whether it
// broke no rule, every violation that refused it, and the advisory notes.
type ValidateResponse struct {
	Name       string            `json:"name"`
	Valid      bool              `json:"valid"`
	Violations []ManageViolation `json:"violations"`
	Notes      []string          `json:"notes"`
	// Citable lists the builder room's calls a file citation can rest on;
	// nil outside a builder room.
	Citable []string `json:"citable"`
}

// ValidateFunc is the application/skill.ValidateDir seam, injected by
// composition: the tool owns the schema, the path resolution, and the call
// shape, the use case owns the rules. It must never write anything.
type ValidateFunc func(ctx context.Context, path, kind, genre string) (ValidateResponse, error)

// SkillValidateTool checks a staged skill directory against the rules the
// learned-skill catalog enforces — the on-disk half of admission, with no
// writes. Evidence is not checked here; skill_manage proves it when the
// skill is submitted.
type SkillValidateTool struct {
	validate ValidateFunc
	schema   valueobject.ToolSchema
}

func NewSkillValidateTool(validate ValidateFunc) (dservice.Tool, error) {
	if validate == nil {
		return nil, errors.New("a skill validate function is required")
	}
	schema, err := valueobject.NewToolSchema(
		"skill_validate",
		"Check a staged skill directory against the rules the learned-skill catalog enforces, without writing anything: the frontmatter keys, the name and description, the genre's body contract (procedure: ## Steps and ## Verify within the size caps; manual: routing sections and every named file shipped), the supporting-file layout under references/, templates/, assets/ and scripts/, the content scan, and overlap with the live catalog. Evidence is not checked here; skill_manage proves it when the skill is submitted. In a skill builder thread the result also lists the calls that can be cited as evidence, with their ids. Run it after each edit until it reports no violations.",
		json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"the skill directory holding SKILL.md: absolute, or relative to the thread's workspace"},"kind":{"type":"string","enum":["tool","method"],"description":"default method"},"genre":{"type":"string","enum":["procedure","manual"],"description":"default procedure"}},"required":["path"]}`),
		true,
		enum.ToolPermissionAgent,
		valueobject.ReadOnly(),
	)
	if err != nil {
		return nil, err
	}
	return &SkillValidateTool{validate: validate, schema: schema}, nil
}

func (tool *SkillValidateTool) Schema() valueobject.ToolSchema { return tool.schema }

func (tool *SkillValidateTool) Execute(ctx context.Context, call entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return dservice.ToolResult{}, err
	}
	var in struct {
		Path  string `json:"path"`
		Kind  string `json:"kind"`
		Genre string `json:"genre"`
	}
	if err := json.Unmarshal([]byte(call.Input()), &in); err != nil {
		return dservice.ToolResult{}, fmt.Errorf("invalid skill_validate input: %w", err)
	}
	in.Path = strings.TrimSpace(in.Path)
	if in.Path == "" {
		return dservice.ToolResult{}, errors.New("path is required")
	}
	if !filepath.IsAbs(in.Path) {
		workspace := dservice.HostFolder(ctx)
		if workspace == "" {
			return dservice.ToolResult{}, errors.New("path is relative and the turn has no workspace to resolve it against")
		}
		in.Path = filepath.Join(workspace, in.Path)
	}
	// A confined turn — a builder room's, say — validates inside its own
	// staging folder only; an absolute path outside it is refused like the
	// file tools refuse it.
	if dservice.ConfinedWorkspace(ctx) {
		root := filepath.Clean(dservice.HostFolder(ctx))
		rel, err := filepath.Rel(root, filepath.Clean(in.Path))
		if root == "." || root == "" || err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return dservice.ToolResult{}, errors.New("path is outside this room's workspace")
		}
	}
	res, err := tool.validate(ctx, in.Path, strings.TrimSpace(in.Kind), strings.TrimSpace(in.Genre))
	if err != nil {
		return dservice.ToolResult{}, err
	}
	return dservice.ToolResult{Text: validateText(res)}, nil
}

// validateText renders the answer the model reads: the verdict line, every
// violation that refused the draft, then the advisory notes.
func validateText(res ValidateResponse) string {
	var b strings.Builder
	if res.Valid {
		fmt.Fprintf(&b, "valid: %s\n", res.Name)
	} else {
		fmt.Fprintf(&b, "invalid: %s — %d violations\n", res.Name, len(res.Violations))
	}
	for _, v := range res.Violations {
		fmt.Fprintf(&b, "- [%s] %s\n", v.Rule, v.Message)
	}
	for _, n := range res.Notes {
		fmt.Fprintf(&b, "note: %s\n", n)
	}
	if res.Citable != nil {
		if len(res.Citable) == 0 {
			b.WriteString("calls you can cite: none yet\n")
		} else {
			b.WriteString("calls you can cite (id tool: what):\n")
			for _, c := range res.Citable {
				fmt.Fprintf(&b, "- %s\n", c)
			}
		}
	}
	return b.String()
}
