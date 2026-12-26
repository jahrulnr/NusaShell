package appmemory

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/redact"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func setupReset(t *testing.T) (*App, *sql.DB, *repoproject.Repository, *bool) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	on := true
	repo := repomemory.New(db)
	projects := repoproject.New(db)
	app := New(Deps{
		Memories: repo, Proposals: repomemory.NewProposals(db), Resets: repo, Projects: projects,
		Rooms: rooms{"c_g": "", "c_p1": "p_1", "c_p2": "p_2"}, Redact: redact.String,
		Enabled: func() bool { return on },
	})
	return app, db, projects, &on
}

func addProject(t *testing.T, ctx context.Context, repo *repoproject.Repository, id, name string) {
	t.Helper()
	p, err := aggregate.NewProject(id, name, []string{"/tmp/" + id}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, p); err != nil {
		t.Fatal(err)
	}
}

func addProposal(t *testing.T, ctx context.Context, db *sql.DB, scope valueobject.MemoryScope, name string) *aggregate.MemoryProposal {
	t.Helper()
	p, err := aggregate.NewMemoryProposal("", aggregate.MemoryProposalInput{
		ConversationID: "c_p1", MessageID: "m_1", Op: enum.MemoryProposalAdd, Scope: scope, Machine: valueobject.LocalMemoryMachine(),
		Type: enum.MemoryTypeUser, Name: name, Description: "Owner said so", Body: "Said in a thread.", Evidence: "I said so",
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := repomemory.NewProposals(db).Add(ctx, p); err != nil {
		t.Fatal(err)
	}
	return p
}

// The owner clears one project's memories and suggestions, or every
// scope's, whatever page filters show — and memory being off does not
// block it.
func TestResetValidatesScopeAndClears(t *testing.T) {
	app, db, projects, on := setupReset(t)
	ctx := context.Background()
	addProject(t, ctx, projects, "p_1", "Alpha")
	addProject(t, ctx, projects, "p_2", "Beta")

	if _, err := app.Save(ctx, "c_g", SaveInput{Name: "editor", Type: "user", Description: "Owner uses Helix", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Save(ctx, "c_p1", SaveInput{Name: "stack", Type: "project", Description: "Postgres", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	addProposal(t, ctx, db, valueobject.GlobalMemoryScope(), "prop-global")
	projScope, _ := valueobject.ProjectMemoryScope("p_1")
	addProposal(t, ctx, db, projScope, "prop-project")
	// A decided suggestion clears with the pending ones.
	decided := addProposal(t, ctx, db, projScope, "prop-decided")
	if err := decided.Dismiss(time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := repomemory.NewProposals(db).Decide(ctx, decided); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []struct{ scope, project string }{
		{"", ""}, {"global", ""}, {"all", "p_1"}, {"project", ""}, {"project", "bad/id"}, {"project", "p_missing"},
	} {
		if _, err := app.Reset(ctx, bad.scope, bad.project); err == nil {
			t.Fatalf("reset %q/%q succeeded", bad.scope, bad.project)
		} else if want := 400; bad.project == "p_missing" {
			if code(err) != 404 {
				t.Fatalf("unknown project: %v", err)
			}
		} else if code(err) != want {
			t.Fatalf("reset %q/%q: %v (want %d)", bad.scope, bad.project, err, want)
		}
	}

	// Memory off does not block the clear.
	*on = false
	res, err := app.Reset(ctx, "project", "p_1")
	if err != nil || res.Scope != "project:p_1" || res.MemoriesRemoved != 1 || res.SuggestionsCleared != 2 {
		t.Fatalf("project reset = %+v, %v", res, err)
	}
	if got, _, err := app.List(ctx, Filter{}); err != nil {
		t.Fatal(err)
	} else {
		for _, v := range got {
			if v.Scope == "project:p_1" {
				t.Fatalf("project memory survived: %+v", v)
			}
		}
	}
	// Resetting the same scope again removes nothing.
	res, err = app.Reset(ctx, "project", "p_1")
	if err != nil || res.MemoriesRemoved != 0 || res.SuggestionsCleared != 0 {
		t.Fatalf("repeat project reset = %+v, %v", res, err)
	}

	// New writes after a reset are ordinary rows the next reset counts.
	*on = true
	if _, err := app.Save(ctx, "c_p1", SaveInput{Name: "fresh", Type: "project", Description: "d", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	addProposal(t, ctx, db, projScope, "prop-fresh")
	if sum, err := app.ResetSummary(ctx); err != nil || sum.Memories != 2 || sum.Suggestions != 2 {
		t.Fatalf("summary before reset all: %+v %v", sum, err)
	}

	res, err = app.Reset(ctx, "all", "")
	if err != nil || res.Scope != "all" || res.MemoriesRemoved != 2 || res.SuggestionsCleared != 2 {
		t.Fatalf("reset all = %+v, %v", res, err)
	}
	if sum, err := app.ResetSummary(ctx); err != nil || sum.Memories != 0 || sum.Suggestions != 0 || len(sum.Projects) != 0 {
		t.Fatalf("summary after reset: %+v %v", sum, err)
	}
}

// The summary counts every status across every scope and names the
// existing projects that hold data — a project with only suggestions
// still lists.
func TestResetSummaryCountsAndNames(t *testing.T) {
	app, db, projects, _ := setupReset(t)
	ctx := context.Background()
	addProject(t, ctx, projects, "p_1", "Alpha")
	addProject(t, ctx, projects, "p_2", "Beta")
	addProject(t, ctx, projects, "p_3", "Gamma")
	addProject(t, ctx, projects, "p_empty", "Empty")

	if _, err := app.Save(ctx, "c_g", SaveInput{Name: "editor", Type: "user", Description: "d", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Save(ctx, "c_p1", SaveInput{Name: "stack", Type: "project", Description: "d", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Save(ctx, "c_p2", SaveInput{Name: "notes", Type: "project", Description: "d", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	res2, err := app.Save(ctx, "c_p2", SaveInput{Name: "extra", Type: "project", Description: "d", Body: "b"})
	if err != nil {
		t.Fatal(err)
	}
	// Archived memories count too.
	if _, err := app.Act(ctx, res2.Memory.ID, "archive", ""); err != nil {
		t.Fatal(err)
	}
	p2Scope, _ := valueobject.ProjectMemoryScope("p_2")
	addProposal(t, ctx, db, p2Scope, "prop-only")
	// Gamma holds one pending suggestion and no memory at all.
	p3Scope, _ := valueobject.ProjectMemoryScope("p_3")
	addProposal(t, ctx, db, p3Scope, "prop-gamma")
	// A project that was deleted leaves its scope's rows behind; the
	// summary still totals them but cannot name a project that is gone.
	if _, err := app.Save(ctx, "c_p1", SaveInput{Name: "stack-2", Type: "project", Description: "d", Body: "b"}); err != nil {
		t.Fatal(err)
	}

	sum, err := app.ResetSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Memories != 5 || sum.Suggestions != 2 {
		t.Fatalf("totals = %+v", sum)
	}
	if len(sum.Projects) != 3 {
		t.Fatalf("projects = %+v", sum.Projects)
	}
	// Sorted by name: Alpha, Beta, Gamma.
	if sum.Projects[0].ID != "p_1" || sum.Projects[0].Name != "Alpha" || sum.Projects[0].Memories != 2 || sum.Projects[0].Suggestions != 0 {
		t.Fatalf("p_1 = %+v", sum.Projects[0])
	}
	if sum.Projects[1].ID != "p_2" || sum.Projects[1].Name != "Beta" || sum.Projects[1].Memories != 2 || sum.Projects[1].Suggestions != 1 {
		t.Fatalf("p_2 = %+v", sum.Projects[1])
	}
	if sum.Projects[2].ID != "p_3" || sum.Projects[2].Name != "Gamma" || sum.Projects[2].Memories != 0 || sum.Projects[2].Suggestions != 1 {
		t.Fatalf("p_3 = %+v", sum.Projects[2])
	}
}
