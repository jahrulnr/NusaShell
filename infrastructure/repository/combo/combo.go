// Package repocombo implements the Combo repository port on the application
// database (see infrastructure/repository/store).
package repocombo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Repository is the SQLite Combo store.
type Repository struct {
	db       *sql.DB
	onChange func(id string, deleted bool)
}

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

// OnChange registers the write notice; a nil fn leaves writes silent.
func (r *Repository) OnChange(fn func(string, bool)) { r.onChange = fn }

func (r *Repository) changed(id string, deleted bool) {
	if r.onChange != nil {
		r.onChange(id, deleted)
	}
}

var _ drepo.Combo = (*Repository)(nil)

const cols = `id, name, description, mode, members, created_at, updated_at`

// member is one entry of the members column.
type member struct {
	AgentID    string                       `json:"agentId,omitempty"`
	ProviderID string                       `json:"providerId,omitempty"`
	ModelID    string                       `json:"modelId,omitempty"`
	Effort     string                       `json:"effort,omitempty"`
	Options    valueobject.ConfigSelections `json:"options,omitempty"`
}

func (r *Repository) List(ctx context.Context) ([]*aggregate.Combo, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+cols+` FROM combos ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*aggregate.Combo
	for rows.Next() {
		c, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *Repository) Get(ctx context.Context, id string) (*aggregate.Combo, error) {
	c, err := scan(r.db.QueryRowContext(ctx, `SELECT `+cols+` FROM combos WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NewNotFoundError("combo "+id, err)
	}
	return c, err
}

// Save inserts a combo whose readAt is zero and updates one otherwise.
func (r *Repository) Save(ctx context.Context, c *aggregate.Combo, readAt time.Time) error {
	members := make([]member, 0, len(c.Members()))
	for _, m := range c.Members() {
		b := m.Binding()
		e := b.Endpoint()
		members = append(members, member{AgentID: e.AgentID, ProviderID: e.ProviderID, ModelID: e.ModelID,
			Effort: m.Effort().String(), Options: m.Options()})
	}
	raw, err := json.Marshal(members)
	if err != nil {
		return err
	}
	if readAt.IsZero() {
		_, err := r.db.ExecContext(ctx, `INSERT INTO combos (`+cols+`) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			c.ID(), c.Name(), c.Description(), c.Mode().String(), string(raw), c.CreatedAt().UnixNano(), c.UpdatedAt().UnixNano())
		if err != nil && r.exists(ctx, c.ID()) {
			return apperror.New(409, "the combo was changed elsewhere — reload it and try again", aggregate.ErrComboChanged)
		}
		if err != nil {
			return err
		}
		r.changed(c.ID(), false)
		return nil
	}
	res, err := r.db.ExecContext(ctx, `UPDATE combos SET name = ?, description = ?, mode = ?, members = ?, updated_at = ? WHERE id = ? AND updated_at = ?`,
		c.Name(), c.Description(), c.Mode().String(), string(raw), c.UpdatedAt().UnixNano(), c.ID(), readAt.UnixNano())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if !r.exists(ctx, c.ID()) {
			return apperror.NewNotFoundError("combo "+c.ID(), sql.ErrNoRows)
		}
		return apperror.New(409, "the combo was changed elsewhere — reload it and try again", aggregate.ErrComboChanged)
	}
	r.changed(c.ID(), false)
	return nil
}

func (r *Repository) exists(ctx context.Context, id string) bool {
	var one int
	return r.db.QueryRowContext(ctx, `SELECT 1 FROM combos WHERE id = ?`, id).Scan(&one) == nil
}

func (r *Repository) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM combos WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apperror.NewNotFoundError("combo "+id, sql.ErrNoRows)
	}
	r.changed(id, true)
	return nil
}

type scanner interface{ Scan(dest ...any) error }

func scan(s scanner) (*aggregate.Combo, error) {
	var id, name, desc, mode, raw string
	var created, updated int64
	if err := s.Scan(&id, &name, &desc, &mode, &raw, &created, &updated); err != nil {
		return nil, err
	}
	corrupt := func(err error) error { return fmt.Errorf("combo %q corrupt: %w", id, err) }
	c, err := aggregate.NewCombo(id, name, time.Unix(0, created))
	if err != nil {
		return nil, corrupt(err)
	}
	if err := c.SetDescription(desc); err != nil {
		return nil, corrupt(err)
	}
	if err := c.SetMode(enum.ComboMode(mode)); err != nil {
		return nil, corrupt(err)
	}
	var stored []member
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return nil, corrupt(err)
	}
	members := make([]valueobject.FusionSide, 0, len(stored))
	for _, m := range stored {
		side, err := m.side()
		if err != nil {
			return nil, corrupt(err)
		}
		members = append(members, side)
	}
	if err := c.SetMembers(members); err != nil {
		return nil, corrupt(err)
	}
	c.Restore(time.Unix(0, created), time.Unix(0, updated))
	return c, nil
}

func (m member) side() (valueobject.FusionSide, error) {
	var b valueobject.RuntimeBinding
	var err error
	if m.AgentID != "" { // binding-constructor
		b, err = valueobject.NewAgentBinding(m.AgentID, m.ModelID)
	} else {
		b, err = valueobject.NewHarnessBinding(m.ProviderID, m.ModelID)
	}
	if err != nil {
		return valueobject.FusionSide{}, err
	}
	effort, ok := enum.ParseEffort(m.Effort)
	if !ok && m.Effort != "" {
		return valueobject.FusionSide{}, fmt.Errorf("unknown effort %q", m.Effort)
	}
	return valueobject.NewFusionSide(b, effort, m.Options)
}
