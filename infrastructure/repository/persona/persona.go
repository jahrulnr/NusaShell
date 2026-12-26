// Package repopersona implements the Persona repository port on the
// application database (see infrastructure/repository/store). The built-in
// personas ship in the binary; a stored row with a built-in id is the
// owner's rewrite of it.
package repopersona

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
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// Repository is the SQLite Persona store.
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

var _ drepo.Persona = (*Repository)(nil)

// shipped describes each built-in persona as the binary ships it; its
// instructions are the embedded persona prompt of the same id.
var shipped = map[string]struct {
	name, icon, description string
	learnedStyle            bool
}{
	aggregate.DefaultPersonaID: {"Default", "spark", "General-purpose assistant for everyday work", true},
	"agent":                    {"Agent", "code", "Coding, ops, and anything IT", false},
	"creator":                  {"Content Creator", "palette", "Writing, media generation, video, and design", false},
	"researcher":               {"Researcher", "flask", "Research, assessment, and cited analysis", false},
}

// Shipped answers a built-in persona as it ships, or false for any other id.
func Shipped(id string) (*aggregate.Persona, bool) {
	meta, ok := shipped[id]
	if !ok {
		return nil, false
	}
	p, err := aggregate.NewPersona(id, meta.name, time.Time{})
	if err != nil {
		panic("repopersona: shipped persona " + id + ": " + err.Error())
	}
	if err := errors.Join(p.SetIcon(meta.icon), p.SetDescription(meta.description), p.SetInstructions(prompt.PersonaPrompt(id))); err != nil {
		panic("repopersona: shipped persona " + id + ": " + err.Error())
	}
	p.SetLearnedStyle(meta.learnedStyle)
	return p, true
}

const cols = `id, name, icon, description, instructions, agent_id, agent_model, provider_id, model_id, effort, upstream, agent_options, learned_style, created_at, updated_at`

func (r *Repository) List(ctx context.Context) ([]*aggregate.Persona, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+cols+` FROM personas ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stored := map[string]*aggregate.Persona{}
	var own []*aggregate.Persona
	for rows.Next() {
		p, err := scan(rows)
		if err != nil {
			return nil, err
		}
		if p.Builtin() {
			stored[p.ID()] = p
			continue
		}
		own = append(own, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]*aggregate.Persona, 0, len(aggregate.BuiltinPersonaIDs)+len(own))
	for _, id := range aggregate.BuiltinPersonaIDs {
		if p, ok := stored[id]; ok {
			out = append(out, p)
			continue
		}
		p, _ := Shipped(id)
		out = append(out, p)
	}
	return append(out, own...), nil
}

func (r *Repository) Get(ctx context.Context, id string) (*aggregate.Persona, error) {
	p, err := scan(r.db.QueryRowContext(ctx, `SELECT `+cols+` FROM personas WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		if p, ok := Shipped(id); ok {
			return p, nil
		}
		return nil, apperror.NewNotFoundError("persona "+id, err)
	}
	return p, err
}

// Save inserts a persona whose readAt is zero and updates one otherwise. A
// built-in persona has no row until its first rewrite, so its first save is
// an insert too: its readAt is the shipped zero time.
func (r *Repository) Save(ctx context.Context, p *aggregate.Persona, readAt time.Time) error {
	b := p.Binding()
	options := ""
	if len(p.AgentOptions()) > 0 {
		raw, err := json.Marshal(p.AgentOptions())
		if err != nil {
			return err
		}
		options = string(raw)
	}
	learnedStyle := 0
	if p.LearnedStyle() {
		learnedStyle = 1
	}
	fields := []any{p.Name(), p.Icon(), p.Description(), p.Instructions(), b.AgentID(), b.AgentModel(), b.ProviderID(), b.ModelID(), string(p.Effort()), p.Upstream(), options, learnedStyle}
	if readAt.IsZero() {
		_, err := r.db.ExecContext(ctx, `INSERT INTO personas (`+cols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			append(append([]any{p.ID()}, fields...), p.CreatedAt().UnixNano(), p.UpdatedAt().UnixNano())...)
		if err != nil && r.exists(ctx, p.ID()) {
			return apperror.New(409, "the persona was changed elsewhere — reload it and try again", aggregate.ErrPersonaChanged)
		}
		if err != nil {
			return err
		}
		r.changed(p.ID(), false)
		return nil
	}
	res, err := r.db.ExecContext(ctx, `UPDATE personas SET name = ?, icon = ?, description = ?, instructions = ?, agent_id = ?, agent_model = ?, provider_id = ?, model_id = ?, effort = ?, upstream = ?, agent_options = ?, learned_style = ?, updated_at = ? WHERE id = ? AND updated_at = ?`,
		append(fields, p.UpdatedAt().UnixNano(), p.ID(), readAt.UnixNano())...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if !r.exists(ctx, p.ID()) {
			return apperror.NewNotFoundError("persona "+p.ID(), sql.ErrNoRows)
		}
		return apperror.New(409, "the persona was changed elsewhere — reload it and try again", aggregate.ErrPersonaChanged)
	}
	r.changed(p.ID(), false)
	return nil
}

func (r *Repository) exists(ctx context.Context, id string) bool {
	var one int
	return r.db.QueryRowContext(ctx, `SELECT 1 FROM personas WHERE id = ?`, id).Scan(&one) == nil
}

func (r *Repository) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM personas WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apperror.NewNotFoundError("persona "+id, sql.ErrNoRows)
	}
	r.changed(id, true)
	return nil
}

type scanner interface{ Scan(dest ...any) error }

func scan(s scanner) (*aggregate.Persona, error) {
	var id, name, icon, desc, instructions, agentID, agentModel, providerID, modelID, effort, upstream, optionsJSON string
	var learnedStyle, created, updated int64
	if err := s.Scan(&id, &name, &icon, &desc, &instructions, &agentID, &agentModel, &providerID, &modelID, &effort, &upstream, &optionsJSON, &learnedStyle, &created, &updated); err != nil {
		return nil, err
	}
	corrupt := func(err error) error { return fmt.Errorf("persona %q corrupt: %w", id, err) }
	p, err := aggregate.NewPersona(id, name, time.Unix(0, created))
	if err != nil {
		return nil, corrupt(err)
	}
	if err := errors.Join(p.SetIcon(icon), p.SetDescription(desc), p.SetInstructions(instructions)); err != nil {
		return nil, corrupt(err)
	}
	var b valueobject.RuntimeBinding
	switch {
	case agentID != "":
		b, err = valueobject.NewAgentBinding(agentID, agentModel)
	case providerID != "" || modelID != "":
		b, err = valueobject.NewHarnessBinding(providerID, modelID)
	}
	if err != nil {
		return nil, corrupt(err)
	}
	e, ok := enum.ParseEffort(effort)
	if !ok && effort != "" {
		return nil, corrupt(fmt.Errorf("unknown effort %q", effort))
	}
	var options valueobject.ConfigSelections
	if optionsJSON != "" {
		if err := json.Unmarshal([]byte(optionsJSON), &options); err != nil {
			return nil, corrupt(err)
		}
	}
	if err := p.SetDefaults(b, e, upstream, options); err != nil {
		return nil, corrupt(err)
	}
	p.SetLearnedStyle(learnedStyle != 0)
	p.Restore(time.Unix(0, created), time.Unix(0, updated))
	return p, nil
}
