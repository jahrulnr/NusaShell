// Package repoexecsession implements drepo.ExecSessions on the application
// database (see infrastructure/repository/store).
package repoexecsession

import (
	"context"
	"database/sql"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// Repository stores the running exec sessions in the exec_sessions table.
type Repository struct{ db *sql.DB }

var _ drepo.ExecSessions = (*Repository)(nil)

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

func (r *Repository) Put(ctx context.Context, s drepo.ExecSession) error {
	_, err := r.db.ExecContext(ctx, `INSERT OR REPLACE INTO exec_sessions
		(conversation_id, session_id, label, wake, remote, pid, process_start, started_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		s.ConversationID, s.SessionID, s.Label, s.Wake, s.Remote, s.PID, s.ProcessStart, s.StartedAt.UnixMilli())
	return err
}

func (r *Repository) Delete(ctx context.Context, convID string, sessionID int) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM exec_sessions WHERE conversation_id = ? AND session_id = ?`, convID, sessionID)
	return err
}

func (r *Repository) List(ctx context.Context) ([]drepo.ExecSession, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT conversation_id, session_id, label, wake, remote, pid, process_start, started_at
		FROM exec_sessions ORDER BY started_at, session_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []drepo.ExecSession
	for rows.Next() {
		var s drepo.ExecSession
		var at int64
		if err := rows.Scan(&s.ConversationID, &s.SessionID, &s.Label, &s.Wake, &s.Remote, &s.PID, &s.ProcessStart, &at); err != nil {
			return nil, err
		}
		s.StartedAt = time.UnixMilli(at)
		out = append(out, s)
	}
	return out, rows.Err()
}
