// Package repoguard implements the GuardAudit port on the application
// database (see infrastructure/repository/store): one row per guard
// decision or owner configuration change, written once.
package repoguard

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Repository is the SQLite guard audit store.
type Repository struct{ db *sql.DB }

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

var _ drepo.GuardAudit = (*Repository)(nil)

// execer is the ExecContext surface *sql.DB and *sql.Tx share, so one
// insert serves Record and a caller's transaction alike.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

const columns = `id,at_ms,conversation_id,channel,contact_id,contact_name,checkpoint,decision,reason,failed,confidence,latency_ms,input_tokens,output_tokens,model,kind,actor,scope_kind,scope_id,checkpoints_before,checkpoints_after,guard_assigned`

// Insert writes one audit row through ex — the store's database, or a
// transaction the mutation it records commits with, so the row and the
// change land or roll back together. A change row must carry its payload
// and a decision row must not: a record that cannot be written whole is
// refused rather than stored half-empty.
func Insert(ctx context.Context, ex execer, rec valueobject.GuardRecord) error {
	kind := rec.Kind
	if kind == "" {
		kind = enum.GuardAuditDecision
	}
	if kind != enum.GuardAuditDecision && kind != enum.GuardAuditChange {
		return fmt.Errorf("guard audit %s: unknown kind %q", rec.ID, kind)
	}
	actor, scopeKind, scopeID, before, after := "", "", "", "", ""
	guardAssigned := false
	if kind == enum.GuardAuditChange {
		if rec.Change == nil {
			return fmt.Errorf("guard audit %s: change row has no payload", rec.ID)
		}
		ch := rec.Change
		actor, scopeKind, scopeID = ch.Actor, ch.ScopeKind.String(), ch.ScopeID
		guardAssigned = ch.GuardAssigned
		b, err := json.Marshal(ch.Before)
		if err != nil {
			return fmt.Errorf("guard audit %s: checkpoints_before: %w", rec.ID, err)
		}
		before = string(b)
		a, err := json.Marshal(ch.After)
		if err != nil {
			return fmt.Errorf("guard audit %s: checkpoints_after: %w", rec.ID, err)
		}
		after = string(a)
	} else if rec.Change != nil {
		return fmt.Errorf("guard audit %s: decision row carries a change payload", rec.ID)
	}
	_, err := ex.ExecContext(ctx, `INSERT INTO guard_decisions(`+columns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID, rec.At.UnixMilli(), rec.ConversationID, rec.Channel, rec.ContactID, rec.ContactName,
		string(rec.Checkpoint), string(rec.Verdict), rec.Reason, rec.Failed, rec.Confidence,
		rec.LatencyMS, rec.InputTokens, rec.OutputTokens, rec.Model,
		kind.String(), actor, scopeKind, scopeID, before, after, guardAssigned)
	return err
}

// Record implements the repository port.
func (r *Repository) Record(ctx context.Context, rec valueobject.GuardRecord) error {
	return Insert(ctx, r.db, rec)
}

func scan(row interface{ Scan(...any) error }) (valueobject.GuardRecord, error) {
	var rec valueobject.GuardRecord
	var at int64
	var checkpoint, verdict, kind, actor, scopeKind, scopeID, before, after string
	var failed, guardAssigned bool
	if err := row.Scan(&rec.ID, &at, &rec.ConversationID, &rec.Channel, &rec.ContactID, &rec.ContactName,
		&checkpoint, &verdict, &rec.Reason, &failed, &rec.Confidence, &rec.LatencyMS, &rec.InputTokens, &rec.OutputTokens,
		&rec.Model, &kind, &actor, &scopeKind, &scopeID, &before, &after, &guardAssigned); err != nil {
		return valueobject.GuardRecord{}, err
	}
	rec.At = time.UnixMilli(at).UTC()
	rec.Checkpoint, _ = enum.ParseGuardCheckpoint(checkpoint)
	rec.Verdict, _ = enum.ParseGuardVerdict(verdict)
	rec.Failed = failed
	rec.Kind = enum.GuardAuditKind(kind)
	if rec.Kind == enum.GuardAuditDecision {
		return rec, nil
	}
	if rec.Kind != enum.GuardAuditChange {
		return valueobject.GuardRecord{}, fmt.Errorf("guard audit %s: unknown kind %q", rec.ID, kind)
	}
	// A change row's payload is required: the checkpoint sets must be
	// JSON objects — an empty string, `null`, or malformed JSON is
	// corruption, not an all-off reading, and is reported as such.
	change := &valueobject.GuardChange{Actor: actor, ScopeKind: enum.GuardScope(scopeKind), ScopeID: scopeID, GuardAssigned: guardAssigned}
	beforeSet, err := decodeCheckpoints(rec.ID, "checkpoints_before", before)
	if err != nil {
		return valueobject.GuardRecord{}, err
	}
	afterSet, err := decodeCheckpoints(rec.ID, "checkpoints_after", after)
	if err != nil {
		return valueobject.GuardRecord{}, err
	}
	change.Before, change.After = *beforeSet, *afterSet
	rec.Change = change
	return rec, nil
}

// decodeCheckpoints reads one stored checkpoint set. Unmarshal into a
// pointer so the JSON literal `null` decodes to nil and is refused —
// into the struct it would silently leave the all-off zero value.
func decodeCheckpoints(id, column, raw string) (*valueobject.GuardCheckpoints, error) {
	var set *valueobject.GuardCheckpoints
	if err := json.Unmarshal([]byte(raw), &set); err != nil {
		return nil, fmt.Errorf("guard audit %s: %s: %w", id, column, err)
	}
	if set == nil {
		return nil, fmt.Errorf("guard audit %s: %s is not a checkpoint object", id, column)
	}
	return set, nil
}

// List implements the repository port.
func (r *Repository) List(ctx context.Context, q drepo.GuardAuditQuery) ([]valueobject.GuardRecord, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	var b strings.Builder
	b.WriteString(`SELECT ` + columns + ` FROM guard_decisions`)
	args := []any{}
	conds := []string{}
	if !q.Before.IsZero() {
		conds = append(conds, `at_ms < ?`)
		args = append(args, q.Before.UnixMilli())
	}
	if !q.From.IsZero() {
		conds = append(conds, `at_ms >= ?`)
		args = append(args, q.From.UnixMilli())
	}
	if !q.To.IsZero() {
		conds = append(conds, `at_ms < ?`)
		args = append(args, q.To.UnixMilli())
	}
	if q.ContactID != "" {
		conds = append(conds, `contact_id = ?`)
		args = append(args, q.ContactID)
	}
	if q.Checkpoint != "" {
		conds = append(conds, `checkpoint = ?`)
		args = append(args, string(q.Checkpoint))
	}
	if q.Verdict != "" {
		conds = append(conds, `decision = ?`)
		args = append(args, string(q.Verdict))
	}
	if len(conds) > 0 {
		b.WriteString(` WHERE ` + strings.Join(conds, ` AND `))
	}
	b.WriteString(` ORDER BY at_ms DESC, rowid DESC LIMIT ?`)
	args = append(args, limit)
	rows, err := r.db.QueryContext(ctx, b.String(), args...)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return []valueobject.GuardRecord{}, nil
		}
		return nil, err
	}
	defer rows.Close()
	out := []valueobject.GuardRecord{}
	for rows.Next() {
		rec, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
