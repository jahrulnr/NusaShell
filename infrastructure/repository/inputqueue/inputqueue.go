// Package repoinputqueue keeps the durable owner-input acceptance queue
// of ADR-0006 in the application database: one row per accepted input,
// sequence-assigned and cap-checked in the acceptance transaction,
// deduplicated by input id, held by age, and tombstoned after handoff.
//
// Every state change follows one shape: load the record, let the entity's
// transition method decide legality and the new state, then write the
// resulting record back under a compare-and-swap on the status it was
// loaded with. The CAS is a storage concurrency mechanic — the lifecycle
// rule itself lives only in the domain.
package repoinputqueue

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Repository is the SQLite input-queue store.
type Repository struct{ db *sql.DB }

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

var _ drepo.InputQueue = (*Repository)(nil)

const cols = `input_id, room_id, room_generation, origin, target_turn_id, room_seq,
	text, payload, attachments, payload_hash, accepted_at, status, claim_id, claim_at, held_at, hold_reason, resolved_at`

// Accept commits one owner input as waiting — dedupe, caps, and sequence
// assignment inside one transaction, so an ack can never precede the
// durable record.
func (r *Repository) Accept(ctx context.Context, in entity.AcceptedInput) (entity.AcceptedInput, bool, error) {
	if in.InputID() == "" || in.RoomID() == "" || in.RoomGeneration() == "" {
		return entity.AcceptedInput{}, false, errors.New("inputqueue: input id, room id, and room generation are required")
	}
	hash := payloadHash(in)
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return entity.AcceptedInput{}, false, err
	}
	defer tx.Rollback()

	// Dedupe: the same inputId returns its existing acceptance; a
	// different payload under the same id is a conflict.
	var existing entity.AcceptedInput
	found, err := scanInput(tx.QueryRowContext(ctx, `SELECT `+cols+` FROM input_queue WHERE input_id = ?`, in.InputID()), &existing)
	if err != nil {
		return entity.AcceptedInput{}, false, err
	}
	if found {
		if existing.PayloadHash() != hash {
			return entity.AcceptedInput{}, false, fmt.Errorf("%w: %s", entity.ErrInputConflict, in.InputID())
		}
		if !existing.Dedupable() {
			return entity.AcceptedInput{}, false, fmt.Errorf("%w: %s", entity.ErrInputRecalled, in.InputID())
		}
		return existing, false, tx.Commit()
	}

	// Caps: waiting+held records of this room generation, body plus
	// metadata, both bounds from the domain.
	var openCount int
	var openBytes int64
	rows, err := tx.QueryContext(ctx, `SELECT LENGTH(CAST(text AS BLOB)), LENGTH(CAST(payload AS BLOB)), LENGTH(CAST(attachments AS BLOB)),
		LENGTH(CAST(input_id AS BLOB)), LENGTH(CAST(room_id AS BLOB)), LENGTH(CAST(room_generation AS BLOB)), LENGTH(CAST(origin AS BLOB)), LENGTH(CAST(target_turn_id AS BLOB))
		FROM input_queue WHERE room_id = ? AND room_generation = ? AND status IN ('waiting', 'held')`,
		in.RoomID(), in.RoomGeneration())
	if err != nil {
		return entity.AcceptedInput{}, false, err
	}
	for rows.Next() {
		var textN, payloadN, attN, idN, roomN, genN, originN, turnN int64
		if err := rows.Scan(&textN, &payloadN, &attN, &idN, &roomN, &genN, &originN, &turnN); err != nil {
			rows.Close()
			return entity.AcceptedInput{}, false, err
		}
		openBytes += entity.InputQueueBytesLen(textN, payloadN, attN, idN, roomN, genN, originN, turnN)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return entity.AcceptedInput{}, false, err
	}
	rows.Close()
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM input_queue
		WHERE room_id = ? AND room_generation = ? AND status IN ('waiting', 'held')`,
		in.RoomID(), in.RoomGeneration()).Scan(&openCount); err != nil {
		return entity.AcceptedInput{}, false, err
	}
	if !entity.QueueAdmits(openCount, openBytes, in.Bytes()) {
		return entity.AcceptedInput{}, false, fmt.Errorf("%w: %s", entity.ErrQueueFull, in.RoomID())
	}

	var roomSeq int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(room_seq), 0) + 1 FROM input_queue
		WHERE room_id = ? AND room_generation = ?`, in.RoomID(), in.RoomGeneration()).Scan(&roomSeq); err != nil {
		return entity.AcceptedInput{}, false, err
	}
	attachmentsJSON, err := json.Marshal(in.Attachments())
	if err != nil {
		return entity.AcceptedInput{}, false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO input_queue
		(input_id, room_id, room_generation, origin, target_turn_id, room_seq,
		 text, payload, attachments, payload_hash, accepted_at, status, claim_id, claim_at, held_at, hold_reason, resolved_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.InputID(), in.RoomID(), in.RoomGeneration(), in.Origin(), in.TargetTurnID(), roomSeq,
		in.Text(), in.Payload(), string(attachmentsJSON), hash, ms(in.AcceptedAt()), enum.InputStatusWaiting.String(),
		in.ClaimID(), ms(in.ClaimAt()), ms(in.HeldAt()), in.HoldReason().String(), ms(in.ResolvedAt()))
	if err != nil {
		return entity.AcceptedInput{}, false, err
	}
	rec, err := entity.RestoreAcceptedInput(in.InputID(), in.RoomID(), in.RoomGeneration(), in.Origin(),
		in.TargetTurnID(), roomSeq, in.Text(), in.Payload(), in.Attachments(), hash, in.AcceptedAt(),
		enum.InputStatusWaiting, "", time.Time{}, time.Time{}, time.Time{}, "")
	if err != nil {
		return entity.AcceptedInput{}, false, err
	}
	return rec, true, tx.Commit()
}

