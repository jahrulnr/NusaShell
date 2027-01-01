package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// AcceptedInput is the durable record of one owner input acceptance
// (ADR-0006 §2): committed to SQLite before its ack, FIFO-ordered inside
// one room incarnation, deduplicated by the caller's inputId. Its fields
// are unexported — callers read through getters and move status only
// through the transition methods, so legality has exactly one definition.
//
// Payload is the per-turn replay document the accepting path serialized —
// provider/model/agent overrides, effort, references, annotations, and
// provenance — opaque to the domain and to storage. Attachments holds
// upload/pick ids only; queue records never duplicate attachment bytes.
type AcceptedInput struct {
	inputID        string
	sequence       int64 // per-room-generation FIFO position, assigned at accept
	roomID         string
	roomGeneration string
	origin         string // accepting surface: web, api, channel, relay, ...
	targetTurnID   string // steer target; "" for ordinary next-turn input
	text           string
	payload        string
	attachments    []string
	payloadHash    string // dedupe fingerprint kept after the body drops
	acceptedAt     time.Time
	status         enum.InputStatus
	claimID        string
	claimAt        time.Time
	// heldAt marks that hold evaluation already held this record once.
	// A resumed record keeps the mark, so evaluation never re-holds an
	// input the owner chose to run — resume means "drain it anyway".
	heldAt time.Time
	// holdReason says why the record is held — aged by the 12-hour rule
	// or failed by a turn that ended failed or owner-stopped. Meaningful
	// only while held; Resume clears it.
	holdReason enum.InputHoldReason
	resolvedAt time.Time // set entering persisted/recalled; prune reads it
}

// The acceptance bounds of ADR-0006 §5, owned here so the repository
// enforces the same numbers the domain decided.
const (
	// MaxQueuedInputs bounds waiting+held records per room generation.
	MaxQueuedInputs = 128
	// MaxQueuedBytes bounds combined body plus metadata per room
	// generation, in bytes.
	MaxQueuedBytes = int64(8) << 20
	// HoldAfter is the age at which a waiting input becomes held.
	HoldAfter = 12 * time.Hour
	// TombstoneFor is how long a terminal record keeps its dedupe
	// identity before the row may be pruned.
	TombstoneFor = 24 * time.Hour
	// InputRecordOverhead is the fixed per-record byte cost the queue
	// accounting adds on top of text, payload, and attachment ids —
	// ids, timestamps, and status vocabulary.
	InputRecordOverhead = 64
)

// The acceptance failures a caller maps at the edge. The domain reports
// plain sentinels (domain rule 9); delivery decides the status code.
var (
	// ErrInputTransition refuses a lifecycle move the record's status
	// does not allow — including recall after claim.
	ErrInputTransition = errors.New("entity: illegal accepted-input transition")
	// ErrInputConflict refuses an inputId reused with a different
	// payload.
	ErrInputConflict = errors.New("entity: input id accepted with a different payload")
	// ErrInputRecalled refuses an inputId whose acceptance the owner
	// already withdrew: a same-payload retry finds no standing
	// acceptance to dedupe against, and answering it as accepted would
	// promise delivery nothing will ever make.
	ErrInputRecalled = errors.New("entity: input id was recalled")
	// ErrQueueFull refuses an acceptance that would exceed the room
	// generation's item or byte cap.
	ErrQueueFull = errors.New("entity: room input queue is full")
)

// QueueAdmits is the cap predicate: one more record fits only while the
// open count stays under MaxQueuedInputs and the summed bytes stay within
// MaxQueuedBytes.
func QueueAdmits(openCount int, openBytes, addBytes int64) bool {
	return openCount < MaxQueuedInputs && openBytes+addBytes <= MaxQueuedBytes
}

// InputQueueBytes is the storage byte cost of one record's body plus
// metadata — the formula the repository's cap check sums and
// AcceptedInput.Bytes reports, kept in one place so they cannot drift.
func InputQueueBytes(text, payload, attachmentsJSON, inputID, roomID, generation, origin, targetTurn string) int64 {
	return InputQueueBytesLen(int64(len(text)), int64(len(payload)), int64(len(attachmentsJSON)),
		int64(len(inputID)), int64(len(roomID)), int64(len(generation)), int64(len(origin)), int64(len(targetTurn)))
}

// InputQueueBytesLen is InputQueueBytes over already-measured lengths —
// the repository sums stored column lengths without materializing bodies.
func InputQueueBytesLen(textN, payloadN, attachmentsN, inputIDN, roomIDN, generationN, originN, targetTurnN int64) int64 {
	return textN + payloadN + attachmentsN + inputIDN + roomIDN + generationN + originN + targetTurnN + InputRecordOverhead
}

