package repomcpserver

import (
	"context"
	"encoding/json"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// mergeSets replaces every stored column but the id on conflict.
const mergeSets = `name = excluded.name, transport = excluded.transport, command = excluded.command,
	args = excluded.args, url = excluded.url, enabled = excluded.enabled,
	created_at = excluded.created_at, updated_at = excluded.updated_at`

func (r *Repository) mergeRow(ctx context.Context, s *aggregate.MCPServer) error {
	args, err := json.Marshal(s.Args())
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO mcp_servers (`+cols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET `+mergeSets,
		s.ID(), s.Name(), s.Transport().String(), s.Command(), string(args), s.URL(), s.Enabled(),
		s.CreatedAt().UnixNano(), s.UpdatedAt().UnixNano())
	return err
}

// Merge upserts s by id — row and env/header values — the
// restore-merge write for a record whose credential payload is being
// imported. The vault entry "mcp/<id>" is replaced wholesale with the
// aggregate's env and headers.
func (r *Repository) Merge(ctx context.Context, s *aggregate.MCPServer) error {
	if err := r.mergeRow(ctx, s); err != nil {
		return err
	}
	if err := r.saveValues(ctx, s); err != nil {
		return err
	}
	r.changed(s.ID(), false)
	return nil
}

// MergeMetadata upserts only the mcp_servers row by id and never touches
// the secret store — the restore-merge write for a settings-only import,
// where the target vault must keep whatever values it already holds,
// including under a server this merge creates.
func (r *Repository) MergeMetadata(ctx context.Context, s *aggregate.MCPServer) error {
	if err := r.mergeRow(ctx, s); err != nil {
		return err
	}
	r.changed(s.ID(), false)
	return nil
}
