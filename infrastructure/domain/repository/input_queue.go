package repository

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// InputQueue is the durable owner-input acceptance store of ADR-0006.
// Every method that changes state commits in one transaction; the port
// owns sequence assignment, dedupe, caps, hold evaluation, and tombstone
// pruning — callers supply records and decisions, never storage shapes.
//
// All queue state is scoped to (roomID, roomGeneration): a record accepted
// under one room incarnation is never claimed, listed, or purged under
// another, even when the room id was reused.
type InputQueue interface {
	// Accept commits one owner input as waiting. It assigns the
	// room-generation sequence and enforces the item/byte caps inside
	// the acceptance transaction. created=false returns the existing
	// acceptance when inputId+payload dedupe hits; a reused inputId
	// with a different payload fails with entity.ErrInputConflict, a
	// dedupe hit on a recalled record with entity.ErrInputRecalled —
	// the withdrawal leaves nothing to dedupe against — and a full
	// queue with entity.ErrQueueFull.
	Accept(ctx context.Context, in entity.AcceptedInput) (rec entity.AcceptedInput, created bool, err error)

	// ClaimNext evaluates the room's hold rule, then claims the head of
	// its open FIFO — one waiting record becomes claimed under claimID.
	// found=false means the room has no waiting or held input. A held
	// head is returned unclaimed: strict FIFO means it blocks the room
	// until the owner resumes or cancels it.
	ClaimNext(ctx context.Context, roomID, generation, claimID string, now time.Time) (rec entity.AcceptedInput, found bool, err error)

	// Claim moves one waiting record to claimed under claimID — the
	// worker's take of a specific acceptance, as opposed to ClaimNext's
	// FIFO pick.
	Claim(ctx context.Context, inputID, claimID string, now time.Time) (entity.AcceptedInput, error)

	// MarkPersisted moves a claimed record to persisted — its canonical
	// user line carrying the same inputId is committed — and drops the
	// body. A record not in claimed fails with entity.ErrInputTransition.
	MarkPersisted(ctx context.Context, inputID string, at time.Time) error

	// Recall withdraws a waiting or held record before claim. A claimed
	// or persisted record fails with entity.ErrInputTransition — the
	// answer is already-consumed.
	Recall(ctx context.Context, inputID string, at time.Time) error

	// RecallClaimed withdraws a claimed record whose message a hook refused
	// before its line was stored (ADR-0023 §6): the words never reached the
	// model, and the record leaves the queue as recalled. A record not in
	// claimed fails with entity.ErrInputTransition.
	RecallClaimed(ctx context.Context, inputID string, at time.Time) error

	// Resume returns a held record to waiting at its original sequence
	// position.
	Resume(ctx context.Context, inputID string) error

	// HoldRoom holds every waiting record of one room generation under
	// the given reason — the failed-turn hold. It answers how many
	// records the hold took.
	HoldRoom(ctx context.Context, roomID, generation string, reason enum.InputHoldReason, at time.Time) (int, error)

	// ResumeReason returns every held record of one room generation
	// carrying the given reason to waiting, in sequence order — the
	// owner send's release of failure holds. It answers how many
	// records resumed.
	ResumeReason(ctx context.Context, roomID, generation string, reason enum.InputHoldReason) (int, error)

	// HoldInput holds one record under the failed reason without
	// draining the room: a waiting acceptance stays put, and a claimed
	// one is released under its claimID first. The owner can still
	// retry or cancel it — strict FIFO keeps its place.
	HoldInput(ctx context.Context, inputID, claimID string, at time.Time) error

	// ReleaseClaim recovers an interrupted claim — claimed back to
	// waiting — only when claimID still owns it.
	ReleaseClaim(ctx context.Context, inputID, claimID string) error

	// Queue lists a room generation's open inputs — waiting and held —
	// in FIFO order after hold evaluation, for the recovery surface and
	// the room DTO.
	Queue(ctx context.Context, roomID, generation string, now time.Time) ([]entity.AcceptedInput, error)

	// Get returns one record by inputId.
	Get(ctx context.Context, inputID string) (entity.AcceptedInput, error)

	// Claimed lists a room generation's claimed records — the set an
	// interrupted execution may still own, for §3 recovery.
	Claimed(ctx context.Context, roomID, generation string) ([]entity.AcceptedInput, error)

	// PurgeRoom removes every non-terminal record of one room
	// generation — the delete path's cancellation.
	PurgeRoom(ctx context.Context, roomID, generation string) error

	// Prune deletes terminal records whose tombstone outlived
	// entity.TombstoneFor. Held records are never pruned.
	Prune(ctx context.Context, now time.Time) error
}
