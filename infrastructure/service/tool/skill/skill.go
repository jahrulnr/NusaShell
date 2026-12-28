// Package skill provides automatic skill discovery and on-demand source reads.
package skill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	appskill "github.com/jahrulnr/nusashell/application/skill"
	skillassets "github.com/jahrulnr/nusashell/assets/skills"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Builtins is the shipped skill tree, copied by the repository at bootstrap.
func Builtins() fs.FS {
	return skillassets.Builtins()
}

type SkillsTool struct {
	store  drepo.Skills
	schema valueobject.ToolSchema
}
type ReadSkillTool struct {
	store  drepo.Skills
	python string
	schema valueobject.ToolSchema
}

func NewSkillsTool(store drepo.Skills) (dservice.Tool, error) {
	if store == nil {
		return nil, errors.New("skills repository is required")
	}
	schema, err := valueobject.NewToolSchema("skills", "Lists the skills available for the bound workspace, one line each. The same list is in your system prompt and changes arrive as reminders; call this only when you need the current list.", json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Optional workspace context; execution uses the workspace bound by the harness"}}}`), true, enum.ToolPermissionGeneral, valueobject.ReadOnly())
	if err != nil {
		return nil, err
	}
	return &SkillsTool{store: store, schema: schema}, nil
}

// NewReadSkillTool takes the interpreter a skill's scripts run on beside the
// catalog, because a skill that has scripts is only usable with one.
func NewReadSkillTool(store drepo.Skills, python string) (dservice.Tool, error) {
	if store == nil {
		return nil, errors.New("skills repository is required")
	}
	if python == "" {
		return nil, errors.New("the skills' Python is required")
	}
	schema, err := valueobject.NewToolSchema("read_skill", "Read the complete SKILL.md of an available skill by name. The hydrated skills catalog lists names, descriptions and paths. Resolve supporting files relative to the returned skill directory.", json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"Skill name from the hydrated catalog"}},"required":["name"]}`), true, enum.ToolPermissionAgent, valueobject.ReadOnly())
	if err != nil {
		return nil, err
	}
	return &ReadSkillTool{store: store, python: python, schema: schema}, nil
}

func (tool *SkillsTool) Schema() valueobject.ToolSchema    { return tool.schema }
func (tool *ReadSkillTool) Schema() valueobject.ToolSchema { return tool.schema }

func (tool *SkillsTool) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	catalog, err := tool.store.List(ctx, dservice.HostFolder(ctx))
	if err != nil {
		return dservice.ToolResult{}, err
	}
	return dservice.ToolResult{Text: appskill.RenderCatalog(catalog)}, nil
}

// skillsChangedRecord is the name a catalog delta persists under — no
// callable tool owns it, so the model never reads the notice as its own
// call to the skills tool.
const skillsChangedRecord = "skills_changed"

// DeltaRecordName names the record a catalog delta persists as.
func (tool *SkillsTool) DeltaRecordName() string { return skillsChangedRecord }

// HydrationDelta compares the baseline catalog with this render; the
// comparison itself lives in application/skill so the committed head's
// skills section diffs against the same announced baseline.
func (tool *SkillsTool) HydrationDelta(baseline, current string) (string, bool, bool) {
	return appskill.CatalogDelta(baseline, current)
}

func (tool *ReadSkillTool) Execute(ctx context.Context, call entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return dservice.ToolResult{}, err
	}
	var input struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(call.Input()), &input); err != nil {
		return dservice.ToolResult{}, fmt.Errorf("invalid read_skill input: %w", err)
	}
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" {
		return dservice.ToolResult{}, errors.New("name is required")
	}
	skill, text, err := tool.store.Read(ctx, dservice.HostFolder(ctx), input.Name)
	if err != nil {
		return dservice.ToolResult{}, err
	}
	// The turn's scratch pad records that this pass saw the skill's text —
	// the read-before-write rule a managing tool enforces reads it back —
	// and the manifest digest of what it saw, which a merge or delete
	// citation is proven against.
	dservice.TurnStateFrom(ctx).MarkDigest("read", skill.Path, skill.Digest)
	head := fmt.Sprintf("Skill: %s\nPath: %s\nDirectory: %s\n", skill.Name, skill.Path, filepath.Dir(skill.Path))
	// The interpreter is on NusaShell's own machine and outside every sandbox,
	// so a room that runs its commands elsewhere is not pointed at it.
	if _, sandboxed := dservice.SandboxFrom(ctx); !sandboxed && dservice.Machine(ctx) == "" {
		head += "Python: " + tool.python + "\n"
	}
	return dservice.ToolResult{Text: head + "\n" + text}, nil
}
