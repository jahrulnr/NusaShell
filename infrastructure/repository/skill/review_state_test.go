package reposkill

import (
	"context"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

func TestSQLReviewStatesRoundTrip(t *testing.T) {
	db := openSQL(t)
	states := NewReviewStates(db)
	ctx := context.Background()

	if _, ok, err := states.Get(ctx, "conv:c1"); err != nil || ok {
		t.Fatalf("get before any save: ok=%v err=%v, want a miss", ok, err)
	}
	st := drepo.SkillReviewState{
		Scope: "conv:c1", Label: "a room", Iterations: 7,
		LastPassAt: sqlNow, LastResult: "applied", LastReason: "",
		LastChangeID: "sprop_1", RoomID: "c_review",
	}
	if err := states.Save(ctx, st); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, ok, err := states.Get(ctx, "conv:c1")
	if err != nil || !ok {
		t.Fatalf("get: ok=%v err=%v", ok, err)
	}
	if got.Label != "a room" || got.Iterations != 7 || got.LastResult != "applied" ||
		got.LastChangeID != "sprop_1" || got.RoomID != "c_review" || !got.LastPassAt.Equal(sqlNow) {
		t.Errorf("round trip drifted: %+v", got)
	}

	// A second save upserts the same scope — the pass's finish write.
	st.Iterations = 0
	st.LastResult = "none"
	st.LastPassAt = sqlNow.Add(time.Hour)
	if err := states.Save(ctx, st); err != nil {
		t.Fatalf("re-save: %v", err)
	}
	got, _, _ = states.Get(ctx, "conv:c1")
	if got.Iterations != 0 || got.LastResult != "none" || !got.LastPassAt.Equal(sqlNow.Add(time.Hour)) {
		t.Errorf("upsert drifted: %+v", got)
	}

	list, err := states.List(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 || list[0].Scope != "conv:c1" {
		t.Errorf("list = %+v, want the one row", list)
	}

	scope, ok, err := states.RoomScope(ctx, "c_review")
	if err != nil || !ok || scope != "conv:c1" {
		t.Errorf("room scope = %q ok=%v err=%v, want conv:c1", scope, ok, err)
	}
	if _, ok, _ := states.RoomScope(ctx, "c_other"); ok {
		t.Error("an unknown room answered a scope")
	}
}

// The claim is the one-pass guard across restarts: a live claim refuses a
// second winner, an expired one is taken over, and the update touches no
// other column — a racing trigger cannot clobber the row's state.
func TestSQLReviewStatesClaimInFlight(t *testing.T) {
	db := openSQL(t)
	states := NewReviewStates(db)
	ctx := context.Background()
	now := sqlNow

	won, err := states.ClaimInFlight(ctx, "p1", now, now.Add(20*time.Minute))
	if err != nil || !won {
		t.Fatalf("first claim: won=%v err=%v", won, err)
	}
	// A live claim refuses the next trigger.
	if won, _ := states.ClaimInFlight(ctx, "p1", now.Add(time.Minute), now.Add(40*time.Minute)); won {
		t.Error("a second claim won while the first was live")
	}
	// The claim wrote only its own column — the row still has no pass data.
	st, ok, _ := states.Get(ctx, "p1")
	if !ok || st.LastResult != "" || st.Iterations != 0 {
		t.Errorf("the claim clobbered the row: %+v", st)
	}
	// An expired claim is taken over.
	if won, _ := states.ClaimInFlight(ctx, "p1", now.Add(21*time.Minute), now.Add(41*time.Minute)); !won {
		t.Error("an expired claim refused the next pass")
	}
	// A different scope claims independently.
	if won, _ := states.ClaimInFlight(ctx, "conv:c9", now, now.Add(time.Hour)); !won {
		t.Error("a fresh scope refused its first claim")
	}
}
