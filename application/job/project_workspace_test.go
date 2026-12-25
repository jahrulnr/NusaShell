package job

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

type workspaceProjects struct {
	project *aggregate.Project
	err     error
}

func (p workspaceProjects) Create(context.Context, *aggregate.Project) error { return nil }
func (p workspaceProjects) Update(context.Context, *aggregate.Project, time.Time) error {
	return nil
}
func (p workspaceProjects) Get(context.Context, string) (*aggregate.Project, error) {
	return p.project, p.err
}
func (p workspaceProjects) List(context.Context) ([]aggregate.Project, error) { return nil, nil }
func (p workspaceProjects) Delete(context.Context, string) error              { return nil }

func workspaceConversation(t *testing.T, binding, projectID string) *aggregate.Conversation {
	t.Helper()
	conv, err := aggregate.NewConversation("c_test")
	if err != nil {
		t.Fatal(err)
	}
	conv.SetWorkspace(binding)
	if projectID != "" {
		if err := conv.SetProject(projectID); err != nil {
			t.Fatal(err)
		}
	}
	return conv
}

func TestResolveTurnWorkspaceFollowsTheTurnsProjectResolution(t *testing.T) {
	primary, extra, binding, fallback := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	project, err := aggregate.NewProject("p_test", "", []string{primary, extra}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	driver := EnvironmentBundle{DefaultRoot: fallback}

	conv := workspaceConversation(t, binding, project.ID())
	got, err := ResolveTurnWorkspace(t.Context(), conv, driver, workspaceProjects{project: project})
	if err != nil || got != primary {
		t.Fatalf("project resolution = %q %v, want primary", got, err)
	}
	if conv.Workspace() != binding {
		t.Fatalf("resolution mutated the room binding to %q", conv.Workspace())
	}

	conv = workspaceConversation(t, binding, "")
	got, err = ResolveTurnWorkspace(t.Context(), conv, driver, workspaceProjects{})
	if err != nil || got != binding {
		t.Fatalf("bound room = %q %v, want binding", got, err)
	}

	conv = workspaceConversation(t, binding, project.ID())
	got, err = ResolveTurnWorkspace(t.Context(), conv, driver, workspaceProjects{err: apperror.NewNotFoundError("project", nil)})
	if err != nil || got != binding {
		t.Fatalf("missing project = %q %v, want existing binding", got, err)
	}

	conv = workspaceConversation(t, "", "")
	got, err = ResolveTurnWorkspace(t.Context(), conv, driver, nil)
	if err != nil || got != fallback {
		t.Fatalf("unbound room = %q %v, want fallback", got, err)
	}
}

// TestApplyProjectSandboxedBindsOutermostFolders is the #395 file-tool
// half of the nested-folder rule: a marked room's workspace and extras
// are the same resolved outermost list the sandbox grants, so a file
// tool can never reach through a spelling the grant dropped.
func TestApplyProjectSandboxedBindsOutermostFolders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs privileges on Windows")
	}
	base := t.TempDir()
	outer := filepath.Join(base, "outer")
	sub := filepath.Join(outer, "sub")
	other := filepath.Join(base, "other")
	secret := filepath.Join(base, "secret")
	for _, dir := range []string{outer, other, secret} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	real := func(path string) string { return system.RealPath(path) }

	project, err := aggregate.NewProject("p_test", "", []string{outer, sub, other}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	d := Deps{Projects: workspaceProjects{project: project}}

	// sub is a real folder inside outer: the room binds outer alone.
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	conv := workspaceConversation(t, "", project.ID())
	if err := conv.SetSandboxed(); err != nil {
		t.Fatal(err)
	}
	extra, err := d.applyProject(t.Context(), conv)
	if err != nil {
		t.Fatal(err)
	}
	if want := real(outer); conv.Workspace() != want {
		t.Fatalf("sandboxed workspace = %q, want %q", conv.Workspace(), want)
	}
	if want := []string{real(other)}; !slices.Equal(extra, want) {
		t.Fatalf("sandboxed extras = %v, want %v", extra, want)
	}

	// The swap: sub becomes a link to a folder outside the project. The
	// parent chain still covers it, so the binding never names the
	// link's target.
	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, sub); err != nil {
		t.Fatal(err)
	}
	conv = workspaceConversation(t, "", project.ID())
	if err := conv.SetSandboxed(); err != nil {
		t.Fatal(err)
	}
	extra, err = d.applyProject(t.Context(), conv)
	if err != nil {
		t.Fatal(err)
	}
	if want := real(outer); conv.Workspace() != want {
		t.Fatalf("swapped workspace = %q, want %q", conv.Workspace(), want)
	}
	if want := []string{real(other)}; !slices.Equal(extra, want) {
		t.Fatalf("swapped extras = %v, want %v", extra, want)
	}

	// A nested primary folds up to the folder that covers it.
	project2, err := aggregate.NewProject("p_test2", "", []string{sub, outer}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	d2 := Deps{Projects: workspaceProjects{project: project2}}
	conv = workspaceConversation(t, "", project2.ID())
	if err := conv.SetSandboxed(); err != nil {
		t.Fatal(err)
	}
	if _, err := d2.applyProject(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if want := real(outer); conv.Workspace() != want {
		t.Fatalf("nested-primary workspace = %q, want %q", conv.Workspace(), want)
	}

	// An unmarked room keeps the raw project folders — the resolution
	// is the sandbox's rule, not every room's.
	conv = workspaceConversation(t, "", project.ID())
	extra, err = d.applyProject(t.Context(), conv)
	if err != nil {
		t.Fatal(err)
	}
	if conv.Workspace() != outer {
		t.Fatalf("unmarked workspace = %q, want the raw primary %q", conv.Workspace(), outer)
	}
	if want := []string{sub, other}; !slices.Equal(extra, want) {
		t.Fatalf("unmarked extras = %v, want the raw extras %v", extra, want)
	}
}

func TestResolveTurnWorkspacePropagatesProjectReadFailure(t *testing.T) {
	project, err := aggregate.NewProject("p_test", "", []string{t.TempDir()}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	conv := workspaceConversation(t, t.TempDir(), project.ID())
	broken := errors.New("project store broken")
	if _, err := ResolveTurnWorkspace(t.Context(), conv, EnvironmentBundle{}, workspaceProjects{err: broken}); !errors.Is(err, broken) {
		t.Fatalf("project error = %v", err)
	}
}