// NewAcceptedInput builds the record an acceptance commits. The ids and
// origin are required; the body may be text, payload, attachments, or any
// mix — an attachment-only submission is still input. A fresh record is
// born waiting: the successful insert is the acceptance event (§3).
func NewAcceptedInput(inputID, roomID, roomGeneration, origin, targetTurnID, text, payload string, attachments []string, acceptedAt time.Time) (AcceptedInput, error) {
	if inputID == "" || roomID == "" || roomGeneration == "" || origin == "" {
		return AcceptedInput{}, errors.New("entity: accepted input requires id, room, generation, and origin")
	}
	if acceptedAt.IsZero() {
		return AcceptedInput{}, errors.New("entity: accepted input requires an acceptance time")
	}
	if attachments == nil {
		attachments = []string{}
	}
	return AcceptedInput{
		inputID: inputID, roomID: roomID, roomGeneration: roomGeneration, origin: origin,
		targetTurnID: targetTurnID, text: text, payload: payload, attachments: attachments,
		acceptedAt: acceptedAt, status: enum.InputStatusWaiting,
	}, nil
}

// RestoreAcceptedInput rehydrates one stored row — the repository's
// projection back into the record, status included. It validates only
// that the stored status parses; legality of future moves stays with the
// transition methods.
func RestoreAcceptedInput(inputID, roomID, roomGeneration, origin, targetTurnID string, sequence int64,
	text, payload string, attachments []string, payloadHash string, acceptedAt time.Time,
	status enum.InputStatus, claimID string, claimAt, heldAt, resolvedAt time.Time,
	holdReason enum.InputHoldReason) (AcceptedInput, error) {
	if _, ok := enum.ParseInputStatus(status.String()); !ok {
		return AcceptedInput{}, fmt.Errorf("entity: unknown accepted-input status %q", status)
	}
	if holdReason != "" {
		if _, ok := enum.ParseInputHoldReason(holdReason.String()); !ok {
			return AcceptedInput{}, fmt.Errorf("entity: unknown accepted-input hold reason %q", holdReason)
		}
	}
	if attachments == nil {
		attachments = []string{}
	}
	return AcceptedInput{
		inputID: inputID, sequence: sequence, roomID: roomID, roomGeneration: roomGeneration,
		origin: origin, targetTurnID: targetTurnID, text: text, payload: payload,
		attachments: attachments, payloadHash: payloadHash, acceptedAt: acceptedAt,
		status: status, claimID: claimID, claimAt: claimAt, heldAt: heldAt,
		holdReason: holdReason, resolvedAt: resolvedAt,
	}, nil
}

func (i AcceptedInput) InputID() string          { return i.inputID }
func (i AcceptedInput) Sequence() int64          { return i.sequence }
func (i AcceptedInput) RoomID() string           { return i.roomID }
func (i AcceptedInput) RoomGeneration() string   { return i.roomGeneration }
func (i AcceptedInput) Origin() string           { return i.origin }
func (i AcceptedInput) TargetTurnID() string     { return i.targetTurnID }
func (i AcceptedInput) Text() string             { return i.text }
func (i AcceptedInput) Payload() string          { return i.payload }
func (i AcceptedInput) Attachments() []string    { return i.attachments }
func (i AcceptedInput) PayloadHash() string      { return i.payloadHash }
func (i AcceptedInput) AcceptedAt() time.Time    { return i.acceptedAt }
func (i AcceptedInput) Status() enum.InputStatus { return i.status }
func (i AcceptedInput) ClaimID() string          { return i.claimID }
func (i AcceptedInput) ClaimAt() time.Time       { return i.claimAt }
func (i AcceptedInput) HeldAt() time.Time        { return i.heldAt }
func (i AcceptedInput) HoldReason() enum.InputHoldReason {
	return i.holdReason
}
func (i AcceptedInput) ResolvedAt() time.Time { return i.resolvedAt }

// Bytes reports this record's queue-accounting size. The attachments term
// is the stored JSON array's length — the same bytes the repository sums.
func (i AcceptedInput) Bytes() int64 {
	attachments := i.attachments
	if attachments == nil {
		attachments = []string{}
	}
	attachmentsJSON, _ := json.Marshal(attachments)
	return InputQueueBytes(i.text, i.payload, string(attachmentsJSON), i.inputID, i.roomID,
		i.roomGeneration, i.origin, i.targetTurnID)
}

