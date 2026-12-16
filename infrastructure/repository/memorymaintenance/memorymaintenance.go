// Package repomemorymaintenance implements drepo.MemoryMaintenances on the
// application database (see infrastructure/repository/store).
package repomemorymaintenance

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// Repository stores the nightly pass's one state row.
type Repository struct {
	db *sql.DB
}

var _ drepo.MemoryMaintenances = (*Repository)(nil)

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

func (r *Repository) Load(ctx context.Context) (*aggregate.MemoryMaintenance, error) {
	var day, status, lastErr string
	var attempted, lastOK int64
	err := r.db.QueryRowContext(ctx, `SELECT attempted_day, attempted_at, last_ok_at, last_status, last_error
		FROM memory_maintenance WHERE id = 1`).Scan(&day, &attempted, &lastOK, &status, &lastErr)
	if errors.Is(err, sql.ErrNoRows) {
		return aggregate.NewMemoryMaintenance(), nil
	}
	if err != nil {
		return nil, err
	}
	parsed, ok := enum.ParseMaintenanceStatus(status)
	if !ok {
		return nil, errors.New("memory_maintenance holds an unknown status: " + status)
	}
	m := aggregate.NewMemoryMaintenance()
	m.SetAttempt(day, at(attempted))
	m.SetLastOK(at(lastOK))
	m.SetResult(parsed, lastErr)
	return m, nil
}

func (r *Repository) Save(ctx context.Context, m *aggregate.MemoryMaintenance) error {
	_, err := r.db.ExecContext(ctx, `UPDATE memory_maintenance SET
		attempted_day = ?, attempted_at = ?, last_ok_at = ?, last_status = ?, last_error = ?
		WHERE id = 1`,
		m.AttemptedDay(), ms(m.AttemptedAt()), ms(m.LastOKAt()), m.Status().String(), m.LastError())
	return err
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
