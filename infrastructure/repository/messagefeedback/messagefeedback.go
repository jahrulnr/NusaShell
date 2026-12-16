// Package repomessagefeedback implements drepo.MessageFeedbacks on the
// application database (see infrastructure/repository/store).
package repomessagefeedback

import (
	"context"
	"database/sql"
	"errors"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Repository stores message feedback in the message_feedback table.
type Repository struct {
	db *sql.DB
}

var _ drepo.MessageFeedbacks = (*Repository)(nil)

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

func (r *Repository) Set(ctx context.Context, key drepo.MessageFeedbackKey, fb valueobject.MessageFeedback) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO message_feedback
		(conversation_id, message_id, verdict, reason, created_at, updated_at, processed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(conversation_id, message_id) DO UPDATE SET
			verdict = excluded.verdict, reason = excluded.reason,
			updated_at = excluded.updated_at, processed_at = 0`,
		key.ConversationID, key.MessageID, fb.Verdict().String(), fb.Reason(),
		ms(fb.UpdatedAt()), ms(fb.UpdatedAt()), ms(fb.ProcessedAt()))
	return err
}

func (r *Repository) Get(ctx context.Context, key drepo.MessageFeedbackKey) (valueobject.MessageFeedback, error) {
	var verdict, reason string
	var updated, processed int64
	err := r.db.QueryRowContext(ctx, `SELECT verdict, reason, updated_at, processed_at
		FROM message_feedback WHERE conversation_id = ? AND message_id = ?`,
		key.ConversationID, key.MessageID).Scan(&verdict, &reason, &updated, &processed)
	if errors.Is(err, sql.ErrNoRows) {
		return valueobject.MessageFeedback{}, drepo.ErrMessageFeedbackNotFound
	}
	if err != nil {
		return valueobject.MessageFeedback{}, err
	}
	return hydrate(verdict, reason, updated, processed)
}

func (r *Repository) Delete(ctx context.Context, key drepo.MessageFeedbackKey) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM message_feedback WHERE conversation_id = ? AND message_id = ?`,
		key.ConversationID, key.MessageID)
	return err
}

func (r *Repository) ForConversation(ctx context.Context, conversationID string) (map[string]valueobject.MessageFeedback, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT message_id, verdict, reason, updated_at, processed_at
		FROM message_feedback WHERE conversation_id = ?`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]valueobject.MessageFeedback{}
	for rows.Next() {
		var msgID, verdict, reason string
		var updated, processed int64
		if err := rows.Scan(&msgID, &verdict, &reason, &updated, &processed); err != nil {
			return nil, err
		}
		fb, err := hydrate(verdict, reason, updated, processed)
		if err != nil {
			return nil, err
		}
		out[msgID] = fb
	}
	return out, rows.Err()
}

func (r *Repository) DeleteConversation(ctx context.Context, conversationID string) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM message_feedback WHERE conversation_id = ?`, conversationID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *Repository) Pending(ctx context.Context, limit int) ([]drepo.MessageFeedbackRow, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT conversation_id, message_id, verdict, reason, updated_at, processed_at
		FROM message_feedback WHERE processed_at = 0 AND reason <> ''
		ORDER BY updated_at ASC, created_at ASC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []drepo.MessageFeedbackRow
	for rows.Next() {
		var key drepo.MessageFeedbackKey
		var verdict, reason string
		var updated, processed int64
		if err := rows.Scan(&key.ConversationID, &key.MessageID, &verdict, &reason, &updated, &processed); err != nil {
			return nil, err
		}
		fb, err := hydrate(verdict, reason, updated, processed)
		if err != nil {
			return nil, err
		}
		out = append(out, drepo.MessageFeedbackRow{Key: key, Feedback: fb})
	}
	return out, rows.Err()
}

func (r *Repository) MarkProcessed(ctx context.Context, keys []drepo.MessageFeedbackKey, at time.Time) error {
	if len(keys) == 0 {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `UPDATE message_feedback SET processed_at = ?
		WHERE conversation_id = ? AND message_id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, key := range keys {
		if _, err := stmt.ExecContext(ctx, ms(at), key.ConversationID, key.MessageID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// hydrate rebuilds the rating from its stored columns: the constructor
// owns verdict and reason validation, the setters restore the stamps.
func hydrate(verdict, reason string, updated, processed int64) (valueobject.MessageFeedback, error) {
	fb, err := valueobject.NewMessageFeedback(verdict, reason, time.Time{})
	if err != nil {
		return valueobject.MessageFeedback{}, err
	}
	fb.SetUpdatedAt(at(updated))
	fb.SetProcessedAt(at(processed))
	return fb, nil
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