// DueForHold reports whether a waiting input has reached the hold age and
// was never held before — a resumed record keeps its mark and is never
// re-held.
func (i AcceptedInput) DueForHold(now time.Time) bool {
	return i.status == enum.InputStatusWaiting && i.heldAt.IsZero() &&
		!i.acceptedAt.IsZero() && now.Sub(i.acceptedAt) >= HoldAfter
}

// Terminal reports whether the record reached persisted or recalled.
func (i AcceptedInput) Terminal() bool {
	return i.status == enum.InputStatusPersisted || i.status == enum.InputStatusRecalled
}

// Dedupable reports whether a same-payload retry under this record's
// inputId may answer it as the standing acceptance. Every status but
// recalled still names input that waits, runs, or already ran — the
// idempotent answer those callers rely on. Recalled is the owner's
// withdrawal: nothing will ever deliver it, so the retry is refused
// rather than acknowledged.
func (i AcceptedInput) Dedupable() bool {
	return i.status != enum.InputStatusRecalled
}

// Claim moves waiting → claimed for the one worker that took it.
func (i *AcceptedInput) Claim(claimID string, at time.Time) error {
	if i.status != enum.InputStatusWaiting {
		return fmt.Errorf("%w: %s -> claimed", ErrInputTransition, i.status)
	}
	i.status = enum.InputStatusClaimed
	i.claimID, i.claimAt = claimID, at
	return nil
}

// Persist moves claimed → persisted: the canonical user line carrying
// this inputId is committed. The body drops — the transcript is now the
// record's content.
func (i *AcceptedInput) Persist(at time.Time) error {
	if i.status != enum.InputStatusClaimed {
		return fmt.Errorf("%w: %s -> persisted", ErrInputTransition, i.status)
	}
	i.status = enum.InputStatusPersisted
	i.resolvedAt = at
	i.dropBody()
	return nil
}

// Recall withdraws a waiting or held input before claim. A claimed or
// persisted record answers already-consumed.
func (i *AcceptedInput) Recall(at time.Time) error {
	if i.status != enum.InputStatusWaiting && i.status != enum.InputStatusHeld {
		return fmt.Errorf("%w: %s -> recalled", ErrInputTransition, i.status)
	}
	i.status = enum.InputStatusRecalled
	i.resolvedAt = at
	i.dropBody()
	return nil
}

// RecallClaimed withdraws a claimed input whose message was refused before
// it was stored — a UserPromptSubmit hook blocked it (ADR-0023 §6). The
// words never reached the model, so the record leaves the queue as recalled
// instead of holding up the next one. Only the turn that claimed it may do
// this, and only before its line commits.
func (i *AcceptedInput) RecallClaimed(at time.Time) error {
	if i.status != enum.InputStatusClaimed {
		return fmt.Errorf("%w: %s -> recalled", ErrInputTransition, i.status)
	}
	i.status = enum.InputStatusRecalled
	i.resolvedAt = at
	i.dropBody()
	return nil
}

// Hold moves waiting → held under the given reason — aged by the
// evaluation rule, failed by a turn that ended failed or owner-stopped.
func (i *AcceptedInput) Hold(at time.Time, reason enum.InputHoldReason) error {
	if i.status != enum.InputStatusWaiting {
		return fmt.Errorf("%w: %s -> held", ErrInputTransition, i.status)
	}
	if _, ok := enum.ParseInputHoldReason(reason.String()); !ok {
		return fmt.Errorf("entity: unknown accepted-input hold reason %q", reason)
	}
	i.status = enum.InputStatusHeld
	i.heldAt = at
	i.holdReason = reason
	return nil
}

// Resume returns a held input to its sequence position as waiting. The
// heldAt mark stays, so hold evaluation never re-holds it; the reason
// clears — the record is no longer held for anything.
func (i *AcceptedInput) Resume() error {
	if i.status != enum.InputStatusHeld {
		return fmt.Errorf("%w: %s -> waiting", ErrInputTransition, i.status)
	}
	i.status = enum.InputStatusWaiting
	i.holdReason = ""
	return nil
}

// ReleaseClaim recovers an interrupted claim: claimed → waiting, clearing
// the claim identity so another worker may take it.
func (i *AcceptedInput) ReleaseClaim() error {
	if i.status != enum.InputStatusClaimed {
		return fmt.Errorf("%w: %s -> waiting", ErrInputTransition, i.status)
	}
	i.status = enum.InputStatusWaiting
	i.claimID, i.claimAt = "", time.Time{}
	return nil
}

// dropBody removes the payload a terminal record no longer needs — the
// dedupe hash stays so a retry still resolves.
func (i *AcceptedInput) dropBody() {
	i.text, i.payload, i.attachments = "", "", nil
}