// ClaimNext holds stale waitings, then claims the room's FIFO head.
func (r *Repository) ClaimNext(ctx context.Context, roomID, generation, claimID string, now time.Time) (entity.AcceptedInput, bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return entity.AcceptedInput{}, false, err
	}
	defer tx.Rollback()
	if err := holdDueTx(ctx, tx, roomID, generation, now); err != nil {
		return entity.AcceptedInput{}, false, err
	}
	var rec entity.AcceptedInput
	found, err := scanInput(tx.QueryRowContext(ctx, `SELECT `+cols+` FROM input_queue
		WHERE room_id = ? AND room_generation = ? AND status IN ('waiting', 'held')
		ORDER BY room_seq LIMIT 1`, roomID, generation), &rec)
	if err != nil {
		return entity.AcceptedInput{}, false, err
	}
	if !found {
		return entity.AcceptedInput{}, false, tx.Commit()
	}
	if rec.Status() == enum.InputStatusHeld {
		// The head is held: strict FIFO leaves it for the owner.
		return rec, true, tx.Commit()
	}
	prior := rec.Status()
	if err := rec.Claim(claimID, now); err != nil {
		return entity.AcceptedInput{}, false, err
	}
	if err := saveTransition(ctx, tx, rec, prior, "", nil); err != nil {
		return entity.AcceptedInput{}, false, err
	}
	return rec, true, tx.Commit()
}

// Claim moves one waiting record to claimed under claimID.
func (r *Repository) Claim(ctx context.Context, inputID, claimID string, now time.Time) (entity.AcceptedInput, error) {
	rec, err := r.load(ctx, r.db, inputID)
	if err != nil {
		return entity.AcceptedInput{}, err
	}
	prior := rec.Status()
	if err := rec.Claim(claimID, now); err != nil {
		return entity.AcceptedInput{}, err
	}
	if err := saveTransition(ctx, r.db, rec, prior, "", nil); err != nil {
		return entity.AcceptedInput{}, err
	}
	return rec, nil
}

// MarkPersisted commits the claimed → persisted handoff and drops the body.
func (r *Repository) MarkPersisted(ctx context.Context, inputID string, at time.Time) error {
	rec, err := r.load(ctx, r.db, inputID)
	if err != nil {
		return err
	}
	prior := rec.Status()
	if err := rec.Persist(at); err != nil {
		return err
	}
	return saveTransition(ctx, r.db, rec, prior, "", nil)
}

// Recall withdraws a waiting or held record before claim.
func (r *Repository) Recall(ctx context.Context, inputID string, at time.Time) error {
	rec, err := r.load(ctx, r.db, inputID)
	if err != nil {
		return err
	}
	prior := rec.Status()
	if err := rec.Recall(at); err != nil {
		return err
	}
	return saveTransition(ctx, r.db, rec, prior, "", nil)
}

