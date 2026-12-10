package appconversation_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	appproject "github.com/jahrulnr/nusashell/application/project"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	"github.com/jahrulnr/nusashell/migration"
)

// The context footer estimates what the next turn will send, so a project's
// instructions count: the same room measures larger while its project has
// them and smaller once they are cleared — through the same gate the turn
// uses, not a second reading of the project.
func TestContextFooterCountsProjectInstructions(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projects := repoproject.New(db)
	app, _ := appconversation.AgentFixtureForTest(t, appconversation.WithProjects(projects))
	pa := appproject.New(projects, repoworkspace.NewLocal(), nil)

	// ~4 KB of instructions: a fifth of the cap, and plainly visible in an
	// estimate of the next request.
	const text = "Always run the tests before you report, in full sentences. "
	p, err := pa.Create(ctx, "Site", []string{t.TempDir()}, strings.Repeat(text, 64), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Send(ctx, "room", "gw1", "m1", "hello", nil, appjob.SendOptions{Project: p.ID}, nil); err != nil {
		t.Fatal(err)
	}
	withText, err := app.ContextFooterStats(ctx, "room", "", "")
	if err != nil {
		t.Fatal(err)
	}

	// The owner clears the project's instructions: the same room, the same
	// history, a smaller estimate.
	stored, err := projects.Get(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	readAt := stored.UpdatedAt()
	if err := stored.SetInstructions(""); err != nil {
		t.Fatal(err)
	}
	stored.Touch(readAt.Add(time.Minute))
	if err := projects.Update(ctx, stored, readAt); err != nil {
		t.Fatal(err)
	}
	cleared, err := app.ContextFooterStats(ctx, "room", "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("estimate with the project's instructions = %d, cleared = %d", withText.Estimate, cleared.Estimate)
	if withText.Estimate <= cleared.Estimate {
		t.Fatalf("footer estimate %d with instructions, %d without — the instructions are not counted",
			withText.Estimate, cleared.Estimate)
	}
	// The difference is the instructions' own size (≈ 4 KB ⇒ ≈ 1 K tokens),
	// not a token or two of noise.
	if diff := withText.Estimate - cleared.Estimate; diff < 500 {
		t.Fatalf("estimate difference = %d tokens, too small for 4 KB of instructions (with %d, without %d)",
			diff, withText.Estimate, cleared.Estimate)
	}
}
