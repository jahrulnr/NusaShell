// Package repodocker implements the DockerStore port on the application
// database (see infrastructure/repository/store).
package repodocker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Repository keeps Docker templates and containers in SQLite.
type Repository struct {
	db *sql.DB
	// onChange announces a persisted write; serve wires it once, before any
	// request is served.
	onChange func(kind, id string, deleted bool)
}

// Kinds of onChange.
const (
	KindTemplate  = "docker-template"
	KindContainer = "docker-container"
	KindHost      = "docker-host"
)

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

var _ drepo.DockerStore = (*Repository)(nil)

// OnChange registers the write notice; a nil fn leaves writes silent.
func (r *Repository) OnChange(fn func(kind, id string, deleted bool)) { r.onChange = fn }

func (r *Repository) changed(kind, id string, deleted bool) {
	if r.onChange != nil {
		r.onChange(kind, id, deleted)
	}
}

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

func text(v any) string {
	b, _ := json.Marshal(v) // plain structs of strings and numbers
	return string(b)
}

type row interface{ Scan(...any) error }

const templateColumns = `id, name, dockerfile, image, host_id, settings, build, created_at, updated_at`

func scanTemplate(row row) (aggregate.DockerTemplate, error) {
	var (
		id, settings, build string
		spec                aggregate.DockerTemplateSpec
		built               aggregate.DockerBuild
		created, updated    int64
	)
	if err := row.Scan(&id, &spec.Name, &spec.Dockerfile, &spec.Image, &spec.HostID, &settings, &build, &created, &updated); err != nil {
		return aggregate.DockerTemplate{}, err
	}
	if err := errors.Join(json.Unmarshal([]byte(settings), &spec.Settings), json.Unmarshal([]byte(build), &built)); err != nil {
		return aggregate.DockerTemplate{}, err
	}
	return aggregate.NewDockerTemplate(id, spec, built, at(created), at(updated))
}

func (r *Repository) Templates(ctx context.Context) ([]aggregate.DockerTemplate, error) {
	return list(ctx, r.db, `SELECT `+templateColumns+` FROM docker_templates ORDER BY name COLLATE NOCASE, id`, scanTemplate)
}

