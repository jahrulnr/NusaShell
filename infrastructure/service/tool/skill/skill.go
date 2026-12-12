// Package skill provides automatic skill discovery and on-demand source reads.
package skill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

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
	schema valueobject.ToolSchema
}

func NewSkillsTool(store drepo.Skills) (dservice.Tool, error) {
	if store == nil {
		return nil, errors.New("skills repository is required")
	}
	schema, err := valueobject.NewToolSchema("skills", "Reports the available skills for the bound workspace. The full catalog is recorded in the conversation at its start and after compaction, and later changes arrive as skills_changed records; call this only when that catalog is missing from context.", json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Optional workspace context; execution uses the workspace bound by the harness"}}}`), true, enum.ToolPermissionGeneral, valueobject.ReadOnly())
	if err != nil {
		return nil, err
	}
	return &SkillsTool{store: store, schema: schema}, nil
}

func NewReadSkillTool(store drepo.Skills) (dservice.Tool, error) {
	if store == nil {
		return nil, errors.New("skills repository is required")
	}
	schema, err := valueobject.NewToolSchema("read_skill", "Read the complete SKILL.md of an available skill by name. The hydrated skills catalog lists names, descriptions and paths. Resolve supporting files relative to the returned skill directory.", json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"Skill name from the hydrated catalog"}},"required":["name"]}`), true, enum.ToolPermissionAgent, valueobject.ReadOnly())
	if err != nil {
		return nil, err
	}
	return &ReadSkillTool{store: store, schema: schema}, nil
}

func (tool *SkillsTool) Schema() valueobject.ToolSchema    { return tool.schema }
func (tool *ReadSkillTool) Schema() valueobject.ToolSchema { return tool.schema }

func (tool *SkillsTool) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	catalog, err := tool.store.List(ctx, dservice.WorkspaceDir(ctx))
	if err != nil {
		return dservice.ToolResult{}, err
	}
	raw, err := json.MarshalIndent(catalog, "", "  ")
	if err != nil {
		return dservice.ToolResult{}, err
	}
	return dservice.ToolResult{Text: string(raw)}, nil
}

// skillsChangedRecord is the name a catalog delta persists under — no
// callable tool owns it, so the model never reads the notice as its own
// call to the skills tool.
const skillsChangedRecord = "skills_changed"

// skillsDeltaEntry is one added or changed skill in a skills_changed
// notice, holding the fields the model reads at their current values.
type skillsDeltaEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	Source      string `json:"source"`
}

// skillsDeltaNotice is the change document a skills_changed record
// carries. It diffs against the live baseline — the last full catalog —
// so a revert renders as empty lists rather than a re-sent catalog.
type skillsDeltaNotice struct {
	Note    string             `json:"note"`
	Added   []skillsDeltaEntry `json:"added"`
	Changed []skillsDeltaEntry `json:"changed"`
	Removed []string           `json:"removed"`
}

// DeltaRecordName names the record a catalog delta persists as.
func (tool *SkillsTool) DeltaRecordName() string { return skillsChangedRecord }

// HydrationDelta compares the baseline catalog with this render on the
// fields the model reads — name, description, path, source — ignoring the
// digest and every other field, so a body-only edit produces nothing. The
// notice is cumulative against the baseline and always carries all three
// lists, sorted by name.
func (tool *SkillsTool) HydrationDelta(baseline, current string) (string, bool, bool) {
	var before, after drepo.SkillCatalog
	if err := json.Unmarshal([]byte(baseline), &before); err != nil {
		return "", false, false
	}
	if err := json.Unmarshal([]byte(current), &after); err != nil {
		return "", false, false
	}
	prior := make(map[string]drepo.Skill, len(before.Skills))
	for _, skill := range before.Skills {
		prior[skill.Name] = skill
	}
	now := make(map[string]drepo.Skill, len(after.Skills))
	for _, skill := range after.Skills {
		now[skill.Name] = skill
	}
	entry := func(skill drepo.Skill) skillsDeltaEntry {
		return skillsDeltaEntry{Name: skill.Name, Description: skill.Description, Path: skill.Path, Source: skill.Source}
	}
	notice := skillsDeltaNotice{
		Note:    "Changes to the skills catalog since the full catalog recorded earlier in this conversation; every other skill is unchanged.",
		Added:   []skillsDeltaEntry{},
		Changed: []skillsDeltaEntry{},
		Removed: []string{},
	}
	for name, skill := range now {
		old, ok := prior[name]
		switch {
		case !ok:
			notice.Added = append(notice.Added, entry(skill))
		case old.Description != skill.Description || old.Path != skill.Path || old.Source != skill.Source:
			notice.Changed = append(notice.Changed, entry(skill))
		}
	}
	for name := range prior {
		if _, ok := now[name]; !ok {
			notice.Removed = append(notice.Removed, name)
		}
	}
	byName := func(a, b skillsDeltaEntry) int { return strings.Compare(a.Name, b.Name) }
	slices.SortFunc(notice.Added, byName)
	slices.SortFunc(notice.Changed, byName)
	slices.Sort(notice.Removed)
	changed := len(notice.Added)+len(notice.Changed)+len(notice.Removed) > 0
	raw, err := json.MarshalIndent(notice, "", "  ")
	if err != nil {
		return "", false, false
	}
	return string(raw), changed, true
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
	skill, text, err := tool.store.Read(ctx, dservice.WorkspaceDir(ctx), input.Name)
	if err != nil {
		return dservice.ToolResult{}, err
	}
	// The turn's scratch pad records that this pass saw the skill's text —
	// the read-before-write rule a managing tool enforces reads it back —
	// and the manifest digest of what it saw, which a merge or delete
	// citation is proven against.
	dservice.TurnStateFrom(ctx).MarkDigest("read", skill.Path, skill.Digest)
	return dservice.ToolResult{Text: fmt.Sprintf("Skill: %s\nPath: %s\nDirectory: %s\n\n%s", skill.Name, skill.Path, filepath.Dir(skill.Path), text)}, nil
}