// RecallClaimed withdraws a claimed record whose message a hook refused
// before its line was stored (ADR-0023 §6).
func (r *Repository) RecallClaimed(ctx context.Context, inputID string, at time.Time) error {
	rec, err := r.load(ctx, r.db, inputID)
	if err != nil {
		return err
	}
	prior := rec.Status()
	if err := rec.RecallClaimed(at); err != nil {
		return err
	}
	return saveTransition(ctx, r.db, rec, prior, "", nil)
}

// Resume returns a held record to waiting at its original position.
func (r *Repository) Resume(ctx context.Context, inputID string) error {
	rec, err := r.load(ctx, r.db, inputID)
	if err != nil {
		return err
	}
	prior := rec.Status()
	if err := rec.Resume(); err != nil {
		return err
	}
	return saveTransition(ctx, r.db, rec, prior, "", nil)
}

// HoldRoom holds every waiting record of one room generation under the
// given reason — the failed-turn hold of the 2026-12-08 amendment. Each
// flip is the entity's own transition under CAS, in sequence order; the
// count is how many records the hold took.
func (r *Repository) HoldRoom(ctx context.Context, roomID, generation string, reason enum.InputHoldReason, at time.Time) (int, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT `+cols+` FROM input_queue
		WHERE room_id = ? AND room_generation = ? AND status = 'waiting' ORDER BY room_seq`, roomID, generation)
	if err != nil {
		return 0, err
	}
	var due []entity.AcceptedInput
	for rows.Next() {
		var rec entity.AcceptedInput
		if err := scanRow(rows, &rec); err != nil {
			rows.Close()
			return 0, err
		}
		due = append(due, rec)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	held := 0
	for _, rec := range due {
		prior := rec.Status()
		if err := rec.Hold(at, reason); err != nil {
			return 0, err
		}
		if err := saveTransition(ctx, tx, rec, prior, "", nil); err != nil {
			return 0, err
		}
		held++
	}
	return held, tx.Commit()
}

// ResumeReason returns every held record of one room generation carrying
// the given reason to waiting, in sequence order — the owner send's
// release of failure holds. Aged holds are a different reason and stay.
func (r *Repository) ResumeReason(ctx context.Context, roomID, generation string, reason enum.InputHoldReason) (int, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT `+cols+` FROM input_queue
		WHERE room_id = ? AND room_generation = ? AND status = 'held' AND hold_reason = ? ORDER BY room_seq`,
		roomID, generation, reason.String())
	if err != nil {
		return 0, err
	}
	var due []entity.AcceptedInput
	for rows.Next() {
		var rec entity.AcceptedInput
		if err := scanRow(rows, &rec); err != nil {
			rows.Close()
			return 0, err
		}
		due = append(due, rec)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	resumed := 0
	for _, rec := range due {
		prior := rec.Status()
		if err := rec.Resume(); err != nil {
			return 0, err
		}
		if err := saveTransition(ctx, tx, rec, prior, "", nil); err != nil {
			return 0, err
		}
		resumed++
	}
	return resumed, tx.Commit()
}

// HoldInput holds one record under the failed reason — a waiting
// acceptance keeps its place, a claimed one is released under its claim
// first. The owner can still retry or cancel it.
func (r *Repository) HoldInput(ctx context.Context, inputID, claimID string, at time.Time) error {
	rec, err := r.load(ctx, r.db, inputID)
	if err != nil {
		return err
	}
	prior := rec.Status()
	if claimID != "" {
		if rec.ClaimID() != claimID {
			return entity.ErrInputTransition
		}
		if err := rec.ReleaseClaim(); err != nil {
			return err
		}
	}
	if err := rec.Hold(at, enum.InputHoldReasonFailed); err != nil {
		return err
	}
	if claimID != "" {
		return saveTransition(ctx, r.db, rec, prior, " AND claim_id = ?", claimID)
	}
	return saveTransition(ctx, r.db, rec, prior, "", nil)
}

