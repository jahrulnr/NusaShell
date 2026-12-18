package appconversation_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	appproject "github.com/jahrulnr/nusashell/application/project"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	"github.com/jahrulnr/nusashell/migration"
)

// The context footer estimates what the next turn will send, so a project's
// instructions count: the room whose committed head carries them measures
// larger than an identical room without — through the same gate the turn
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
	p, err := pa.Create(ctx, appproject.CreateInput{Name: "Site", Folders: []string{t.TempDir()}, Instructions: strings.Repeat(text, 64)})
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

	// An identical room with no project commits a head without the
	// instructions section — the estimate gap is the instructions' own
	// size (≈ 4 KB ⇒ ≈ 1 K tokens), not a token or two of noise.
	if _, err := app.Send(ctx, "plain", "gw1", "m1", "hello", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	without, err := app.ContextFooterStats(ctx, "plain", "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("estimate with the project's instructions = %d, without = %d", withText.Estimate, without.Estimate)
	if diff := withText.Estimate - without.Estimate; diff < 500 {
		t.Fatalf("estimate difference = %d tokens, too small for 4 KB of instructions (with %d, without %d)",
			diff, withText.Estimate, without.Estimate)
	}
}
