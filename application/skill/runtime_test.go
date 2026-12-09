package skill

import (
	"context"
	"errors"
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

type runtimeCatalog struct {
	file       string
	workspaces []string
}

func (c *runtimeCatalog) List(_ context.Context, workspace string) (repository.SkillCatalog, error) {
	c.workspaces = append(c.workspaces, workspace)
	return repository.SkillCatalog{Skills: []repository.Skill{{Name: "demo", Description: "Demo", Path: filepath.Join(workspace, ".agents", "skills", "demo", "SKILL.md"), Source: "workspace", Digest: "d"}}}, nil
}

func (c *runtimeCatalog) ListAcross(context.Context, string, []string) (repository.SkillCatalog, map[string]string, error) {
	return repository.SkillCatalog{}, nil, errors.New("runtime reads one focus only")
}

func (c *runtimeCatalog) Read(_ context.Context, workspace, name string) (repository.Skill, string, error) {
	c.workspaces = append(c.workspaces, workspace)
	return repository.Skill{Name: name, Path: filepath.Join(workspace, ".agents", "skills", name, "SKILL.md"), Source: "workspace", Digest: "digest"}, c.file, nil
}

type runtimeResources struct {
	workspace string
	name      string
	path      string
	text      string
}

func (r *runtimeResources) ReadResource(_ context.Context, workspace, name, path string) (string, error) {
	r.workspace, r.name, r.path = workspace, name, path
	return r.text, nil
}

func TestRuntimeUsesResolvedWorkspaceForEveryQuery(t *testing.T) {
	resolver := &runtimeResolver{workspace: "/work"}
	catalog := &runtimeCatalog{file: "exact expanded body"}
	resources := &runtimeResources{text: "resource text"}
	rt, err := NewRuntime(RuntimeDeps{Workspace: resolver, Catalog: catalog, Resources: resources})
	if err != nil {
		t.Fatal(err)
	}
	list, err := rt.Catalog(t.Context(), "conv-1")
	if err != nil || len(list.Skills) != 1 {
		t.Fatalf("catalog = %+v %v", list, err)
	}
	read, err := rt.Read(t.Context(), "conv-1", "demo")
	if err != nil {
		t.Fatal(err)
	}
	if read.File != "exact expanded body" || read.Directory != filepath.Dir(read.Path) || read.Source != "workspace" || read.Digest != "digest" {
		t.Fatalf("read = %+v", read)
	}
	text, err := rt.ReadResource(t.Context(), "conv-1", "demo", "refs/a.txt")
	if err != nil || text != "resource text" {
		t.Fatalf("resource = %q %v", text, err)
	}
	if len(resolver.convIDs) != 3 || resolver.convIDs[0] != "conv-1" || catalog.workspaces[0] != "/work" || resources.workspace != "/work" || resources.name != "demo" || resources.path != "refs/a.txt" {
		t.Fatalf("resolution = ids %v catalog %v resource %+v", resolver.convIDs, catalog.workspaces, resources)
	}
}

func TestRuntimeValidatesInputAndPropagatesResolutionFailure(t *testing.T) {
	resolver := &runtimeResolver{err: errors.New("no driver")}
	rt, err := NewRuntime(RuntimeDeps{Workspace: resolver, Catalog: &runtimeCatalog{}, Resources: &runtimeResources{}})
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