// ReleaseClaim returns an interrupted claim to waiting — only while
// claimID still owns it, so a stale recovery cannot free a newer claim.
func (r *Repository) ReleaseClaim(ctx context.Context, inputID, claimID string) error {
	rec, err := r.load(ctx, r.db, inputID)
	if err != nil {
		return err
	}
	if rec.ClaimID() != claimID {
		return fmt.Errorf("%w: %s", entity.ErrInputTransition, rec.Status())
	}
	prior := rec.Status()
	if err := rec.ReleaseClaim(); err != nil {
		return err
	}
	return saveTransition(ctx, r.db, rec, prior, " AND claim_id = ?", claimID)
}

// Queue lists the room generation's open inputs in FIFO order.
func (r *Repository) Queue(ctx context.Context, roomID, generation string, now time.Time) ([]entity.AcceptedInput, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := holdDueTx(ctx, tx, roomID, generation, now); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+cols+` FROM input_queue
		WHERE room_id = ? AND room_generation = ? AND status IN ('waiting', 'held')
		ORDER BY room_seq`, roomID, generation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []entity.AcceptedInput
	for rows.Next() {
		var rec entity.AcceptedInput
		if err := scanRow(rows, &rec); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

// Get returns one record by inputId.
func (r *Repository) Get(ctx context.Context, inputID string) (entity.AcceptedInput, error) {
	return r.load(ctx, r.db, inputID)
}

// Claimed lists the room generation's claimed records for §3 recovery.
func (r *Repository) Claimed(ctx context.Context, roomID, generation string) ([]entity.AcceptedInput, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+cols+` FROM input_queue
		WHERE room_id = ? AND room_generation = ? AND status = 'claimed' ORDER BY room_seq`, roomID, generation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []entity.AcceptedInput
	for rows.Next() {
		var rec entity.AcceptedInput
		if err := scanRow(rows, &rec); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// PurgeRoom removes every non-terminal record of one room generation.
func (r *Repository) PurgeRoom(ctx context.Context, roomID, generation string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM input_queue
		WHERE room_id = ? AND room_generation = ? AND status IN ('waiting', 'held', 'claimed')`, roomID, generation)
	return err
}

// Prune deletes terminal records past the tombstone window. Held records
// are never pruned — the owner decides their end.
func (r *Repository) Prune(ctx context.Context, now time.Time) error {
	cutoff := ms(now.Add(-entity.TombstoneFor))
	_, err := r.db.ExecContext(ctx, `DELETE FROM input_queue
		WHERE status IN ('persisted', 'recalled') AND resolved_at > 0 AND resolved_at < ?`, cutoff)
	return err
}

// load reads one record by inputId; a miss is a not-found, never a
// transition error.
func (r *Repository) load(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, inputID string) (entity.AcceptedInput, error) {
	var rec entity.AcceptedInput
	found, err := scanInput(q.QueryRowContext(ctx, `SELECT `+cols+` FROM input_queue WHERE input_id = ?`, inputID), &rec)
	if err != nil {
		return entity.AcceptedInput{}, err
	}
	if !found {
		return entity.AcceptedInput{}, apperror.NewNotFoundError("accepted input "+inputID, nil)
	}
	return rec, nil
}

// holdDueTx runs the waiting → held evaluation of §3 inside the caller's
// transaction: every waiting record is loaded, the domain's DueForHold
// decides, and each flip is a CAS write — so a claim or a queue listing
// sees one consistent decision and no lifecycle rule lives in SQL.
func holdDueTx(ctx context.Context, tx *sql.Tx, roomID, generation string, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT `+cols+` FROM input_queue
		WHERE room_id = ? AND room_generation = ? AND status = 'waiting' ORDER BY room_seq`, roomID, generation)
	if err != nil {
		return err
	}
	var due []entity.AcceptedInput
	for rows.Next() {
		var rec entity.AcceptedInput
		if err := scanRow(rows, &rec); err != nil {
			rows.Close()
			return err
		}
		if rec.DueForHold(now) {
			due = append(due, rec)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, rec := range due {
		prior := rec.Status()
		if err := rec.Hold(now, enum.InputHoldReasonAged); err != nil {
			return err
		}
		if err := saveTransition(ctx, tx, rec, prior, "", nil); err != nil {
			return err
		}
	}
	return nil
}

// saveTransition writes the record's mutable columns back under a
// compare-and-swap on the status it was loaded with (plus any extra
// predicate the caller names). A lost CAS means the record moved under
// us — reported as the domain's transition refusal.
func saveTransition(ctx context.Context, q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, rec entity.AcceptedInput, prior enum.InputStatus, casExtra string, casArgs ...any) error {
	attachmentsJSON, err := json.Marshal(rec.Attachments())
	if err != nil {
		return err
	}
	args := []any{rec.Sequence(), rec.Origin(), rec.TargetTurnID(), rec.Text(), rec.Payload(),
		string(attachmentsJSON), ms(rec.AcceptedAt()), rec.Status().String(), rec.ClaimID(),
		ms(rec.ClaimAt()), ms(rec.HeldAt()), rec.HoldReason().String(), ms(rec.ResolvedAt()), rec.InputID(), prior.String()}
	args = append(args, casArgs...)
	res, err := q.ExecContext(ctx, `UPDATE input_queue SET room_seq = ?, origin = ?, target_turn_id = ?,
		text = ?, payload = ?, attachments = ?, accepted_at = ?, status = ?, claim_id = ?, claim_at = ?,
		held_at = ?, hold_reason = ?, resolved_at = ? WHERE input_id = ? AND status = ?`+casExtra, args...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 1 {
		return nil
	}
	// The CAS lost or the row is gone: load tells which.
	var status string
	err = q.QueryRowContext(ctx, `SELECT status FROM input_queue WHERE input_id = ?`, rec.InputID()).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return apperror.NewNotFoundError("accepted input "+rec.InputID(), nil)
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("%w: %s", entity.ErrInputTransition, status)
}

// payloadHash fingerprints everything that makes two submissions
// different — room incarnation, surface, target, body, and attachments —
// so the tombstone can still answer dedupe after the body drops.
func payloadHash(in entity.AcceptedInput) string {
	attachmentsJSON, _ := json.Marshal(in.Attachments())
	sum := sha256.Sum256([]byte(in.RoomID() + "\x00" + in.RoomGeneration() + "\x00" + in.Origin() + "\x00" +
		in.TargetTurnID() + "\x00" + in.Text() + "\x00" + in.Payload() + "\x00" + string(attachmentsJSON)))
	return hex.EncodeToString(sum[:])
}

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func timeOf(msv int64) time.Time {
	if msv == 0 {
		return time.Time{}
	}
	return time.UnixMilli(msv)
}

func scanInput(row *sql.Row, rec *entity.AcceptedInput) (bool, error) {
	return scan(row.Scan, rec)
}

func scanRow(rows *sql.Rows, rec *entity.AcceptedInput) error {
	found, err := scan(rows.Scan, rec)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("inputqueue: row vanished during scan")
	}
	return nil
}

// scan reads one stored row into the entity through its hydration
// constructor — storage shape in, domain record out.
func scan(scanFn func(dest ...any) error, rec *entity.AcceptedInput) (bool, error) {
	var inputID, roomID, roomGeneration, origin, targetTurnID, text, payload, payloadHash, claimID, holdReason string
	var sequence, acceptedAt, claimAt, heldAt, resolvedAt int64
	var status, attachments string
	err := scanFn(&inputID, &roomID, &roomGeneration, &origin, &targetTurnID, &sequence,
		&text, &payload, &attachments, &payloadHash, &acceptedAt, &status, &claimID, &claimAt, &heldAt, &holdReason, &resolvedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	parsed, ok := enum.ParseInputStatus(status)
	if !ok {
		return false, fmt.Errorf("inputqueue: unknown status %q", status)
	}
	var ids []string
	if attachments != "" && attachments != "null" {
		if err := json.Unmarshal([]byte(attachments), &ids); err != nil {
			return false, fmt.Errorf("inputqueue: attachments: %w", err)
		}
	}
	var reason enum.InputHoldReason
	if holdReason != "" {
		parsed, ok := enum.ParseInputHoldReason(holdReason)
		if !ok {
			return false, fmt.Errorf("inputqueue: unknown hold reason %q", holdReason)
		}
		reason = parsed
	}
	restored, err := entity.RestoreAcceptedInput(inputID, roomID, roomGeneration, origin, targetTurnID,
		sequence, text, payload, ids, payloadHash, timeOf(acceptedAt), parsed, claimID,
		timeOf(claimAt), timeOf(heldAt), timeOf(resolvedAt), reason)
	if err != nil {
		return false, err
	}
	*rec = restored
	return true, nil
}
