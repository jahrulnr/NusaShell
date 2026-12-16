// Package filevector stores the per-folder meaning-search consent and the
// chunk embeddings it unlocks in the application database — the
// app-database shape: vectors are little-endian float32 blobs like the
// thread-message, board-ticket, and memory stores write.
package filevector

import (
	"context"
	"database/sql"
	"encoding/binary"
	"math"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// Repository is the SQLite adapter for drepo.FileVectorStore.
type Repository struct {
	db *sql.DB
}

func New(db *sql.DB) *Repository { return &Repository{db: db} }

func (r *Repository) FileConsent(ctx context.Context, root string) (bool, error) {
	var enabled int
	err := r.db.QueryRowContext(ctx,
		`SELECT enabled FROM file_search_consent WHERE root = ?`, root).Scan(&enabled)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return enabled != 0, nil
}

func (r *Repository) SetFileConsent(ctx context.Context, root string, enabled bool) error {
	v := 0
	if enabled {
		v = 1
	}
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO file_search_consent (root, enabled) VALUES (?, ?)
		 ON CONFLICT(root) DO UPDATE SET enabled = excluded.enabled`, root, v)
	return err
}

func (r *Repository) FileChunkMarks(ctx context.Context, root string) (map[string][]drepo.FileChunkMark, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT DISTINCT path, file_hash, model FROM file_chunk_vectors WHERE root = ?`, root)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]drepo.FileChunkMark{}
	for rows.Next() {
		var path, hash, model string
		if err := rows.Scan(&path, &hash, &model); err != nil {
			return nil, err
		}
		out[path] = append(out[path], drepo.FileChunkMark{FileHash: hash, Model: model})
	}
	return out, rows.Err()
}

func (r *Repository) PutFileChunks(ctx context.Context, rows []drepo.FileChunkVector) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO file_chunk_vectors
		(root, path, start_line, end_line, file_hash, model, vector)
		VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, row := range rows {
		blob := make([]byte, 4*len(row.Vector))
		for i, v := range row.Vector {
			binary.LittleEndian.PutUint32(blob[4*i:], math.Float32bits(v))
		}
		if _, err := stmt.ExecContext(ctx, row.Root, row.Path, row.StartLine, row.EndLine, row.FileHash, row.Model, blob); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *Repository) DeleteFileChunks(ctx context.Context, root string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	marks := make([]string, len(paths))
	args := make([]any, 0, len(paths)+1)
	args = append(args, root)
	for i, p := range paths {
		marks[i] = "?"
		args = append(args, p)
	}
	_, err := r.db.ExecContext(ctx,
		`DELETE FROM file_chunk_vectors WHERE root = ? AND path IN (`+strings.Join(marks, ",")+`)`, args...)
	return err
}

func (r *Repository) DeleteMissingFileChunks(ctx context.Context, root string, keep map[string]bool) error {
	rows, err := r.db.QueryContext(ctx,
		`SELECT DISTINCT path FROM file_chunk_vectors WHERE root = ?`, root)
	if err != nil {
		return err
	}
	var stale []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			rows.Close()
			return err
		}
		if !keep[path] {
			stale = append(stale, path)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	return r.DeleteFileChunks(ctx, root, stale)
}

func (r *Repository) FileChunkVectors(ctx context.Context, root, model string, window int) ([]drepo.FileChunkVector, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT root, path, start_line, end_line, file_hash, model, vector
		 FROM file_chunk_vectors WHERE root = ? AND model = ?
		 ORDER BY rowid DESC LIMIT ?`, root, model, window)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []drepo.FileChunkVector
	for rows.Next() {
		var row drepo.FileChunkVector
		var blob []byte
		if err := rows.Scan(&row.Root, &row.Path, &row.StartLine, &row.EndLine, &row.FileHash, &row.Model, &blob); err != nil {
			return nil, err
		}
		row.Vector = decode(blob)
		out = append(out, row)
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
