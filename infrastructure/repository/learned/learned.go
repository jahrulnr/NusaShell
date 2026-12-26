// Package repolearned implements drepo.LearnedLines on the application
// database (see infrastructure/repository/store): one row per learned
// line in memory_learned.
package repolearned

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Repository stores the owner's learned lines.
type Repository struct {
	db *sql.DB
	// onChange announces a persisted write to the websocket hub; serve
	// wires it before any worker goroutine runs, so it is set once.
	onChange func(id string, deleted bool)
}

var _ drepo.LearnedLines = (*Repository)(nil)

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

// OnChange registers the write notice; a nil fn leaves writes silent.
func (r *Repository) OnChange(fn func(string, bool)) { r.onChange = fn }

func (r *Repository) changed(id string, deleted bool) {
	if r.onChange != nil {
		r.onChange(id, deleted)
	}
}

const cols = `id, kind, text, evidence, evidence_message_id, created_at, updated_at`

func (r *Repository) List(ctx context.Context) ([]valueobject.LearnedLine, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+cols+` FROM memory_learned ORDER BY kind, updated_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []valueobject.LearnedLine
	for rows.Next() {
		line, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, line)
	}
	return out, rows.Err()
}

// Save replaces the whole set in one transaction: every line in the
// profile is upserted and rows it no longer holds are deleted.
func (r *Repository) Save(ctx context.Context, p *aggregate.LearnedProfile) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	lines := p.Lines()
	for _, l := range lines {
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory_learned
			(id, kind, text, evidence, evidence_message_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET
				kind = excluded.kind, text = excluded.text, evidence = excluded.evidence,
				evidence_message_id = excluded.evidence_message_id, updated_at = excluded.updated_at`,
			l.ID(), l.Kind().String(), l.Text(), l.Evidence(), l.EvidenceMessageID(), ms(l.CreatedAt()), ms(l.UpdatedAt())); err != nil {
			return err
		}
	}
	query := `DELETE FROM memory_learned`
	var args []any
	if len(lines) > 0 {
		var b strings.Builder
		b.WriteString(`DELETE FROM memory_learned WHERE id NOT IN (`)
		for i := range lines {
			if i > 0 {
				b.WriteString(",")
			}
			b.WriteString("?")
			args = append(args, lines[i].ID())
		}
		b.WriteString(")")
		query = b.String()
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// The whole set was replaced; the notice carries no single id, like
	// the memory store's bulk writes.
	r.changed("", false)
	return nil
}

func (r *Repository) Get(ctx context.Context, id string) (valueobject.LearnedLine, bool, error) {
	line, err := scan(r.db.QueryRowContext(ctx, `SELECT `+cols+` FROM memory_learned WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return valueobject.LearnedLine{}, false, nil
	}
	if err != nil {
		return valueobject.LearnedLine{}, false, err
	}
	return line, true, nil
}

func (r *Repository) Delete(ctx context.Context, id string) (bool, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM memory_learned WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n > 0 {
		r.changed(id, true)
	}
	return n > 0, nil
}

type scanner interface{ Scan(dest ...any) error }

func scan(s scanner) (valueobject.LearnedLine, error) {
	var id, kind, text, evidence, evidenceMessageID string
	var created, updated int64
	if err := s.Scan(&id, &kind, &text, &evidence, &evidenceMessageID, &created, &updated); err != nil {
		return valueobject.LearnedLine{}, err
	}
	k, ok := enum.ParseLearnedKind(kind)
	if !ok {
		return valueobject.LearnedLine{}, fmt.Errorf("learned line %q corrupt: unknown kind %q", id, kind)
	}
	line, err := valueobject.NewLearnedLine(id, k, text, evidence, evidenceMessageID, at(created))
	if err != nil {
		return valueobject.LearnedLine{}, fmt.Errorf("learned line %q corrupt: %w", id, err)
	}
	// NewLearnedLine stamps both times with created; Updated keeps
	// createdAt and restores the row's own updated_at.
	restored, err := line.Updated(line.Text(), line.Evidence(), line.EvidenceMessageID(), at(updated))
	if err != nil {
		return valueobject.LearnedLine{}, err
	}
	return restored, nil
}

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func at(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v)
}
