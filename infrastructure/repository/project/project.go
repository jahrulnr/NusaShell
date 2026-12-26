// Package repoproject implements the Project repository port on the
// application database (see infrastructure/repository/store).
package repoproject

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Repository is the SQLite Project store.
type Repository struct {
	db       *sql.DB
	onChange func(id string, deleted bool)
}

// ErrProjectImportConflict reports a deterministically imported project ID
// whose stored row differs from the record being imported.
var ErrProjectImportConflict = errors.New("project import conflict")

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

// OnChange registers the write notice; a nil fn leaves writes silent.
func (r *Repository) OnChange(fn func(string, bool)) { r.onChange = fn }

func (r *Repository) changed(id string, deleted bool) {
	if r.onChange != nil {
		r.onChange(id, deleted)
	}
}

var _ drepo.Project = (*Repository)(nil)

// Timestamps are stored in Unix nanoseconds: Update compares them for the
// stale-read check, so they must round-trip exactly.
func (r *Repository) Create(ctx context.Context, p *aggregate.Project) error {
	folders, err := json.Marshal(p.Folders())
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO projects (id, name, folders, pinned, created_at, updated_at, instructions, memory_global_enabled, memory_project_enabled, local_models_only) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID(), p.Name(), string(folders), p.Pinned(), p.CreatedAt().UnixNano(), p.UpdatedAt().UnixNano(), p.Instructions(), p.MemoryGlobalEnabled(), p.MemoryProjectEnabled(), p.LocalModelsOnly())
	if err != nil {
		if _, getErr := r.Get(ctx, p.ID()); getErr == nil {
			return apperror.New(409, "project already exists", err)
		}
		return err
	}
	r.changed(p.ID(), false)
	return nil
}

