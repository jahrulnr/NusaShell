package skill

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type runtimeResolver struct {
	workspace string
	err       error
	convIDs   []string
}

func (r *runtimeResolver) Workspace(_ context.Context, convID string) (string, error) {
	r.convIDs = append(r.convIDs, convID)
	return r.workspace, r.err
}

// runtimeCatalog answers List with the whole canonical catalog — every
// source — and Read with the matching entry, the way the repository's
// precedence-resolved catalog does. The runtime's projection is what the
// tests exercise, not the fake's.
type runtimeCatalog struct {
	skills      []repository.Skill
	diagnostics []string
	files       map[string]string
	workspaces  []string
}

func (c *runtimeCatalog) List(_ context.Context, workspace string) (repository.SkillCatalog, error) {
	c.workspaces = append(c.workspaces, workspace)
	return repository.SkillCatalog{Skills: c.skills, Diagnostics: c.diagnostics}, nil
}

func (c *runtimeCatalog) ListAcross(context.Context, string, []string) (repository.SkillCatalog, map[string]string, error) {
	return repository.SkillCatalog{}, nil, errors.New("runtime reads one focus only")
}

func (c *runtimeCatalog) Read(_ context.Context, workspace, name string) (repository.Skill, string, error) {
	c.workspaces = append(c.workspaces, workspace)
	for _, skill := range c.skills {
		if skill.Name == name {
			return skill, c.files[name], nil
		}
	}
	return repository.Skill{}, "", fmt.Errorf("unknown skill %q", name)
}

func (c *runtimeCatalog) skill(name string) repository.Skill {
	for _, skill := range c.skills {
		if skill.Name == name {
			return skill
		}
	}
	return repository.Skill{}
}

type runtimeResources struct {
	workspace string
	name      string
	path      string
	text      string
	calls     int
}

func (r *runtimeResources) ReadResource(_ context.Context, workspace, name, path string) (string, error) {
	r.calls++
	r.workspace, r.name, r.path = workspace, name, path
	return r.text, nil
}

func (r *runtimeResources) ListResources(context.Context, string, string) (repository.SkillResourceList, error) {
	return repository.SkillResourceList{}, nil
}

// runtimeFixture is one canonical catalog spanning every source: the
// roots the surface serves — builtin, learned, and plugin — and the two
// harness-owned roots it hides.
func runtimeFixture(t *testing.T) (*runtimeCatalog, *runtimeResources, *Runtime) {
	t.Helper()
	catalog := &runtimeCatalog{
		skills: []repository.Skill{
			{Name: "builtin-only", Path: "/builtin/builtin-only/SKILL.md", Source: "builtin", Digest: "db"},
			{Name: "learned-only", Path: "/learned/learned-only/SKILL.md", Source: "nusashell", Digest: "dl"},
			{Name: "global-only", Path: "/home/.agents/skills/global-only/SKILL.md", Source: "global", Digest: "dg"},
			{Name: "workspace-only", Path: "/work/.agents/skills/workspace-only/SKILL.md", Source: "workspace", Digest: "dw"},
			{Name: "demo", Path: "/work/.agents/skills/demo/SKILL.md", Source: "workspace", Digest: "dd"},
			{Name: "demo:helper", Path: "/plugins/demo/skills/helper/SKILL.md", Source: "plugin", Digest: "dp"},
		},
		files: map[string]string{
			"builtin-only":   "builtin body",
			"learned-only":   "learned body",
			"global-only":    "global body",
			"workspace-only": "workspace body",
			"demo":           "workspace demo body",
			"demo:helper":    "plugin body",
		},
	}
	resources := &runtimeResources{text: "resource text"}
	rt, err := NewRuntime(RuntimeDeps{Workspace: &runtimeResolver{workspace: "/work"}, Catalog: catalog, Resources: resources, Python: "/data/python"})
	if err != nil {
		t.Fatal(err)
	}
	return catalog, resources, rt
}

