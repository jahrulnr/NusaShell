package repoinputqueue

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

var t0 = time.UnixMilli(1_800_000_000_000)

func open(t *testing.T) *Repository {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db)
}

func input(t *testing.T, id, room, gen, text string) entity.AcceptedInput {
	t.Helper()
	rec, err := entity.NewAcceptedInput(id, room, gen, "web", "", text, `{"effort":"high"}`, nil, t0)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func accept(t *testing.T, r *Repository, in entity.AcceptedInput) entity.AcceptedInput {
	t.Helper()
	rec, created, err := r.Accept(context.Background(), in)
	if err != nil || !created {
		t.Fatalf("accept %s: created=%v err=%v", in.InputID(), created, err)
	}
	return rec
}

func TestAcceptAssignsFIFOSequencePerGeneration(t *testing.T) {
	r := open(t)
	ctx := context.Background()
	accept(t, r, input(t, "in_1", "c_1", "g_1", "one"))
	accept(t, r, input(t, "in_2", "c_1", "g_1", "two"))
	// A different room and a different generation each get their own FIFO.
	accept(t, r, input(t, "in_3", "c_2", "g_1", "three"))
	accept(t, r, input(t, "in_4", "c_1", "g_2", "four"))

	q, err := r.Queue(ctx, "c_1", "g_1", t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(q) != 2 || q[0].InputID() != "in_1" || q[1].InputID() != "in_2" {
		t.Fatalf("queue order: %+v", q)
	}
	if q[0].Sequence() != 1 || q[1].Sequence() != 2 {
		t.Fatalf("sequences: %d, %d", q[0].Sequence(), q[1].Sequence())
	}
	q2, err := r.Queue(ctx, "c_1", "g_2", t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(q2) != 1 || q2[0].Sequence() != 1 {
		t.Fatalf("new generation must restart FIFO: %+v", q2)
	}
}

func TestAcceptDedupesSamePayloadAndConflictsDifferent(t *testing.T) {
	r := open(t)
	ctx := context.Background()
	first := accept(t, r, input(t, "in_1", "c_1", "g_1", "same"))

	again, created, err := r.Accept(ctx, input(t, "in_1", "c_1", "g_1", "same"))
	if err != nil || created {
		t.Fatalf("dedupe hit: created=%v err=%v", created, err)
	}
	if again.Sequence() != first.Sequence() || again.InputID() != first.InputID() {
		t.Fatalf("dedupe returned a different acceptance: %+v", again)
	}

	_, _, err = r.Accept(ctx, input(t, "in_1", "c_1", "g_1", "different"))
	if !errors.Is(err, entity.ErrInputConflict) {
		t.Fatalf("different payload under same id: %v", err)
	}
	// Same id under a different room generation is a different payload.
	_, _, err = r.Accept(ctx, input(t, "in_1", "c_1", "g_2", "same"))
	if !errors.Is(err, entity.ErrInputConflict) {
		t.Fatalf("same id, other generation: %v", err)
	}
}

// A dedupe hit on a recalled record refuses: the owner's withdrawal left
// no standing acceptance to answer, so the retry is ErrInputRecalled —
// never a silent ack for words nothing will deliver. The hash check keeps
// its priority: a different payload under the recalled id is still the
// conflict. Persisted and claimed records stay dedupable — their idempotent
// answer is the contract every retry relies on.
func TestAcceptDedupesRefusesRecalledButKeepsLiveStatuses(t *testing.T) {
	r := open(t)
	ctx := context.Background()

	accept(t, r, input(t, "in_rc", "c_1", "g_1", "withdrawn"))
	if err := r.Recall(ctx, "in_rc", t0); err != nil {
		t.Fatal(err)
	}
	_, _, err := r.Accept(ctx, input(t, "in_rc", "c_1", "g_1", "withdrawn"))
	if !errors.Is(err, entity.ErrInputRecalled) {
		t.Fatalf("same-payload retry of a recalled id: %v, want ErrInputRecalled", err)
	}
	_, _, err = r.Accept(ctx, input(t, "in_rc", "c_1", "g_1", "different"))
	if !errors.Is(err, entity.ErrInputConflict) {
		t.Fatalf("different payload on a recalled id: %v, want ErrInputConflict", err)
	}

	// Claimed and persisted records keep answering the standing
	// acceptance — the idempotent retry is their contract.
	accept(t, r, input(t, "in_cl", "c_1", "g_1", "claimed words"))
	if _, err := r.Claim(ctx, "in_cl", "cl_1", t0); err != nil {
		t.Fatal(err)
	}
	again, created, err := r.Accept(ctx, input(t, "in_cl", "c_1", "g_1", "claimed words"))
	if err != nil || created || again.Status() != enum.InputStatusClaimed {
		t.Fatalf("claimed dedupe: created=%v status=%s err=%v", created, again.Status(), err)
	}
	if err := r.MarkPersisted(ctx, "in_cl", t0); err != nil {
		t.Fatal(err)
	}
	again, created, err = r.Accept(ctx, input(t, "in_cl", "c_1", "g_1", "claimed words"))
	if err != nil || created || again.Status() != enum.InputStatusPersisted {
		t.Fatalf("persisted dedupe: created=%v status=%s err=%v", created, again.Status(), err)
	}
}

func TestAcceptRefusesThe129thItem(t *testing.T) {
	r := open(t)
	for i := range entity.MaxQueuedInputs {
		accept(t, r, input(t, fmt.Sprintf("in_%d", i), "c_1", "g_1", "x"))
	}
	_, created, err := r.Accept(context.Background(), input(t, "in_over", "c_1", "g_1", "x"))
	if created || !errors.Is(err, entity.ErrQueueFull) {
		t.Fatalf("129th item: created=%v err=%v", created, err)
	}
}

func TestAcceptRefusesByteOverflow(t *testing.T) {
	r := open(t)
	ctx := context.Background()
	// One record whose body fills the room budget to within a hair, so
	// any second record overflows the 8 MiB cap.
	big, err := entity.NewAcceptedInput("in_big", "c_1", "g_1", "web", "",
		strings.Repeat("x", int(entity.MaxQueuedBytes-100)), "", nil, t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.Accept(ctx, big); err != nil {
		t.Fatalf("first accept: %v", err)
	}
	_, created, err := r.Accept(ctx, input(t, "in_next", "c_1", "g_1", "x"))
	if created || !errors.Is(err, entity.ErrQueueFull) {
		t.Fatalf("byte overflow: created=%v err=%v", created, err)
	}
}

func TestClaimNextDrainsFIFOAndHeldHeadBlocks(t *testing.T) {
	r := open(t)
	ctx := context.Background()
	accept(t, r, input(t, "in_1", "c_1", "g_1", "one"))
	accept(t, r, input(t, "in_2", "c_1", "g_1", "two"))

	// Age the head past the hold rule: ClaimNext must hold it and report
	// the held head unclaimed — the room is blocked, not skipped.
	stale := t0.Add(-entity.HoldAfter - time.Minute)
	if _, err := r.db.ExecContext(ctx, `UPDATE input_queue SET accepted_at = ? WHERE input_id = 'in_1'`, stale.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	head, found, err := r.ClaimNext(ctx, "c_1", "g_1", "w_1", t0)
	if err != nil || !found {
		t.Fatalf("claim: found=%v err=%v", found, err)
	}
	if head.Status() != enum.InputStatusHeld || head.InputID() != "in_1" {
		t.Fatalf("held head must block unclaimed: %+v", head)
	}
	// The younger second input is NOT claimed past the held head.
	if _, found, err := r.ClaimNext(ctx, "c_1", "g_1", "w_1", t0); err != nil || !found {
		t.Fatalf("second claim: found=%v err=%v", found, err)
	}

	// Resume unblocks and keeps FIFO position: the resumed head is not
	// re-held (the owner chose to run it) and claims before in_2.
	if err := r.Resume(ctx, "in_1"); err != nil {
		t.Fatal(err)
	}
	next, found, err := r.ClaimNext(ctx, "c_1", "g_1", "w_1", t0)
	if err != nil || !found {
		t.Fatalf("claim after resume: found=%v err=%v", found, err)
	}
	if next.Status() != enum.InputStatusClaimed || next.InputID() != "in_1" {
		t.Fatalf("resumed head must claim first: %+v", next)
	}
	if err := r.MarkPersisted(ctx, "in_1", t0); err != nil {
		t.Fatal(err)
	}
	// A third input ages behind in_2: the fresh head still drains first —
	// a held tail cannot jump the queue.
	accept(t, r, input(t, "in_h", "c_1", "g_1", "held"))
	stale2 := t0.Add(-entity.HoldAfter - time.Minute)
	if _, err := r.db.ExecContext(ctx, `UPDATE input_queue SET accepted_at = ? WHERE input_id = 'in_h'`, stale2.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	mid, found, err := r.ClaimNext(ctx, "c_1", "g_1", "w_1", t0)
	if err != nil || !found || mid.InputID() != "in_2" || mid.Status() != enum.InputStatusClaimed {
		t.Fatalf("fresh head must claim past the held tail: %+v found=%v err=%v", mid, found, err)
	}
	if err := r.MarkPersisted(ctx, "in_2", t0); err != nil {
		t.Fatal(err)
	}
	// Now in_h is the head: evaluation holds it and it blocks unclaimed.
	head2, found, err := r.ClaimNext(ctx, "c_1", "g_1", "w_1", t0)
	if err != nil || !found || head2.Status() != enum.InputStatusHeld || head2.InputID() != "in_h" {
		t.Fatalf("expected held head in_h, got %+v found=%v err=%v", head2, found, err)
	}
	// Cancel is the other unblock: recall the held head and the room
	// drains empty.
	if err := r.Recall(ctx, "in_h", t0); err != nil {
		t.Fatalf("recall held head: %v", err)
	}
	if _, found, err := r.ClaimNext(ctx, "c_1", "g_1", "w_2", t0); err != nil || found {
		t.Fatalf("queue must be empty after cancel: found=%v err=%v", found, err)
	}
}

func TestClaimNextClaimsFreshHead(t *testing.T) {
	r := open(t)
	ctx := context.Background()
	accept(t, r, input(t, "in_1", "c_1", "g_1", "one"))
	rec, found, err := r.ClaimNext(ctx, "c_1", "g_1", "w_9", t0.Add(time.Hour))
	if err != nil || !found {
		t.Fatalf("claim: found=%v err=%v", found, err)
	}
	if rec.Status() != enum.InputStatusClaimed || rec.InputID() != "in_1" {
		t.Fatalf("claim: %+v", rec)
	}
	// Claimed records leave the open queue.
	q, err := r.Queue(ctx, "c_1", "g_1", t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(q) != 0 {
		t.Fatalf("claimed must leave the open queue: %+v", q)
	}
}

func TestPersistedAndRecallDropBodyAndTerminal(t *testing.T) {
	r := open(t)
	ctx := context.Background()
	accept(t, r, input(t, "in_1", "c_1", "g_1", "body text"))
	if _, found, err := r.ClaimNext(ctx, "c_1", "g_1", "w_1", t0); err != nil || !found {
		t.Fatalf("claim: %v %v", found, err)
	}
	if err := r.MarkPersisted(ctx, "in_1", t0); err != nil {
		t.Fatal(err)
	}
	rec, err := r.Get(ctx, "in_1")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusPersisted || rec.Text() != "" || rec.Payload() != "" || len(rec.Attachments()) != 0 {
		t.Fatalf("persisted tombstone keeps body: %+v", rec)
	}
	if rec.PayloadHash() == "" {
		t.Fatal("tombstone must keep the dedupe hash")
	}
	// Dedupe still resolves a terminal record.
	_, created, err := r.Accept(ctx, input(t, "in_1", "c_1", "g_1", "body text"))
	if err != nil || created {
		t.Fatalf("terminal dedupe: created=%v err=%v", created, err)
	}

	// Recall on waiting works; on claimed it answers already-consumed.
	accept(t, r, input(t, "in_2", "c_1", "g_1", "two"))
	if err := r.Recall(ctx, "in_2", t0); err != nil {
		t.Fatal(err)
	}
	if err := r.Recall(ctx, "in_2", t0); !errors.Is(err, entity.ErrInputTransition) {
		t.Fatalf("double recall: %v", err)
	}
	accept(t, r, input(t, "in_3", "c_1", "g_1", "three"))
	if _, found, err := r.ClaimNext(ctx, "c_1", "g_1", "w_1", t0); err != nil || !found {
		t.Fatalf("claim: %v %v", found, err)
	}
	if err := r.Recall(ctx, "in_3", t0); !errors.Is(err, entity.ErrInputTransition) {
		t.Fatalf("recall after claim must refuse: %v", err)
	}
	// ReleaseClaim recovers it; then persist works.
	if err := r.ReleaseClaim(ctx, "in_3", "w_1"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := r.ClaimNext(ctx, "c_1", "g_1", "w_2", t0); err != nil || !found {
		t.Fatalf("reclaim: %v %v", found, err)
	}
	if err := r.MarkPersisted(ctx, "in_3", t0); err != nil {
		t.Fatal(err)
	}
	// Wrong claim owner cannot release.
	accept(t, r, input(t, "in_4", "c_1", "g_1", "four"))
	if _, found, err := r.ClaimNext(ctx, "c_1", "g_1", "w_3", t0); err != nil || !found {
		t.Fatalf("claim: %v %v", found, err)
	}
	if err := r.ReleaseClaim(ctx, "in_4", "w_wrong"); !errors.Is(err, entity.ErrInputTransition) {
		t.Fatalf("foreign claim release: %v", err)
	}
}

func TestClaimedListsForRecovery(t *testing.T) {
	r := open(t)
	ctx := context.Background()
	accept(t, r, input(t, "in_1", "c_1", "g_1", "one"))
	accept(t, r, input(t, "in_2", "c_2", "g_1", "two"))
	if _, found, err := r.ClaimNext(ctx, "c_1", "g_1", "w_1", t0); err != nil || !found {
		t.Fatalf("claim: %v %v", found, err)
	}
	claimed, err := r.Claimed(ctx, "c_1", "g_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0].InputID() != "in_1" {
		t.Fatalf("claimed set: %+v", claimed)
	}
}

func TestPurgeRoomDropsOnlyThatGeneration(t *testing.T) {
	r := open(t)
	ctx := context.Background()
	accept(t, r, input(t, "in_1", "c_1", "g_1", "one"))
	accept(t, r, input(t, "in_2", "c_1", "g_2", "two"))
	accept(t, r, input(t, "in_3", "c_2", "g_1", "three"))
	if err := r.PurgeRoom(ctx, "c_1", "g_1"); err != nil {
		t.Fatal(err)
	}
	if q, _ := r.Queue(ctx, "c_1", "g_1", t0); len(q) != 0 {
		t.Fatalf("purged generation still has open input: %+v", q)
	}
	if q, _ := r.Queue(ctx, "c_1", "g_2", t0); len(q) != 1 {
		t.Fatalf("other generation must survive: %+v", q)
	}
	if q, _ := r.Queue(ctx, "c_2", "g_1", t0); len(q) != 1 {
		t.Fatalf("other room must survive: %+v", q)
	}
}

func TestPruneDropsTerminalPastTombstoneOnly(t *testing.T) {
	r := open(t)
	ctx := context.Background()
	old := t0.Add(-entity.TombstoneFor - time.Hour)
	oldRec, err := entity.NewAcceptedInput("in_old", "c_1", "g_1", "web", "", "x", "", nil, old)
	if err != nil {
		t.Fatal(err)
	}
	accept(t, r, oldRec)
	if _, found, err := r.ClaimNext(ctx, "c_1", "g_1", "w_1", old); err != nil || !found {
		t.Fatalf("claim: %v %v", found, err)
	}
	// Persisted at the old timestamp: its tombstone is already past the
	// 24h window when Prune runs at t0.
	if err := r.MarkPersisted(ctx, "in_old", old); err != nil {
		t.Fatal(err)
	}
	accept(t, r, input(t, "in_new", "c_1", "g_1", "y"))
	// A held record must never be pruned regardless of age.
	stale := t0.Add(-entity.HoldAfter - time.Minute)
	if _, err := r.db.ExecContext(ctx, `UPDATE input_queue SET accepted_at = ?, status = 'held' WHERE input_id = 'in_new'`, stale.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := r.Prune(ctx, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Get(ctx, "in_old"); err == nil {
		t.Fatal("old tombstone must be pruned")
	}
	if _, err := r.Get(ctx, "in_new"); err != nil {
		t.Fatalf("held must survive prune: %v", err)
	}
}

// TestAcceptedInputSurvivesReopen is the storage half of the restart
// promise: a fresh handle over the same file sees the accepted FIFO and
// drains it in order.
func TestAcceptedInputSurvivesReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "n.db")
	db, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	r := New(db)
	accept(t, r, input(t, "in_1", "c_1", "g_1", "one"))
	accept(t, r, input(t, "in_2", "c_1", "g_1", "two"))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	r2 := New(db2)
	q, err := r2.Queue(ctx, "c_1", "g_1", t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(q) != 2 || q[0].InputID() != "in_1" || q[1].InputID() != "in_2" {
		t.Fatalf("reopened queue lost FIFO: %+v", q)
	}
	rec, found, err := r2.ClaimNext(ctx, "c_1", "g_1", "w_1", t0)
	if err != nil || !found || rec.InputID() != "in_1" || rec.Status() != enum.InputStatusClaimed {
		t.Fatalf("reopened claim: %+v found=%v err=%v", rec, found, err)
	}
}

// HoldInput parks one acceptance under the failed reason without draining
// the room: a waiting record keeps its place and text, a claimed one is
// released under its own claim first, a wrong claim is refused, and a
// younger pending input is untouched.
func TestHoldInputHoldsOneRecordAndKeepsFIFO(t *testing.T) {
	r := open(t)
	ctx := context.Background()
	accept(t, r, input(t, "in_1", "c_1", "g_1", "one"))
	accept(t, r, input(t, "in_2", "c_1", "g_1", "two"))
	accept(t, r, input(t, "in_3", "c_1", "g_1", "three"))

	// A waiting head holds alone; the younger pendings stay waiting.
	if err := r.HoldInput(ctx, "in_1", "", t0); err != nil {
		t.Fatal(err)
	}
	rec, err := r.Get(ctx, "in_1")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusHeld || rec.HoldReason() != enum.InputHoldReasonFailed || rec.Text() != "one" {
		t.Fatalf("held record = %+v", rec)
	}
	if err := r.HoldInput(ctx, "in_1", "", t0); !errors.Is(err, entity.ErrInputTransition) {
		t.Fatalf("re-hold = %v, want transition refusal", err)
	}
	// The held head blocks strict FIFO: nothing behind it claims.
	head, found, err := r.ClaimNext(ctx, "c_1", "g_1", "w_1", t0)
	if err != nil || !found || head.Status() != enum.InputStatusHeld || head.InputID() != "in_1" {
		t.Fatalf("held head must block unclaimed: %+v found=%v err=%v", head, found, err)
	}
	if younger, err := r.Get(ctx, "in_3"); err != nil || younger.Status() != enum.InputStatusWaiting {
		t.Fatalf("younger pending = %+v err=%v, want untouched waiting", younger, err)
	}
	// The owner retries: resume returns it to waiting at its position.
	if err := r.Resume(ctx, "in_1"); err != nil {
		t.Fatal(err)
	}
	claimed, found, err := r.ClaimNext(ctx, "c_1", "g_1", "w_1", t0)
	if err != nil || !found || claimed.InputID() != "in_1" || claimed.Status() != enum.InputStatusClaimed {
		t.Fatalf("claim after resume: %+v found=%v err=%v", claimed, found, err)
	}
	// A claimed record holds only under its own claim id.
	if err := r.HoldInput(ctx, "in_1", "w_wrong", t0); !errors.Is(err, entity.ErrInputTransition) {
		t.Fatalf("wrong claim hold = %v, want transition refusal", err)
	}
	if err := r.HoldInput(ctx, "in_1", "w_1", t0); err != nil {
		t.Fatal(err)
	}
	rec, err = r.Get(ctx, "in_1")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusHeld || rec.ClaimID() != "" || rec.Text() != "one" {
		t.Fatalf("claimed-then-held record = %+v", rec)
	}
}
