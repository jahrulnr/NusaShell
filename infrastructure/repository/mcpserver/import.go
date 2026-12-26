package repomcpserver

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

// ErrMCPServerImportConflict reports an existing row whose content differs
// from the imported server with the same deterministic ID.
var ErrMCPServerImportConflict = errors.New("MCP server import conflicts with existing target object")

// Import inserts the server row with the record's own timestamps and stores
// env/headers under "mcp/<id>" exactly like saveValues. Re-importing an
// identical server is a no-op; different content under the same ID conflicts.
func (r *Repository) Import(ctx context.Context, s *aggregate.MCPServer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	args, err := json.Marshal(s.Args())
	if err != nil {
		return err
	}
	var exists bool
	var rowID, rowName, rowTransport, rowCommand, rowArgs, rowURL string
	var rowEnabled bool
	var rowCreated, rowUpdated int64
	err = r.db.QueryRowContext(ctx, `SELECT `+cols+` FROM mcp_servers WHERE id = ?`, s.ID()).Scan(
		&rowID, &rowName, &rowTransport, &rowCommand, &rowArgs, &rowURL, &rowEnabled, &rowCreated, &rowUpdated)
	switch {
	case err == nil:
		exists = true
	case errors.Is(err, sql.ErrNoRows):
	default:
		return err
	}
	if exists {
		if rowName == s.Name() && rowTransport == s.Transport().String() && rowCommand == s.Command() &&
			rowArgs == string(args) && rowURL == s.URL() && rowEnabled == s.Enabled() &&
			rowCreated == s.CreatedAt().UnixNano() && rowUpdated == s.UpdatedAt().UnixNano() {
			wantValues, err := json.Marshal(values{Env: s.Env(), Headers: s.Headers()})
			if err != nil {
				return err
			}
			stored, err := r.secrets.Get(ctx, secretKey(s.ID()))
			if err == nil && stored == string(wantValues) {
				return nil
			}
		}
		return fmt.Errorf("%w: MCP server %s", ErrMCPServerImportConflict, s.ID())
	}
	if _, err := r.db.ExecContext(ctx, `INSERT INTO mcp_servers (`+cols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.ID(), s.Name(), s.Transport().String(), s.Command(), string(args), s.URL(), s.Enabled(),
		s.CreatedAt().UnixNano(), s.UpdatedAt().UnixNano()); err != nil {
		return err
	}
	if err := r.saveValues(ctx, s); err != nil {
		return err
	}
	r.changed(s.ID(), false)
	return nil
}

// ImportDigest returns SHA-256 over the canonical stored column values plus
// the stored "mcp/<id>" secret value.
func (r *Repository) ImportDigest(ctx context.Context, id string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var name, transport, command, args, url string
	var enabled bool
	var created, updated int64
	var rowID string
	err := r.db.QueryRowContext(ctx, `SELECT `+cols+` FROM mcp_servers WHERE id = ?`, id).Scan(
		&rowID, &name, &transport, &command, &args, &url, &enabled, &created, &updated)
	if err != nil {
		return "", err
	}
	stored, err := r.secrets.Get(ctx, secretKey(id))
	if err != nil {
		stored = ""
	}
	h := sha256.New()
	writeField := func(value string) {
		h.Write([]byte(strconv.Itoa(len(value))))
		h.Write([]byte{0})
		h.Write([]byte(value))
		h.Write([]byte{0})
	}
	writeField(rowID)
	writeField(name)
	writeField(transport)
	writeField(command)
	writeField(args)
	writeField(url)
	writeField(strconv.FormatBool(enabled))
	writeField(strconv.FormatInt(created, 10))
	writeField(strconv.FormatInt(updated, 10))
	writeField(stored)
	return hex.EncodeToString(h.Sum(nil)), nil
}
