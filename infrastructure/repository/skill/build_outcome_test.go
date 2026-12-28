package reposkill

import (
	"context"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// The outcome row is one per room: a refusal replaces a refusal, an
// install replaces a refusal, and nothing replaces an install.
func TestSQLBuildOutcomesRecord(t *testing.T) {
	db := openSQL(t)
	outcomes := NewSkillBuildOutcomes(db)
	ctx := context.Background()

	refused := drepo.SkillBuildOutcome{
		RoomID: "c_b1", Result: enum.SkillBuildRefused, Skill: "release-notes",
		Reason: "the learned library is full", At: sqlNow,
	}
	if err := outcomes.Record(ctx, refused); err != nil {
		t.Fatalf("record refused: %v", err)
	}
	got, err := outcomes.All(ctx)
	if err != nil {
		t.Fatalf("all: %v", err)
	}
	if o := got["c_b1"]; o.Result != enum.SkillBuildRefused || o.Skill != "release-notes" ||
		o.Reason != "the learned library is full" || !o.At.Equal(sqlNow) {
		t.Fatalf("round trip drifted: %+v", o)
	}

	// A second refusal rewrites the row — the latest answer is the one
	// the list and the resubmit read.
	refused.Reason = "the name is taken"
	refused.At = sqlNow.Add(time.Hour)
	if err := outcomes.Record(ctx, refused); err != nil {
		t.Fatalf("re-record refused: %v", err)
	}
	got, _ = outcomes.All(ctx)
	if o := got["c_b1"]; o.Reason != "the name is taken" || !o.At.Equal(sqlNow.Add(time.Hour)) {
		t.Fatalf("refused did not replace refused: %+v", o)
	}

	// An install replaces the refusal and carries its change id.
	installed := drepo.SkillBuildOutcome{
		RoomID: "c_b1", Result: enum.SkillBuildInstalled, Skill: "release-notes",
		ChangeID: "sprop_9", At: sqlNow.Add(2 * time.Hour),
	}
	if err := outcomes.Record(ctx, installed); err != nil {
		t.Fatalf("record installed: %v", err)
	}
	got, _ = outcomes.All(ctx)
	if o := got["c_b1"]; o.Result != enum.SkillBuildInstalled || o.ChangeID != "sprop_9" || o.Reason != "" {
		t.Fatalf("installed did not replace refused: %+v", o)
	}

	// A refusal never replaces an install — the one statement decides it.
	refused.At = sqlNow.Add(3 * time.Hour)
	if err := outcomes.Record(ctx, refused); err != nil {
		t.Fatalf("record refused over installed: %v", err)
	}
	got, _ = outcomes.All(ctx)
	if o := got["c_b1"]; o.Result != enum.SkillBuildInstalled || o.ChangeID != "sprop_9" {
		t.Fatalf("a refusal replaced an install: %+v", o)
	}
}

// Prune drops only the rows of rooms that are gone and old: a room on the
// keep list keeps its row whatever its age, and a row written at or after
// before survives even when its room is not kept — a room created after
// keep was read never loses its outcome to this sweep.
func TestSQLBuildOutcomesPrune(t *testing.T) {
	db := openSQL(t)
	outcomes := NewSkillBuildOutcomes(db)
	ctx := context.Background()
	before := sqlNow.Add(24 * time.Hour)

	rows := []drepo.SkillBuildOutcome{
		{RoomID: "c_keep", Result: enum.SkillBuildRefused, Skill: "a", At: sqlNow},
		{RoomID: "c_gone_old", Result: enum.SkillBuildRefused, Skill: "b", At: sqlNow},
		{RoomID: "c_gone_new", Result: enum.SkillBuildRefused, Skill: "c", At: before},
		{RoomID: "c_gone_future", Result: enum.SkillBuildRefused, Skill: "d", At: before.Add(time.Millisecond)},
	}
	for _, o := range rows {
		if err := outcomes.Record(ctx, o); err != nil {
			t.Fatalf("record %s: %v", o.RoomID, err)
		}
	}
	if err := outcomes.Prune(ctx, []string{"c_keep"}, before); err != nil {
		t.Fatalf("prune: %v", err)
	}
	got, err := outcomes.All(ctx)
	if err != nil {
		t.Fatalf("all: %v", err)
	}
	for _, id := range []string{"c_keep", "c_gone_new", "c_gone_future"} {
		if _, ok := got[id]; !ok {
			t.Errorf("row %s was pruned but must stay", id)
		}
	}
	if _, ok := got["c_gone_old"]; ok {
		t.Error("the gone room's old row was not pruned")
	}

	// An empty keep prunes every row older than before.
	if err := outcomes.Prune(ctx, nil, before.Add(2*time.Hour)); err != nil {
		t.Fatalf("prune all: %v", err)
	}
	got, _ = outcomes.All(ctx)
	if len(got) != 0 {
		t.Fatalf("prune with empty keep left %+v", got)
	}
}
