// Package repofusion implements the Fusion repository port on the
// application database (see infrastructure/repository/store).
package repofusion

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Repository is the SQLite Fusion store.
type Repository struct{ db *sql.DB }

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

var _ drepo.Fusion = (*Repository)(nil)

const cols = `id, name, description, lead_agent_id, lead_agent_model, lead_provider_id, lead_model_id, sidekick_agent_id, sidekick_agent_model, sidekick_provider_id, sidekick_model_id, sidekick_effort, created_at, updated_at`

func (r *Repository) List(ctx context.Context) ([]*aggregate.Fusion, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+cols+` FROM fusions ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*aggregate.Fusion
	for rows.Next() {
		f, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (r *Repository) Get(ctx context.Context, id string) (*aggregate.Fusion, error) {
	f, err := scan(r.db.QueryRowContext(ctx, `SELECT `+cols+` FROM fusions WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.NewNotFoundError("fusion "+id, err)
	}
	return f, err
}

// Save inserts a fusion whose readAt is zero and updates one otherwise.
func (r *Repository) Save(ctx context.Context, f *aggregate.Fusion, readAt time.Time) error {
	l, s := f.Lead(), f.Sidekick()
	fields := []any{f.Name(), f.Description(), l.AgentID(), l.AgentModel(), l.ProviderID(), l.ModelID(),
		s.AgentID(), s.AgentModel(), s.ProviderID(), s.ModelID(), string(f.SidekickEffort())}
	if readAt.IsZero() {
		_, err := r.db.ExecContext(ctx, `INSERT INTO fusions (`+cols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			append(append([]any{f.ID()}, fields...), f.CreatedAt().UnixNano(), f.UpdatedAt().UnixNano())...)
		if err != nil && r.exists(ctx, f.ID()) {
			return apperror.New(409, "the fusion was changed elsewhere — reload it and try again", aggregate.ErrFusionChanged)
		}
		return err
	}
	res, err := r.db.ExecContext(ctx, `UPDATE fusions SET name = ?, description = ?, lead_agent_id = ?, lead_agent_model = ?, lead_provider_id = ?, lead_model_id = ?, sidekick_agent_id = ?, sidekick_agent_model = ?, sidekick_provider_id = ?, sidekick_model_id = ?, sidekick_effort = ?, updated_at = ? WHERE id = ? AND updated_at = ?`,
		append(fields, f.UpdatedAt().UnixNano(), f.ID(), readAt.UnixNano())...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if !r.exists(ctx, f.ID()) {
			return apperror.NewNotFoundError("fusion "+f.ID(), sql.ErrNoRows)
		}
		return apperror.New(409, "the fusion was changed elsewhere — reload it and try again", aggregate.ErrFusionChanged)
	}
	return nil
}

func (r *Repository) exists(ctx context.Context, id string) bool {
	var one int
	return r.db.QueryRowContext(ctx, `SELECT 1 FROM fusions WHERE id = ?`, id).Scan(&one) == nil
}

func (r *Repository) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM fusions WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apperror.NewNotFoundError("fusion "+id, sql.ErrNoRows)
	}
	return nil
}

type scanner interface{ Scan(dest ...any) error }

func scan(s scanner) (*aggregate.Fusion, error) {
	var id, name, desc, lAgent, lAgentModel, lProvider, lModel, sAgent, sAgentModel, sProvider, sModel, effort string
	var created, updated int64
	if err := s.Scan(&id, &name, &desc, &lAgent, &lAgentModel, &lProvider, &lModel, &sAgent, &sAgentModel, &sProvider, &sModel, &effort, &created, &updated); err != nil {
		return nil, err
	}
	corrupt := func(err error) error { return fmt.Errorf("fusion %q corrupt: %w", id, err) }
	f, err := aggregate.NewFusion(id, name, time.Unix(0, created))
	if err != nil {
		return nil, corrupt(err)
	}
	if err := f.SetDescription(desc); err != nil {
		return nil, corrupt(err)
	}
	lead, err := binding(lAgent, lAgentModel, lProvider, lModel)
	if err != nil {
		return nil, corrupt(err)
	}
	sidekick, err := binding(sAgent, sAgentModel, sProvider, sModel)
	if err != nil {
		return nil, corrupt(err)
	}
	e, ok := enum.ParseEffort(effort)
	if !ok && effort != "" {
		return nil, corrupt(fmt.Errorf("unknown effort %q", effort))
	}
	if err := f.SetPair(lead, sidekick, e); err != nil {
		return nil, corrupt(err)
	}
	f.Restore(time.Unix(0, created), time.Unix(0, updated))
	return f, nil
}

func binding(agentID, agentModel, providerID, modelID string) (valueobject.RuntimeBinding, error) {
	if agentID != "" {
		return valueobject.NewAgentBinding(agentID, agentModel)
	}
	return valueobject.NewHarnessBinding(providerID, modelID)
}
