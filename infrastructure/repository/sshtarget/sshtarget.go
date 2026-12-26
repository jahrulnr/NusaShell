// Package reposshtarget implements the SSHTargets repository port on the
// application database (see infrastructure/repository/store).
package reposshtarget

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Repository is the SQLite SSH target store.
type Repository struct {
	db *sql.DB
	// onChange announces a persisted write; serve wires it once, before any
	// request is served.
	onChange func(id string, deleted bool)
}

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

var _ drepo.SSHTargets = (*Repository)(nil)

// OnChange registers the write notice; a nil fn leaves writes silent.
func (r *Repository) OnChange(fn func(id string, deleted bool)) { r.onChange = fn }

func (r *Repository) changed(id string, deleted bool) {
	if r.onChange != nil {
		r.onChange(id, deleted)
	}
}

const columns = `id, name, host, port, username, auth, identity_file, known_hosts_file, workspace, created_at, updated_at`

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

func at(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n).UTC()
}

func notFound(id string) error {
	return apperror.New(404, "ssh target not found", errors.New("ssh target "+id))
}

func scan(row interface {
	Scan(...any) error
}) (aggregate.SSHTarget, error) {
	var (
		id, name, host, username, auth, identityFile, knownHostsFile, workspace string
		port                                                                    int
		createdAt, updatedAt                                                    int64
	)
	if err := row.Scan(&id, &name, &host, &port, &username, &auth, &identityFile, &knownHostsFile, &workspace, &createdAt, &updatedAt); err != nil {
		return aggregate.SSHTarget{}, err
	}
	return aggregate.NewSSHTarget(id, aggregate.SSHTargetSpec{
		Name: name, Host: host, Port: port, Username: username, Auth: enum.SSHAuth(auth),
		IdentityFile: identityFile, KnownHostsFile: knownHostsFile, Workspace: workspace,
	}, at(createdAt), at(updatedAt))
}

// Create implements the repository port.
func (r *Repository) Create(ctx context.Context, t aggregate.SSHTarget) error {
	s := t.Spec()
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO ssh_targets (id, name, host, port, username, auth, identity_file, known_hosts_file, workspace, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID(), s.Name, s.Host, s.Port, s.Username, s.Auth.String(), s.IdentityFile, s.KnownHostsFile, s.Workspace, unix(t.CreatedAt()), unix(t.UpdatedAt()))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return apperror.New(409, "ssh target already exists", err)
		}
		return err
	}
	r.changed(t.ID(), false)
	return nil
}

// Get implements the repository port.
func (r *Repository) Get(ctx context.Context, id string) (aggregate.SSHTarget, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT `+columns+` FROM ssh_targets WHERE id = ?`, id)
	t, err := scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return aggregate.SSHTarget{}, notFound(id)
	}
	if err != nil {
		return aggregate.SSHTarget{}, err
	}
	return t, nil
}

// List implements the repository port.
func (r *Repository) List(ctx context.Context) ([]aggregate.SSHTarget, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+columns+` FROM ssh_targets ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []aggregate.SSHTarget
	for rows.Next() {
		t, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Update implements the repository port. The endpoint columns are not
// written: the WHERE clause still names them, so a target whose stored
// endpoint moved answers not-found rather than overwriting another node.
func (r *Repository) Update(ctx context.Context, t aggregate.SSHTarget) error {
	s := t.Spec()
	res, err := r.db.ExecContext(ctx,
		`UPDATE ssh_targets SET name = ?, auth = ?, identity_file = ?, known_hosts_file = ?, workspace = ?, updated_at = ? WHERE id = ? AND host = ? AND port = ? AND username = ?`,
		s.Name, s.Auth.String(), s.IdentityFile, s.KnownHostsFile, s.Workspace, unix(t.UpdatedAt()),
		t.ID(), s.Host, s.Port, s.Username)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return notFound(t.ID())
	}
	r.changed(t.ID(), false)
	return nil
}

// Delete implements the repository port.
func (r *Repository) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM ssh_targets WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return notFound(id)
	}
	r.changed(id, true)
	return nil
}
