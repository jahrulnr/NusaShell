// Package repomemoryshort implements drepo.ShortMemories on the
// application database (see infrastructure/repository/store): one row per
// topic in memory_short_topics.
package repomemoryshort

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// Repository stores the owner's short-memory topics.
type Repository struct {
	db *sql.DB
}

var _ drepo.ShortMemories = (*Repository)(nil)

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

func (r *Repository) Load(ctx context.Context) (*aggregate.ShortMemory, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, label, summary, weight, days_seen, last_seen, created_at, updated_at
		FROM memory_short_topics`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	s := aggregate.NewShortMemory()
	for rows.Next() {
		var id, label, summary, lastSeen string
		var weight float64
		var daysSeen int
		var created, updated int64
		if err := rows.Scan(&id, &label, &summary, &weight, &daysSeen, &lastSeen, &created, &updated); err != nil {
			return nil, err
		}
		topic, err := entity.NewShortTopic(id, label, summary, lastSeen, at(created))
		if err != nil {
			return nil, err
		}
		topic.SetWeight(weight)
		topic.SetDaysSeen(daysSeen)
		topic.SetLastSeen(lastSeen)
		topic.SetTimes(at(created), at(updated))
		s.Hydrate(topic)
	}
	return s, rows.Err()
}

// Save replaces the whole set in one transaction: every stored topic is
// upserted and rows the aggregate no longer holds are deleted.
func (r *Repository) Save(ctx context.Context, s *aggregate.ShortMemory) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range s.Topics() {
		if _, err := tx.ExecContext(ctx, `INSERT INTO memory_short_topics
			(id, label, summary, weight, days_seen, last_seen, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET
				label = excluded.label, summary = excluded.summary, weight = excluded.weight,
				days_seen = excluded.days_seen, last_seen = excluded.last_seen, updated_at = excluded.updated_at`,
			t.ID(), t.Label(), t.Summary(), t.Weight(), t.DaysSeen(), t.LastSeen(), ms(t.CreatedAt()), ms(t.UpdatedAt())); err != nil {
			return err
		}
	}
	topics := s.Topics()
	query := `DELETE FROM memory_short_topics`
	var args []any
	if len(topics) > 0 {
		var b strings.Builder
		b.WriteString(`DELETE FROM memory_short_topics WHERE id NOT IN (`)
		for i, t := range topics {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte('?')
			args = append(args, t.ID())
		}
		b.WriteByte(')')
		query = b.String()
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return err
	}
	return tx.Commit()
}

// Forget deletes one topic and reports whether a row went with it.
func (r *Repository) Forget(ctx context.Context, id string) (bool, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM memory_short_topics WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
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
