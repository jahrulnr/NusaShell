// Package appfusion manages fusions: a lead and a sidekick paired in one
// thread. A room holds a fusion id, so an edit reaches every room that runs
// the fusion on its next turn.
package appfusion

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// App is the fusion management use case.
type App struct {
	store drepo.Fusion
	now   func() time.Time
	mu    sync.Mutex // serializes read-modify-write per process
}

// New wires the use case.
func New(store drepo.Fusion) *App { return &App{store: store, now: time.Now} }

// Side is one runtime of a pair: an agent (agentId, with the model it
// reports in modelId) or a provider route (providerId + modelId).
type Side struct {
	AgentID    string `json:"agentId,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
}

// View is the fusion projection.
type View struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	Lead           Side      `json:"lead"`
	Sidekick       Side      `json:"sidekick"`
	SidekickEffort string    `json:"sidekickEffort,omitempty"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

func side(b valueobject.RuntimeBinding) Side {
	if b.Kind() == enum.RuntimeAgent {
		return Side{AgentID: b.AgentID(), ModelID: b.AgentModel()}
	}
	return Side{ProviderID: b.ProviderID(), ModelID: b.ModelID()}
}

func view(f *aggregate.Fusion) View {
	return View{ID: f.ID(), Name: f.Name(), Description: f.Description(), Lead: side(f.Lead()), Sidekick: side(f.Sidekick()),
		SidekickEffort: string(f.SidekickEffort()), UpdatedAt: f.UpdatedAt()}
}

// Input is a whole fusion as the editor submits it.
type Input struct {
	Name           string `json:"name"`
	Description    string `json:"description"`
	Lead           Side   `json:"lead"`
	Sidekick       Side   `json:"sidekick"`
	SidekickEffort string `json:"sidekickEffort"`
	// UpdatedAt is the version the edit was based on; a stored fusion that
	// moved since is refused with 409. Zero skips the check.
	UpdatedAt time.Time `json:"updatedAt"`
}

func (s Side) binding(which string) (valueobject.RuntimeBinding, error) {
	agentID, providerID, modelID := strings.TrimSpace(s.AgentID), strings.TrimSpace(s.ProviderID), strings.TrimSpace(s.ModelID)
	switch {
	case agentID != "" && providerID != "":
		return valueobject.RuntimeBinding{}, errors.New("the " + which + " is an agent or a provider model, not both")
	case agentID != "":
		return valueobject.NewAgentBinding(agentID, modelID)
	case providerID != "" || modelID != "":
		return valueobject.NewHarnessBinding(providerID, modelID)
	}
	return valueobject.RuntimeBinding{}, nil
}

// apply writes every field of in onto f, refusing the whole edit on the
// first invalid one.
func apply(f *aggregate.Fusion, in Input) error {
	lead, err := in.Lead.binding("lead")
	if err != nil {
		return apperror.New(400, err.Error(), err)
	}
	sidekick, err := in.Sidekick.binding("sidekick")
	if err != nil {
		return apperror.New(400, err.Error(), err)
	}
	effort, ok := enum.ParseEffort(in.SidekickEffort)
	if !ok && in.SidekickEffort != "" {
		return apperror.New(400, "sidekickEffort is not a known reasoning effort", nil)
	}
	if err := errors.Join(f.Rename(in.Name), f.SetDescription(in.Description), f.SetPair(lead, sidekick, effort)); err != nil {
		return apperror.New(400, err.Error(), err)
	}
	return nil
}

// List returns every fusion by creation.
func (a *App) List(ctx context.Context) ([]View, error) {
	fs, err := a.store.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(fs))
	for _, f := range fs {
		out = append(out, view(f))
	}
	return out, nil
}

// Create stores a new fusion.
func (a *App) Create(ctx context.Context, in Input) (View, error) {
	now := a.now().UTC()
	f, err := aggregate.NewFusion("", in.Name, now)
	if err != nil {
		return View{}, apperror.New(400, err.Error(), err)
	}
	if err := apply(f, in); err != nil {
		return View{}, err
	}
	if err := a.store.Save(ctx, f, time.Time{}); err != nil {
		return View{}, err
	}
	return view(f), nil
}

// Update replaces a fusion's fields with in.
func (a *App) Update(ctx context.Context, id string, in Input) (View, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := a.store.Get(ctx, id)
	if err != nil {
		return View{}, err
	}
	readAt := f.UpdatedAt()
	if !in.UpdatedAt.IsZero() && !in.UpdatedAt.Equal(readAt) {
		return View{}, apperror.New(409, "the fusion was changed elsewhere — reload it and try again", aggregate.ErrFusionChanged)
	}
	if err := apply(f, in); err != nil {
		return View{}, err
	}
	f.Touch(a.now().UTC())
	if err := a.store.Save(ctx, f, readAt); err != nil {
		return View{}, err
	}
	return view(f), nil
}

// Delete removes a fusion. A room still on it runs its lead alone from its
// next turn.
func (a *App) Delete(ctx context.Context, id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.store.Delete(ctx, id)
}
