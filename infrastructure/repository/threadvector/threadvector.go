// Package threadvector stores thread-message embeddings in the application
// database — the app-database shape: one row per (conversation, seq), the
// vector a little-endian float32 blob like the memory stores write.
package threadvector

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// Repository is the SQLite adapter for drepo.ThreadVectorStore.
type Repository struct {
	db *sql.DB
}

func New(db *sql.DB) *Repository { return &Repository{db: db} }

func (r *Repository) PutThreadVectors(ctx context.Context, rows []drepo.ThreadVector) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO thread_message_vectors
		(conversation_id, seq, model, vector, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(conversation_id, seq) DO UPDATE SET
		model = excluded.model, vector = excluded.vector, created_at = excluded.created_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, row := range rows {
		blob := make([]byte, 4*len(row.Vector))
		for i, v := range row.Vector {
			binary.LittleEndian.PutUint32(blob[4*i:], math.Float32bits(v))
		}
		if _, err := stmt.ExecContext(ctx, row.ConversationID, row.Seq, row.Model, blob, row.CreatedAt.UnixMilli()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *Repository) ThreadVectors(ctx context.Context, model string, conversationIDs []string, window int) ([]drepo.ThreadVector, error) {
	// The "" sentinel is a floor marker, never a message vector.
	query := `SELECT conversation_id, seq, model, vector, created_at FROM thread_message_vectors WHERE model = ? AND conversation_id <> ''`
	args := []any{model}
	if len(conversationIDs) > 0 {
		query += ` AND conversation_id IN (` + marks(len(conversationIDs)) + `)`
		for _, id := range conversationIDs {
			args = append(args, id)
		}
	}
	query += ` ORDER BY created_at DESC, conversation_id, seq LIMIT ?`
	args = append(args, window)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []drepo.ThreadVector
	for rows.Next() {
		var row drepo.ThreadVector
		var blob []byte
		var createdAt int64
		if err := rows.Scan(&row.ConversationID, &row.Seq, &row.Model, &blob, &createdAt); err != nil {
			return nil, err
		}
		if len(blob)%4 != 0 {
			continue
		}
		row.Vector = make([]float32, len(blob)/4)
		for i := range row.Vector {
			row.Vector[i] = math.Float32frombits(binary.LittleEndian.Uint32(blob[4*i:]))
		}
		row.CreatedAt = time.UnixMilli(createdAt)
		out = append(out, row)
	}
	return out, rows.Err()
}

func (r *Repository) ThreadVectorFloor(ctx context.Context, model string) (time.Time, bool, error) {
	var createdAt int64
	err := r.db.QueryRowContext(ctx,
		`SELECT created_at FROM thread_message_vectors WHERE conversation_id = '' AND seq = -1 AND model = ?`,
		model).Scan(&createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return time.UnixMilli(createdAt), true, nil
}

func (r *Repository) DeleteThreadVectors(ctx context.Context, conversationID string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM thread_message_vectors WHERE conversation_id = ?`, conversationID)
	return err
}

func (r *Repository) DeleteStaleThreadVectors(ctx context.Context, model string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM thread_message_vectors WHERE model <> ? AND conversation_id <> ''`, model)
	return err
}

func marks(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}
