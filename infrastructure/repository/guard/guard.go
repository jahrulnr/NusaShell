// Package repoguard implements the GuardAudit port on the application
// database (see infrastructure/repository/store): one row per guard
// decision, an escalation settled in place when the owner answers.
package repoguard

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Repository is the SQLite guard audit store.
type Repository struct{ db *sql.DB }

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

var _ drepo.GuardAudit = (*Repository)(nil)

const columns = `id,at_ms,conversation_id,channel,contact_id,contact_name,checkpoint,decision,reason,failed,confidence,latency_ms,input_tokens,output_tokens,model,resolution`

// Record implements the repository port.
func (r *Repository) Record(ctx context.Context, rec valueobject.GuardRecord) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO guard_decisions(`+columns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID, rec.At.UnixMilli(), rec.ConversationID, rec.Channel, rec.ContactID, rec.ContactName,
		string(rec.Checkpoint), string(rec.Verdict), rec.Reason, rec.Failed, rec.Confidence,
		rec.LatencyMS, rec.InputTokens, rec.OutputTokens, rec.Model, string(rec.Resolution))
	return err
}

// Resolve implements the repository port.
func (r *Repository) Resolve(ctx context.Context, id string, res enum.GuardResolution) error {
	out, err := r.db.ExecContext(ctx, `UPDATE guard_decisions SET resolution=? WHERE id=?`, string(res), id)
	if err != nil {
		return err
	}
	if n, _ := out.RowsAffected(); n == 0 {
		return apperror.NewNotFoundError("guard decision "+id, nil)
	}
	return nil
}

func scan(row interface{ Scan(...any) error }) (valueobject.GuardRecord, error) {
	var rec valueobject.GuardRecord
	var at int64
	var checkpoint, verdict, resolution string
	var failed bool
	if err := row.Scan(&rec.ID, &at, &rec.ConversationID, &rec.Channel, &rec.ContactID, &rec.ContactName,
		&checkpoint, &verdict, &rec.Reason, &failed, &rec.Confidence, &rec.LatencyMS, &rec.InputTokens, &rec.OutputTokens,
		&rec.Model, &resolution); err != nil {
		return valueobject.GuardRecord{}, err
	}
	rec.At = time.UnixMilli(at).UTC()
	rec.Checkpoint, _ = enum.ParseGuardCheckpoint(checkpoint)
	rec.Verdict, _ = enum.ParseGuardVerdict(verdict)
	rec.Resolution, _ = enum.ParseGuardResolution(resolution)
	rec.Failed = failed
	return rec, nil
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
	if q.ContactID != "" {
		conds = append(conds, `contact_id = ?`)
		args = append(args, q.ContactID)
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
