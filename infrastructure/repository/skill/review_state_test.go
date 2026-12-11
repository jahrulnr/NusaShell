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
		Scope: "conv:c1", Label: "a room",
		LastPassAt: sqlNow, LastResult: "applied", LastReason: "",
		LastChangeID: "sprop_1", RoomID: "c_review",
		LastCalls: 12, LastInput: 172_596, LastOutput: 2_604,
	}
	if err := states.Save(ctx, st); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, ok, err := states.Get(ctx, "conv:c1")
	if err != nil || !ok {
		t.Fatalf("get: ok=%v err=%v", ok, err)
	}
	if got.Label != "a room" || got.LastResult != "applied" ||
		got.LastChangeID != "sprop_1" || got.RoomID != "c_review" || !got.LastPassAt.Equal(sqlNow) {
		t.Errorf("round trip drifted: %+v", got)
	}
	if got.LastCalls != 12 || got.LastInput != 172_596 || got.LastOutput != 2_604 {
		t.Errorf("usage columns drifted: %+v", got)
	}

	// A second save upserts the same scope — the pass's finish write.
	st.LastResult = "none"
	st.LastPassAt = sqlNow.Add(time.Hour)
	if err := states.Save(ctx, st); err != nil {
		t.Fatalf("re-save: %v", err)
	}
	got, _, _ = states.Get(ctx, "conv:c1")
	if got.LastResult != "none" || !got.LastPassAt.Equal(sqlNow.Add(time.Hour)) {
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
	if !ok || st.LastResult != "" {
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

// The per-room counters are the cadence's numerator: adds accumulate on the
// room's own key, a review resets only that room and stamps its mark, and
// the progress read answers every room in id order for the Skills page.
func TestSQLReviewRoomIterations(t *testing.T) {
	db := openSQL(t)
	states := NewReviewStates(db)
	ctx := context.Background()

	if total, err := states.AddRoomIterations(ctx, "p1", "c_a", 5); err != nil || total != 5 {
		t.Fatalf("first add = %d, %v, want 5", total, err)
	}
	if total, err := states.AddRoomIterations(ctx, "p1", "c_a", 3); err != nil || total != 8 {
		t.Fatalf("second add = %d, %v, want 8 — adds accumulate, never overwrite", total, err)
	}
	if total, err := states.AddRoomIterations(ctx, "p1", "c_b", 4); err != nil || total != 4 {
		t.Fatalf("other room add = %d, %v, want 4", total, err)
	}
	// A different scope is a different counter space.
	if total, err := states.AddRoomIterations(ctx, "conv:c_a", "c_a", 2); err != nil || total != 2 {
		t.Fatalf("other scope add = %d, %v, want 2", total, err)
	}

	room, ok, err := states.RoomIterations(ctx, "p1", "c_a")
	if err != nil || !ok || room.Iterations != 8 {
		t.Fatalf("room c_a = %+v ok=%v err=%v, want 8", room, ok, err)
	}
	if _, ok, _ := states.RoomIterations(ctx, "p1", "c_z"); ok {
		t.Error("an unknown room answered a counter")
	}

	progress, err := states.RoomProgress(ctx, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if len(progress) != 2 || progress[0].RoomID != "c_a" || progress[0].Iterations != 8 ||
		progress[1].RoomID != "c_b" || progress[1].Iterations != 4 {
		t.Fatalf("progress = %+v, want c_a=8 then c_b=4 in id order", progress)
	}

	// The review resets only the room it covered and moves only its mark.
	if err := states.ReviewedRoom(ctx, "p1", "c_a", sqlNow); err != nil {
		t.Fatal(err)
	}
	room, _, _ = states.RoomIterations(ctx, "p1", "c_a")
	if room.Iterations != 0 || !room.LastReviewedAt.Equal(sqlNow) {
		t.Fatalf("reviewed room = %+v, want 0 and the mark", room)
	}
	other, _, _ := states.RoomIterations(ctx, "p1", "c_b")
	if other.Iterations != 4 || !other.LastReviewedAt.IsZero() {
		t.Fatalf("untouched room = %+v, want its 4 and no mark", other)
	}
	// A room that never accrued still gets its mark, so its next evidence
	// window starts where this pass ended.
	if err := states.ReviewedRoom(ctx, "p1", "c_c", sqlNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	fresh, ok, _ := states.RoomIterations(ctx, "p1", "c_c")
	if !ok || fresh.Iterations != 0 || !fresh.LastReviewedAt.Equal(sqlNow.Add(time.Hour)) {
		t.Fatalf("freshly marked room = %+v ok=%v", fresh, ok)
	}
}