func list[T any](ctx context.Context, db *sql.DB, query string, scan func(row) (T, error)) ([]T, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *Repository) Template(ctx context.Context, id string) (aggregate.DockerTemplate, error) {
	t, err := scanTemplate(r.db.QueryRowContext(ctx, `SELECT `+templateColumns+` FROM docker_templates WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = missing("template", id)
	}
	return t, err
}

func missing(what, id string) error {
	return apperror.NewCoded(404, "docker_"+what+"_missing", "this Docker "+what+" no longer exists", errors.New("docker "+what+" "+id))
}

func (r *Repository) PutTemplate(ctx context.Context, t aggregate.DockerTemplate) error {
	s := t.Spec()
	_, err := r.db.ExecContext(ctx, `INSERT OR REPLACE INTO docker_templates (`+templateColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID(), s.Name, s.Dockerfile, s.Image, s.HostID, text(s.Settings), text(t.Build()), unix(t.CreatedAt()), unix(t.UpdatedAt()))
	if err == nil {
		r.changed(KindTemplate, t.ID(), false)
	}
	return err
}

func (r *Repository) PutBuild(ctx context.Context, t aggregate.DockerTemplate) error {
	return r.touch(ctx, KindTemplate, "template", t.ID(), false,
		`UPDATE docker_templates SET build = ? WHERE id = ?`, text(t.Build()), t.ID())
}

// touch runs a write that needs its row to exist.
func (r *Repository) touch(ctx context.Context, kind, what, id string, deleted bool, query string, args ...any) error {
	res, err := r.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return missing(what, id)
	}
	r.changed(kind, id, deleted)
	return nil
}

func (r *Repository) DeleteTemplate(ctx context.Context, id string) error {
	return r.touch(ctx, KindTemplate, "template", id, true, `DELETE FROM docker_templates WHERE id = ?`, id)
}

const containerColumns = `id, name, template_id, endpoint, image, settings, setup, setup_log, made, created_at, used_at`

func scanContainer(row row) (aggregate.DockerContainer, error) {
	var (
		rec           aggregate.DockerContainerRecord
		settings      string
		created, used int64
	)
	if err := row.Scan(&rec.ID, &rec.Name, &rec.TemplateID, &rec.Endpoint, &rec.Image, &settings, &rec.Setup, &rec.SetupLog, &rec.Made, &created, &used); err != nil {
		return aggregate.DockerContainer{}, err
	}
	if err := json.Unmarshal([]byte(settings), &rec.Settings); err != nil {
		return aggregate.DockerContainer{}, err
	}
	rec.CreatedAt, rec.UsedAt = at(created), at(used)
	return aggregate.RestoreDockerContainer(rec)
}

func (r *Repository) Containers(ctx context.Context) ([]aggregate.DockerContainer, error) {
	return list(ctx, r.db, `SELECT `+containerColumns+` FROM docker_containers ORDER BY used_at DESC, id`, scanContainer)
}

func (r *Repository) Container(ctx context.Context, id string) (aggregate.DockerContainer, error) {
	c, err := scanContainer(r.db.QueryRowContext(ctx, `SELECT `+containerColumns+` FROM docker_containers WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = missing("container", id)
	}
	return c, err
}

func (r *Repository) PutContainer(ctx context.Context, c aggregate.DockerContainer) error {
	rec := c.Record()
	_, err := r.db.ExecContext(ctx, `INSERT OR REPLACE INTO docker_containers (`+containerColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.Name, rec.TemplateID, rec.Endpoint, rec.Image, text(rec.Settings), rec.Setup, rec.SetupLog, rec.Made, unix(rec.CreatedAt), unix(rec.UsedAt))
	if err == nil {
		r.changed(KindContainer, rec.ID, false)
	}
	return err
}

func (r *Repository) DeleteContainer(ctx context.Context, id string) error {
	return r.touch(ctx, KindContainer, "container", id, true, `DELETE FROM docker_containers WHERE id = ?`, id)
}

const hostColumns = `id, name, machine_id, address, certs, created_at, updated_at`

func scanHost(row row) (aggregate.DockerHost, error) {
	var (
		id               string
		spec             aggregate.DockerHostSpec
		created, updated int64
	)
	if err := row.Scan(&id, &spec.Name, &spec.MachineID, &spec.Address, &spec.Certs, &created, &updated); err != nil {
		return aggregate.DockerHost{}, err
	}
	return aggregate.NewDockerHost(id, spec, at(created), at(updated))
}

func (r *Repository) Hosts(ctx context.Context) ([]aggregate.DockerHost, error) {
	return list(ctx, r.db, `SELECT `+hostColumns+` FROM docker_hosts ORDER BY name COLLATE NOCASE, id`, scanHost)
}

func (r *Repository) Host(ctx context.Context, id string) (aggregate.DockerHost, error) {
	h, err := scanHost(r.db.QueryRowContext(ctx, `SELECT `+hostColumns+` FROM docker_hosts WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = missing("host", id)
	}
	return h, err
}

func (r *Repository) PutHost(ctx context.Context, h aggregate.DockerHost) error {
	s := h.Spec()
	_, err := r.db.ExecContext(ctx, `INSERT OR REPLACE INTO docker_hosts (`+hostColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		h.ID(), s.Name, s.MachineID, s.Address, s.Certs, unix(h.CreatedAt()), unix(h.UpdatedAt()))
	if err == nil {
		r.changed(KindHost, h.ID(), false)
	}
	return err
}

func (r *Repository) DeleteHost(ctx context.Context, id string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM docker_hosts WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return missing("host", id)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM docker_containers WHERE endpoint = ?`, aggregate.DockerHostPrefix+id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE docker_templates SET host_id = '' WHERE host_id = ?`, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	r.changed(KindHost, id, true)
	r.changed(KindTemplate, "", false)
	r.changed(KindContainer, "", false)
	return nil
}

func (r *Repository) State(ctx context.Context, name string) (string, error) {
	var v string
	err := r.db.QueryRowContext(ctx, `SELECT value FROM docker_state WHERE name = ?`, name).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return v, err
}

func (r *Repository) SetState(ctx context.Context, name, value string) error {
	_, err := r.db.ExecContext(ctx, `INSERT OR REPLACE INTO docker_state (name, value) VALUES (?, ?)`, name, value)
	return err
}
