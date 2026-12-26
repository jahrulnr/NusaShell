package repoproject

import (
	"context"
	"encoding/json"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// Merge upserts p by id, replacing every stored column in place — the
// restore-merge write: a same-id project takes the incoming record
// whole, an absent one is inserted. Unlike Import it never refuses
// different content and never deletes: rows other projects or rooms
// point at are untouched.
func (r *Repository) Merge(ctx context.Context, p *aggregate.Project) error {
	folders, err := json.Marshal(p.Folders())
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO projects (id, name, folders, pinned, created_at, updated_at, instructions, memory_global_enabled, memory_project_enabled, local_models_only)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name, folders = excluded.folders, pinned = excluded.pinned,
			created_at = excluded.created_at, updated_at = excluded.updated_at,
			instructions = excluded.instructions,
			memory_global_enabled = excluded.memory_global_enabled,
			memory_project_enabled = excluded.memory_project_enabled,
			local_models_only = excluded.local_models_only`,
		p.ID(), p.Name(), string(folders), p.Pinned(), p.CreatedAt().UnixNano(), p.UpdatedAt().UnixNano(), p.Instructions(), p.MemoryGlobalEnabled(), p.MemoryProjectEnabled(), p.LocalModelsOnly())
	if err != nil {
		return err
	}
	r.changed(p.ID(), false)
	return nil
}
