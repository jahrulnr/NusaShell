package appconversation

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// A room reads Compacting for the whole of one fold, however many folds bracket
// it, and only a fold's end lets it go. Every compaction path goes through the
// same BeginFold/EndFold pair, so one projection answers for all of them.
func TestCompactingFollowsEveryFold(t *testing.T) {
	app, _, _ := agentFixture(t, enum.ApprovalPolicyAutoAll)
	if app.Compacting("c_fold") {
		t.Fatal("a room with no fold reports compacting")
	}
	app.BeginFold("c_fold")
	app.BeginFold("c_fold")
	if !app.Compacting("c_fold") {
		t.Fatal("a running fold is not reported as compacting")
	}
	app.EndFold("c_fold")
	if !app.Compacting("c_fold") {
		t.Fatal("an inner fold ending cleared the room while an outer fold still runs")
	}
	app.EndFold("c_fold")
	if app.Compacting("c_fold") {
		t.Fatal("a finished fold still reports compacting")
	}
}
