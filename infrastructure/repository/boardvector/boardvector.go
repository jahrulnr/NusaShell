// Package boardvector stores board-ticket embeddings in the application
// database — the app-database shape: one row per ticket, the vector a
// little-endian float32 blob like the thread-message and memory stores
// write. Ticket reads join board_tickets so only live tickets surface.
package boardvector

import (
	"context"
	"database/sql"
	"encoding/binary"
	"math"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// Repository is the SQLite adapter for drepo.BoardVectorStore.
type Repository struct {
	db *sql.DB
}

func New(db *sql.DB) *Repository { return &Repository{db: db} }

func (r *Repository) PutBoardTicketVectors(ctx context.Context, rows []drepo.BoardTicketVector) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO board_ticket_vectors
		(ticket_id, model, vector, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(ticket_id) DO UPDATE SET
		model = excluded.model, vector = excluded.vector, updated_at = excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, row := range rows {
		blob := make([]byte, 4*len(row.Vector))
		for i, v := range row.Vector {
			binary.LittleEndian.PutUint32(blob[4*i:], math.Float32bits(v))
		}
		if _, err := stmt.ExecContext(ctx, row.TicketID, row.Model, blob, row.UpdatedAt.UnixMilli()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *Repository) BoardTicketVector(ctx context.Context, ticketID string) (drepo.BoardTicketVector, bool, error) {
	var row drepo.BoardTicketVector
	var blob []byte
	var updatedAt int64
	err := r.db.QueryRowContext(ctx,
		`SELECT ticket_id, model, vector, updated_at FROM board_ticket_vectors WHERE ticket_id = ?`,
		ticketID).Scan(&row.TicketID, &row.Model, &blob, &updatedAt)
	if err == sql.ErrNoRows {
		return drepo.BoardTicketVector{}, false, nil
	}
	if err != nil {
		return drepo.BoardTicketVector{}, false, err
	}
	row.Vector = decode(blob)
	row.UpdatedAt = time.UnixMilli(updatedAt)
	return row, true, nil
}

func (r *Repository) BoardTicketVectors(ctx context.Context, model, projectID string) ([]drepo.BoardTicketVector, error) {
	// The join keeps archived and deleted tickets out of every meaning scan.
	query := `SELECT v.ticket_id, v.model, v.vector, v.updated_at
		FROM board_ticket_vectors v
		JOIN board_tickets t ON t.id = v.ticket_id
		WHERE v.model = ? AND t.archived_at = 0`
	args := []any{model}
	if projectID != "" {
		query += ` AND t.project_id = ?`
		args = append(args, projectID)
	}
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []drepo.BoardTicketVector
	for rows.Next() {
		var row drepo.BoardTicketVector
		var blob []byte
		var updatedAt int64
		if err := rows.Scan(&row.TicketID, &row.Model, &blob, &updatedAt); err != nil {
			return nil, err
		}
		row.Vector = decode(blob)
		row.UpdatedAt = time.UnixMilli(updatedAt)
		out = append(out, row)
	}
	return out, rows.Err()
}

func (r *Repository) UnindexedBoardTicketCount(ctx context.Context, model string) (int, error) {
	var n int
	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM board_tickets t
		 LEFT JOIN board_ticket_vectors v ON v.ticket_id = t.id AND v.model = ?
		 WHERE t.archived_at = 0 AND v.ticket_id IS NULL`, model).Scan(&n)
	return n, err
}

func (r *Repository) DeleteBoardTicketVector(ctx context.Context, ticketID string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM board_ticket_vectors WHERE ticket_id = ?`, ticketID)
	return err
}

func (r *Repository) DeleteStaleBoardTicketVectors(ctx context.Context, model string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM board_ticket_vectors WHERE model <> ?`, model)
	return err
}

func (r *Repository) BoardTicket(ctx context.Context, ticketID string) (drepo.BoardTicketRef, bool, error) {
	var ref drepo.BoardTicketRef
	err := r.db.QueryRowContext(ctx,
		`SELECT id, project_id, title, body FROM board_tickets WHERE id = ? AND archived_at = 0`,
		ticketID).Scan(&ref.ID, &ref.ProjectID, &ref.Title, &ref.Body)
	if err == sql.ErrNoRows {
		return drepo.BoardTicketRef{}, false, nil
	}
	if err != nil {
		return drepo.BoardTicketRef{}, false, err
	}
	return ref, true, nil
}

func (r *Repository) LiveBoardTickets(ctx context.Context) ([]drepo.BoardTicketRef, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, project_id, title, body FROM board_tickets WHERE archived_at = 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []drepo.BoardTicketRef
	for rows.Next() {
		var ref drepo.BoardTicketRef
		if err := rows.Scan(&ref.ID, &ref.ProjectID, &ref.Title, &ref.Body); err != nil {
			return nil, err
		}
		out = append(out, ref)
	}
	return out, rows.Err()
}

func decode(blob []byte) []float32 {
	if len(blob)%4 != 0 {
		return nil
	}
	vec := make([]float32, len(blob)/4)
	for i := range vec {
		vec[i] = math.Float32frombits(binary.LittleEndian.Uint32(blob[4*i:]))
	}
	return vec
}
