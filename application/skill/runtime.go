package skill

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// WorkspaceResolver resolves the workspace the calling thread acts in. The
// conversation application owns that resolution; this use case consumes the
// result and never re-derives project or binding policy itself.
type WorkspaceResolver interface {
	Workspace(ctx context.Context, convID string) (string, error)
}

// RuntimeDeps are the reads a room's runtime skill query needs. Catalog and
// Resources are domain ports: precedence, scanning, plugin expansion, and
// filesystem confinement stay in the repository implementation.
type RuntimeDeps struct {
	Workspace WorkspaceResolver
	Catalog   repository.Skills
	Resources repository.SkillResources
	// Python is the interpreter a skill's scripts run on.
	Python string
}

// Runtime is the read-only skill query use case an agent-facing delivery
// serves. It coordinates workspace resolution with canonical catalog reads
// and intentionally exposes no proposal, ownership, delete, or write method.
// What it serves is projected to the skills NusaShell contributes —
// builtin, learned, and plugin: the ACP harness already owns the
// workspace and global roots.
type Runtime struct {
	deps RuntimeDeps
}

// NewRuntime refuses a partially wired query surface at compose time.
func NewRuntime(deps RuntimeDeps) (*Runtime, error) {
	if deps.Workspace == nil {
		return nil, errors.New("skill runtime needs a workspace resolver")
	}
	if deps.Catalog == nil {
		return nil, errors.New("skill runtime needs a skill catalog")
	}
	if deps.Resources == nil {
		return nil, errors.New("skill runtime needs skill resources")
	}
	if deps.Python == "" {
		return nil, errors.New("skill runtime needs the skills' Python")
	}
	return &Runtime{deps: deps}, nil
}

// Catalog lists this surface's slice of the effective catalog for the
// calling conversation: canonical precedence resolves first, then only
// the sources this surface serves — builtin, learned, and plugin —
// remain. Diagnostics pass through unchanged.
func (r *Runtime) Catalog(ctx context.Context, convID string) (repository.SkillCatalog, error) {
	workspace, err := r.workspace(ctx, convID)
	if err != nil {
		return repository.SkillCatalog{}, err
	}
	catalog, err := r.deps.Catalog.List(ctx, workspace)
	if err != nil {
		return repository.SkillCatalog{}, err
	}
	catalog.Skills = slices.DeleteFunc(catalog.Skills, func(skill repository.Skill) bool {
		return !visibleSource(skill.Source)
	})
	return catalog, nil
}

// RuntimeRead is the structured body of one served skill.
type RuntimeRead struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Directory string `json:"directory"`
	Source    string `json:"source"`
	Digest    string `json:"digest"`
	Python    string `json:"python"`
	File      string `json:"file"`
}

// Read returns one served skill with the exact full file text the
// canonical read resolved.
func (r *Runtime) Read(ctx context.Context, convID, name string) (RuntimeRead, error) {
	if strings.TrimSpace(name) == "" {
		return RuntimeRead{}, apperror.New(400, "skill name is required", nil)
	}
	workspace, err := r.workspace(ctx, convID)
	if err != nil {
		return RuntimeRead{}, err
	}
	skill, file, err := r.visibleSkill(ctx, workspace, name)
	if err != nil {
		return RuntimeRead{}, err
	}
	return RuntimeRead{
		Name:      skill.Name,
		Path:      skill.Path,
		Directory: filepath.Dir(skill.Path),
		Source:    skill.Source,
		Digest:    skill.Digest,
		Python:    r.deps.Python,
		File:      file,
	}, nil
}

// ReadResource returns one supporting UTF-8 text file confined by the
// repository inside the selected skill directory. The skill must be one
// this surface serves; visibility is checked before the resource port
// runs, so a hidden skill's files cannot be read by guessing names.
func (r *Runtime) ReadResource(ctx context.Context, convID, name, path string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", apperror.New(400, "skill name is required", nil)
	}
	if strings.TrimSpace(path) == "" {
		return "", apperror.New(400, "skill resource path is required", nil)
	}
	workspace, err := r.workspace(ctx, convID)
	if err != nil {
		return "", err
	}
	if _, _, err := r.visibleSkill(ctx, workspace, name); err != nil {
		return "", err
	}
	return r.deps.Resources.ReadResource(ctx, workspace, name, path)
}

func (r *Runtime) workspace(ctx context.Context, convID string) (string, error) {
	if strings.TrimSpace(convID) == "" {
		return "", apperror.New(400, "conversation id is required", nil)
	}
	return r.deps.Workspace.Workspace(ctx, convID)
}

// visibleSource reports whether this surface serves a canonical skill
// source: the builtin, learned nusashell, and plugin roots. Workspace and
// global skills belong to the ACP harness's own catalog; plugin skills
// are NusaShell contributions and stay visible.
func visibleSource(source string) bool {
	return source == string(enum.SkillRootBuiltin) ||
		source == string(enum.SkillRootNusashell) ||
		source == string(enum.SkillRootPlugin)
}

// visibleSkill resolves name through the canonical catalog and keeps only
// what this surface serves. A skill a hidden root holds answers as
// unknown, so it cannot be probed by name.
func (r *Runtime) visibleSkill(ctx context.Context, workspace, name string) (repository.Skill, string, error) {
	skill, file, err := r.deps.Catalog.Read(ctx, workspace, name)
	if err != nil {
		return repository.Skill{}, "", err
	}
	if !visibleSource(skill.Source) {
		return repository.Skill{}, "", apperror.New(apperror.StatusNotFound, fmt.Sprintf("unknown skill %q", name), nil)
	}
	return skill, file, nil
}