func TestRuntimeCatalogKeepsServedSources(t *testing.T) {
	resolver := &runtimeResolver{workspace: "/work"}
	catalog := &runtimeCatalog{
		skills: []repository.Skill{
			{Name: "builtin-only", Source: "builtin"},
			{Name: "learned-only", Source: "nusashell"},
			{Name: "global-only", Source: "global"},
			{Name: "workspace-only", Source: "workspace"},
			{Name: "demo:helper", Source: "plugin"},
		},
		diagnostics: []string{"one malformed entry"},
	}
	rt, err := NewRuntime(RuntimeDeps{Workspace: resolver, Catalog: catalog, Resources: &runtimeResources{}, Python: "/data/python"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := rt.Catalog(t.Context(), "conv-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Skills) != 3 || got.Skills[0].Name != "builtin-only" || got.Skills[1].Name != "learned-only" || got.Skills[2].Name != "demo:helper" {
		t.Fatalf("catalog skills = %+v", got.Skills)
	}
	if len(got.Diagnostics) != 1 || got.Diagnostics[0] != "one malformed entry" {
		t.Fatalf("diagnostics = %v", got.Diagnostics)
	}
	if len(catalog.workspaces) != 1 || catalog.workspaces[0] != "/work" || len(resolver.convIDs) != 1 || resolver.convIDs[0] != "conv-1" {
		t.Fatalf("resolution = ids %v catalog %v", resolver.convIDs, catalog.workspaces)
	}
}

func TestRuntimeReadServesVisibleSourcesExactly(t *testing.T) {
	catalog, _, rt := runtimeFixture(t)
	for _, name := range []string{"builtin-only", "learned-only", "demo:helper"} {
		read, err := rt.Read(t.Context(), "conv-1", name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		want := catalog.skill(name)
		if read.Name != want.Name || read.Path != want.Path || read.Directory != filepath.Dir(want.Path) ||
			read.Source != want.Source || read.Digest != want.Digest || read.Python != "/data/python" || read.File != catalog.files[name] {
			t.Fatalf("read %s = %+v", name, read)
		}
	}
}

func TestRuntimeReadHidesHarnessSources(t *testing.T) {
	_, _, rt := runtimeFixture(t)
	for _, name := range []string{"global-only", "workspace-only", "demo"} {
		_, err := rt.Read(t.Context(), "conv-1", name)
		if appErr := apperror.As(err); appErr.StatusCode() != 404 || appErr.Error() != fmt.Sprintf("unknown skill %q", name) {
			t.Fatalf("read %s = %v", name, err)
		}
	}
}

func TestRuntimeReadResourceReachesPortOnlyForVisibleSkills(t *testing.T) {
	_, resources, rt := runtimeFixture(t)
	text, err := rt.ReadResource(t.Context(), "conv-1", "learned-only", "refs/note.txt")
	if err != nil || text != "resource text" {
		t.Fatalf("resource = %q %v", text, err)
	}
	if _, err := rt.ReadResource(t.Context(), "conv-1", "demo:helper", "refs/note.txt"); err != nil {
		t.Fatalf("plugin resource = %v", err)
	}
	if resources.calls != 2 || resources.workspace != "/work" || resources.name != "demo:helper" || resources.path != "refs/note.txt" {
		t.Fatalf("resource port = %+v", resources)
	}
	for _, name := range []string{"global-only", "workspace-only", "demo"} {
		if _, err := rt.ReadResource(t.Context(), "conv-1", name, "refs/note.txt"); apperror.As(err).StatusCode() != 404 {
			t.Fatalf("resource %s = %v", name, err)
		}
	}
	if resources.calls != 2 {
		t.Fatalf("hidden skills reached the resource port: %+v", resources)
	}
}

func TestRuntimeUsesResolvedWorkspaceForEveryQuery(t *testing.T) {
	resolver := &runtimeResolver{workspace: "/work"}
	catalog := &runtimeCatalog{
		skills: []repository.Skill{{Name: "learned-only", Path: "/l/learned-only/SKILL.md", Source: "nusashell", Digest: "d"}},
		files:  map[string]string{"learned-only": "exact expanded body"},
	}
	resources := &runtimeResources{text: "resource text"}
	rt, err := NewRuntime(RuntimeDeps{Workspace: resolver, Catalog: catalog, Resources: resources, Python: "/data/python"})
	if err != nil {
		t.Fatal(err)
	}
	list, err := rt.Catalog(t.Context(), "conv-1")
	if err != nil || len(list.Skills) != 1 {
		t.Fatalf("catalog = %+v %v", list, err)
	}
	read, err := rt.Read(t.Context(), "conv-1", "learned-only")
	if err != nil {
		t.Fatal(err)
	}
	if read.File != "exact expanded body" || read.Directory != filepath.Dir(read.Path) || read.Source != "nusashell" || read.Digest != "d" {
		t.Fatalf("read = %+v", read)
	}
	text, err := rt.ReadResource(t.Context(), "conv-1", "learned-only", "refs/a.txt")
	if err != nil || text != "resource text" {
		t.Fatalf("resource = %q %v", text, err)
	}
	if len(resolver.convIDs) != 3 || resolver.convIDs[0] != "conv-1" || catalog.workspaces[0] != "/work" || resources.workspace != "/work" || resources.name != "learned-only" || resources.path != "refs/a.txt" {
		t.Fatalf("resolution = ids %v catalog %v resource %+v", resolver.convIDs, catalog.workspaces, resources)
	}
}

func TestRuntimeValidatesInputAndPropagatesResolutionFailure(t *testing.T) {
	resolver := &runtimeResolver{err: errors.New("no driver")}
	rt, err := NewRuntime(RuntimeDeps{Workspace: resolver, Catalog: &runtimeCatalog{}, Resources: &runtimeResources{}, Python: "/data/python"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Read(t.Context(), "conv-1", " "); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("empty skill name = %v", err)
	}
	if _, err := rt.ReadResource(t.Context(), "conv-1", "demo", " "); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("empty resource path = %v", err)
	}
	if _, err := rt.Catalog(t.Context(), " "); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("empty conversation = %v", err)
	}
	if _, err := rt.Catalog(t.Context(), "conv-1"); err == nil || err.Error() != "no driver" {
		t.Fatalf("resolver error = %v", err)
	}
}

func TestNewRuntimeRefusesMissingDependencies(t *testing.T) {
	if _, err := NewRuntime(RuntimeDeps{}); err == nil {
		t.Fatal("missing dependencies accepted")
	}
}
