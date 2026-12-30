// Package repofusion implements the Fusion repository port on the
// application database (see infrastructure/repository/store).
package repofusion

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

// Repository is the SQLite Fusion store.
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

var _ drepo.Fusion = (*Repository)(nil)

const cols = `id, name, description, lead_agent_id, lead_agent_model, lead_provider_id, lead_model_id, lead_effort, lead_options, sidekick_agent_id, sidekick_agent_model, sidekick_provider_id, sidekick_model_id, sidekick_effort, sidekick_options, critic_agent_id, critic_agent_model, critic_provider_id, critic_model_id, critic_effort, critic_options, created_at, updated_at, wait_target_minutes, wait_unlimited_with_progress, critic_room`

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
	fields, err := sideFields(f)
	if err != nil {
		return err
	}
	if readAt.IsZero() {
		_, err := r.db.ExecContext(ctx, `INSERT INTO fusions (`+cols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			append(append([]any{f.ID()}, fields...), f.CreatedAt().UnixNano(), f.UpdatedAt().UnixNano(),
				f.WaitTargetMinutes(), f.WaitUnlimitedWithProgress(), f.CriticRoom().String())...)
		if err != nil && r.exists(ctx, f.ID()) {
			return apperror.New(409, "the fusion was changed elsewhere — reload it and try again", aggregate.ErrFusionChanged)
		}
		if err != nil {
			return err
		}
		r.changed(f.ID(), false)
		return nil
	}
	res, err := r.db.ExecContext(ctx, `UPDATE fusions SET name = ?, description = ?, lead_agent_id = ?, lead_agent_model = ?, lead_provider_id = ?, lead_model_id = ?, lead_effort = ?, lead_options = ?, sidekick_agent_id = ?, sidekick_agent_model = ?, sidekick_provider_id = ?, sidekick_model_id = ?, sidekick_effort = ?, sidekick_options = ?, critic_agent_id = ?, critic_agent_model = ?, critic_provider_id = ?, critic_model_id = ?, critic_effort = ?, critic_options = ?, updated_at = ?, wait_target_minutes = ?, wait_unlimited_with_progress = ?, critic_room = ? WHERE id = ? AND updated_at = ?`,
		append(fields, f.UpdatedAt().UnixNano(), f.WaitTargetMinutes(), f.WaitUnlimitedWithProgress(), f.CriticRoom().String(), f.ID(), readAt.UnixNano())...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if !r.exists(ctx, f.ID()) {
			return apperror.NewNotFoundError("fusion "+f.ID(), sql.ErrNoRows)
		}
		return apperror.New(409, "the fusion was changed elsewhere — reload it and try again", aggregate.ErrFusionChanged)
	}
	r.changed(f.ID(), false)
	return nil
}

// sideFields are the columns after the name and description: the lead's six,
// then the sidekick's six, then the critic's six — runtime, effort, and
// options. A fusion with no critic writes six empty strings.
func sideFields(f *aggregate.Fusion) ([]any, error) {
	out := []any{f.Name(), f.Description()}
	sides := []valueobject.FusionSide{f.Lead(), f.Sidekick()}
	if critic, ok := f.Critic(); ok {
		sides = append(sides, critic)
	} else {
		sides = append(sides, valueobject.FusionSide{})
	}
	for _, side := range sides {
		b := side.Binding()
		options := ""
		if opts := side.Options(); len(opts) > 0 {
			raw, err := json.Marshal(opts)
			if err != nil {
				return nil, err
			}
			options = string(raw)
		}
		out = append(out, b.AgentID(), b.AgentModel(), b.ProviderID(), b.ModelID(), string(side.Effort()), options)
	}
	return out, nil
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
	r.changed(id, true)
	return nil
}

type scanner interface{ Scan(dest ...any) error }

func scan(s scanner) (*aggregate.Fusion, error) {
	var id, name, desc, lAgent, lAgentModel, lProvider, lModel, lEffort, lOptions string
	var sAgent, sAgentModel, sProvider, sModel, sEffort, sOptions string
	var cAgent, cAgentModel, cProvider, cModel, cEffort, cOptions string
	var created, updated int64
	var waitTarget int
	var waitUnlimited bool
	var criticRoom string
	if err := s.Scan(&id, &name, &desc, &lAgent, &lAgentModel, &lProvider, &lModel, &lEffort, &lOptions,
		&sAgent, &sAgentModel, &sProvider, &sModel, &sEffort, &sOptions,
		&cAgent, &cAgentModel, &cProvider, &cModel, &cEffort, &cOptions, &created, &updated,
		&waitTarget, &waitUnlimited, &criticRoom); err != nil {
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
	lead, err := side(lAgent, lAgentModel, lProvider, lModel, lEffort, lOptions)
	if err != nil {
		return nil, corrupt(err)
	}
	sidekick, err := side(sAgent, sAgentModel, sProvider, sModel, sEffort, sOptions)
	if err != nil {
		return nil, corrupt(err)
	}
	if err := f.SetPair(lead, sidekick); err != nil {
		return nil, corrupt(err)
	}
	// All empty critic columns are a fusion with no critic — what every
	// fusion saved before the critic existed reads as.
	if cAgent != "" || cAgentModel != "" || cProvider != "" || cModel != "" || cEffort != "" || cOptions != "" {
		critic, err := side(cAgent, cAgentModel, cProvider, cModel, cEffort, cOptions)
		if err != nil {
			return nil, corrupt(err)
		}
		f.SetCritic(critic)
	}
	if err := f.SetWaitSettings(waitTarget, waitUnlimited); err != nil {
		return nil, corrupt(err)
	}
	room, ok := enum.ParseCriticRoom(criticRoom)
	if !ok {
		return nil, corrupt(fmt.Errorf("unknown critic room %q", criticRoom))
	}
	if err := f.SetCriticRoom(room); err != nil {
		return nil, corrupt(err)
	}
	f.Restore(time.Unix(0, created), time.Unix(0, updated))
	return f, nil
}

// side reads one stored side: its runtime, its effort, and its options.
func side(agentID, agentModel, providerID, modelID, effort, options string) (valueobject.FusionSide, error) {
	var b valueobject.RuntimeBinding
	var err error
	if agentID != "" {
		b, err = valueobject.NewAgentBinding(agentID, agentModel)
	} else {
		b, err = valueobject.NewHarnessBinding(providerID, modelID)
	}
	if err != nil {
		return valueobject.FusionSide{}, err
	}
	e, ok := enum.ParseEffort(effort)
	if !ok && effort != "" {
		return valueobject.FusionSide{}, fmt.Errorf("unknown effort %q", effort)
	}
	var opts valueobject.ConfigSelections
	if options != "" {
		if err := json.Unmarshal([]byte(options), &opts); err != nil {
			return valueobject.FusionSide{}, err
		}
	}
	return valueobject.NewFusionSide(b, e, opts)
}
