package job

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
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