// Import restores one project with its imported identity and timestamps. A
// repeat of byte-identical values is a no-op; the same ID with different
// values is a conflict, never an overwrite.
func (r *Repository) Import(ctx context.Context, p *aggregate.Project, createdAt, updatedAt time.Time) error {
	folders, err := json.Marshal(p.Folders())
	if err != nil {
		return err
	}
	foldersJSON := string(folders)
	createdNS := createdAt.UnixNano()
	updatedNS := updatedAt.UnixNano()
	instructions := p.Instructions()
	_, err = r.db.ExecContext(ctx, `INSERT INTO projects (id, name, folders, pinned, created_at, updated_at, instructions, memory_global_enabled, memory_project_enabled, local_models_only) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID(), p.Name(), foldersJSON, p.Pinned(), createdNS, updatedNS, instructions, p.MemoryGlobalEnabled(), p.MemoryProjectEnabled(), p.LocalModelsOnly())
	if err == nil {
		r.changed(p.ID(), false)
		return nil
	}
	storedDigest, digestErr := r.ImportDigest(ctx, p.ID())
	if digestErr != nil {
		return err
	}
	if storedDigest == digestProjectValues(p.ID(), p.Name(), foldersJSON, p.Pinned(), createdNS, updatedNS, instructions, p.MemoryGlobalEnabled(), p.MemoryProjectEnabled(), p.LocalModelsOnly()) {
		return nil
	}
	return fmt.Errorf("%w: project %q already exists with different content", ErrProjectImportConflict, p.ID())
}

// ImportDigest reads the stored project row back and hashes its canonical
// column encoding in schema order. Verification compares only this stored
// representation, never application-normalized values.
func (r *Repository) ImportDigest(ctx context.Context, id string) (string, error) {
	row := r.db.QueryRowContext(ctx, `SELECT id, name, folders, pinned, created_at, updated_at, instructions, memory_global_enabled, memory_project_enabled, local_models_only FROM projects WHERE id = ?`, id)
	var storedID, name, foldersJSON, instructions string
	var pinned, memoryGlobal, memoryProject, localModelsOnly bool
	var created, updated int64
	if err := row.Scan(&storedID, &name, &foldersJSON, &pinned, &created, &updated, &instructions, &memoryGlobal, &memoryProject, &localModelsOnly); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", apperror.NewNotFoundError("project "+id, err)
		}
		return "", err
	}
	return digestProjectValues(storedID, name, foldersJSON, pinned, created, updated, instructions, memoryGlobal, memoryProject, localModelsOnly), nil
}

func digestProjectValues(id, name, foldersJSON string, pinned bool, created, updated int64, instructions string, memoryGlobal, memoryProject, localModelsOnly bool) string {
	var out bytes.Buffer
	writeDigestString(&out, id)
	writeDigestString(&out, name)
	writeDigestString(&out, foldersJSON)
	if pinned {
		out.WriteByte(1)
	} else {
		out.WriteByte(0)
	}
	var number [8]byte
	binary.BigEndian.PutUint64(number[:], uint64(created))
	out.Write(number[:])
	binary.BigEndian.PutUint64(number[:], uint64(updated))
	out.Write(number[:])
	writeDigestString(&out, instructions)
	// The released digest predates the memory-gate columns. Both gates enabled
	// is the schema default and the only state those released rows could mean,
	// so that state adds no suffix and keeps the ledger digest stable; a gate
	// the owner changed is encoded in schema order and still conflicts/verifies
	// as a different object.
	if !memoryGlobal || !memoryProject {
		if memoryGlobal {
			out.WriteByte(1)
		} else {
			out.WriteByte(0)
		}
		if memoryProject {
			out.WriteByte(1)
		} else {
			out.WriteByte(0)
		}
	}
	// Same rule for local_models_only (#394): off is the released default
	// and adds no suffix, so pre-#394 rows keep their digest; on is one
	// trailing byte in schema order.
	if localModelsOnly {
		out.WriteByte(1)
	}
	sum := sha256.Sum256(out.Bytes())
	return hex.EncodeToString(sum[:])
}

func writeDigestString(out *bytes.Buffer, value string) {
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(value)))
	out.Write(size[:])
	out.WriteString(value)
}

func (r *Repository) Update(ctx context.Context, p *aggregate.Project, readAt time.Time) error {
	folders, err := json.Marshal(p.Folders())
	if err != nil {
		return err
	}
	res, err := r.db.ExecContext(ctx, `UPDATE projects SET name = ?, folders = ?, pinned = ?, instructions = ?, memory_global_enabled = ?, memory_project_enabled = ?, local_models_only = ?, updated_at = ? WHERE id = ? AND updated_at = ?`,
		p.Name(), string(folders), p.Pinned(), p.Instructions(), p.MemoryGlobalEnabled(), p.MemoryProjectEnabled(), p.LocalModelsOnly(), p.UpdatedAt().UnixNano(), p.ID(), readAt.UnixNano())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := r.Get(ctx, p.ID()); err != nil {
			return err
		}
		return apperror.New(409, "the project was changed elsewhere — reload it and try again", aggregate.ErrProjectChanged)
	}
	r.changed(p.ID(), false)
	return nil
}

func (r *Repository) Get(ctx context.Context, id string) (*aggregate.Project, error) {
	row := r.db.QueryRowContext(ctx, `SELECT id, name, folders, pinned, created_at, updated_at, instructions, memory_global_enabled, memory_project_enabled, local_models_only FROM projects WHERE id = ?`, id)
	p, err := scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NewNotFoundError("project "+id, err)
	}
	return p, err
}

func (r *Repository) List(ctx context.Context) ([]aggregate.Project, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, name, folders, pinned, created_at, updated_at, instructions, memory_global_enabled, memory_project_enabled, local_models_only FROM projects ORDER BY pinned DESC, name COLLATE NOCASE, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []aggregate.Project
	for rows.Next() {
		p, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (r *Repository) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM projects WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apperror.NewNotFoundError("project "+id, sql.ErrNoRows)
	}
	r.changed(id, true)
	return nil
}

type scanner interface{ Scan(dest ...any) error }

func scan(s scanner) (*aggregate.Project, error) {
	var id, name, foldersJSON, instructions string
	var pinned, memoryGlobal, memoryProject, localModelsOnly bool
	var created, updated int64
	if err := s.Scan(&id, &name, &foldersJSON, &pinned, &created, &updated, &instructions, &memoryGlobal, &memoryProject, &localModelsOnly); err != nil {
		return nil, err
	}
	var folders []string
	if err := json.Unmarshal([]byte(foldersJSON), &folders); err != nil {
		return nil, fmt.Errorf("project %q corrupt: %w", id, err)
	}
	p, err := aggregate.NewProject(id, name, folders, time.Unix(0, created))
	if err != nil {
		return nil, fmt.Errorf("project %q corrupt: %w", id, err)
	}
	if err := p.SetInstructions(instructions); err != nil {
		return nil, fmt.Errorf("project %q corrupt: %w", id, err)
	}
	p.SetPinned(pinned)
	p.SetMemoryGlobalEnabled(memoryGlobal)
	p.SetMemoryProjectEnabled(memoryProject)
	p.SetLocalModelsOnly(localModelsOnly)
	p.Restore(time.Unix(0, created), time.Unix(0, updated))
	return p, nil
}
