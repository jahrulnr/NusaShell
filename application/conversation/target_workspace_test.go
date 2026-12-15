package appconversation

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

type targetProjects struct{ project *aggregate.Project }

func (p targetProjects) Create(context.Context, *aggregate.Project) error { return nil }
func (p targetProjects) Update(context.Context, *aggregate.Project, time.Time) error {
	return nil
}
func (p targetProjects) Get(context.Context, string) (*aggregate.Project, error) {
	return p.project, nil
}
func (p targetProjects) List(context.Context) ([]aggregate.Project, error) { return nil, nil }
func (p targetProjects) Delete(context.Context, string) error              { return nil }

// Workspace is the production resolution the skill MCP runtime consumes: a
// project room answers the project's current primary even when the stored
// room binding is stale.
func TestWorkspaceUsesProjectPrimary(t *testing.T) {
	primary, stale, fallback := t.TempDir(), t.TempDir(), t.TempDir()
	project, err := aggregate.NewProject("p_target", "", []string{primary, t.TempDir()}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	conv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	conv.SetWorkspace(stale)
	if err := conv.SetProject(project.ID()); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	if err := convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	app := New(convs, nil, map[enum.Environment]appjob.EnvironmentDriver{
		enum.EnvironmentLocal: appjob.EnvironmentBundle{WorkspaceStore: repoworkspace.NewLocal(), DefaultRoot: fallback},
	}, config.Config{}, repoconfig.NewLocal(), filepath.Join(t.TempDir(), "config.json"), nil, nil, WithProjects(targetProjects{project: project}), WithCredentials(testCredentials{}))
	t.Cleanup(func() { app.Shutdown(context.Background()) })
	got, err := app.Workspace(t.Context(), conv.ID())
	if err != nil || got != primary {
		t.Fatalf("workspace = %q %v, want project primary %q", got, err, primary)
	}
}
