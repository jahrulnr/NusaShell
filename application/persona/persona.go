// Package apppersona manages personas: how a room's assistant approaches its
// work. The built-in ones can be rewritten and reset, never deleted; the
// owner's own can be created and deleted. A room holds a persona id, so an
// edit reaches every room that runs the persona on its next turn.
package apppersona

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	appagent "github.com/jahrulnr/nusashell/application/agent"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// App is the persona management use case.
type App struct {
	store    drepo.Persona
	catalogs appagent.Catalogs
	now      func() time.Time
	mu       sync.Mutex // serializes read-modify-write per process
}

// New wires the use case. catalogs is the negotiated agent catalog a
// persona's suggested agent model is checked against at create; nil refuses
// any create that names one.
func New(store drepo.Persona, catalogs appagent.Catalogs) *App {
	return &App{store: store, catalogs: catalogs, now: time.Now}
}

// View is the persona projection.
type View struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Icon         string `json:"icon"`
	Description  string `json:"description"`
	Instructions string `json:"instructions"`
	Builtin      bool   `json:"builtin"`
	// Modified marks a built-in persona the owner rewrote: Reset returns it.
	Modified bool `json:"modified"`
	// The suggested model: an agent (agentId, with the model it reports in
	// modelId, and its session options) or a provider route (providerId +
	// modelId, with effort and upstream); all empty = none.
	AgentID      string                       `json:"agentId,omitempty"`
	ProviderID   string                       `json:"providerId,omitempty"`
	ModelID      string                       `json:"modelId,omitempty"`
	Effort       string                       `json:"effort,omitempty"`
	Upstream     string                       `json:"upstream,omitempty"`
	AgentOptions valueobject.ConfigSelections `json:"agentOptions"`
	// LearnedStyle opts the persona into the learned style block.
	LearnedStyle bool      `json:"learnedStyle"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

func view(p *aggregate.Persona) View {
	b := p.Binding()
	model := b.ModelID()
	if b.Kind() == enum.RuntimeAgent {
		model = b.AgentModel()
	}
	options := p.AgentOptions()
	if options == nil {
		options = valueobject.ConfigSelections{}
	}
	return View{ID: p.ID(), Name: p.Name(), Icon: p.Icon(), Description: p.Description(), Instructions: p.Instructions(),
		Builtin: p.Builtin(), Modified: p.Builtin() && !p.UpdatedAt().IsZero(),
		AgentID: b.AgentID(), ProviderID: b.ProviderID(), ModelID: model, Effort: string(p.Effort()),
		Upstream: p.Upstream(), AgentOptions: options, LearnedStyle: p.LearnedStyle(), UpdatedAt: p.UpdatedAt()}
}

// Input is a whole persona as the editor submits it.
type Input struct {
	Name         string `json:"name"`
	Icon         string `json:"icon"`
	Description  string `json:"description"`
	Instructions string `json:"instructions"`
	AgentID      string `json:"agentId"`
	ProviderID   string `json:"providerId"`
	ModelID      string `json:"modelId"`
	Effort       string `json:"effort"`
	Upstream     string `json:"upstream"`
	// AgentOptions are the agent's session options in apply order.
	AgentOptions valueobject.ConfigSelections `json:"agentOptions"`
	// LearnedStyle opts the persona into the learned style block.
	LearnedStyle bool `json:"learnedStyle"`
	// UpdatedAt is the version the edit was based on; a stored persona that
	// moved since is refused with 409. Zero skips the check.
	UpdatedAt time.Time `json:"updatedAt"`
}

// apply writes every field of in onto p, refusing the whole edit on the
// first invalid one.
func apply(p *aggregate.Persona, in Input) error {
	var b valueobject.RuntimeBinding
	var err error
	agentID, providerID, modelID := strings.TrimSpace(in.AgentID), strings.TrimSpace(in.ProviderID), strings.TrimSpace(in.ModelID)
	switch {
	case agentID != "" && providerID != "":
		return apperror.New(400, "a persona suggests an agent or a provider, not both", nil)
	case agentID != "":
		b, err = valueobject.NewAgentBinding(agentID, modelID)
	case providerID != "" || modelID != "":
		b, err = valueobject.NewHarnessBinding(providerID, modelID)
	}
	if err != nil {
		return apperror.New(400, err.Error(), err)
	}
	effort, ok := enum.ParseEffort(in.Effort)
	if !ok && in.Effort != "" {
		return apperror.New(400, "effort is not a known reasoning effort", nil)
	}
	if err := errors.Join(p.Rename(in.Name), p.SetIcon(in.Icon), p.SetDescription(in.Description), p.SetInstructions(in.Instructions), p.SetDefaults(b, effort, in.Upstream, in.AgentOptions)); err != nil {
		return apperror.New(400, err.Error(), err)
	}
	p.SetLearnedStyle(in.LearnedStyle)
	return nil
}

// List returns every persona: built-in first in shipped order, then the
// owner's by creation.
func (a *App) List(ctx context.Context) ([]View, error) {
	ps, err := a.store.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(ps))
	for _, p := range ps {
		out = append(out, view(p))
	}
	return out, nil
}

// Create stores a new persona of the owner's.
func (a *App) Create(ctx context.Context, in Input) (View, error) {
	now := a.now().UTC()
	p, err := aggregate.NewPersona("", in.Name, now)
	if err != nil {
		return View{}, apperror.New(400, err.Error(), err)
	}
	if err := apply(p, in); err != nil {
		return View{}, err
	}
	// A suggested agent model must be one the agent's catalog offers — the
	// same gate a room's spawn passes, refused here rather than at the turn.
	if err := appagent.OfferedModel(ctx, a.catalogs, strings.TrimSpace(in.AgentID), in.ModelID); err != nil {
		return View{}, err
	}
	if err := a.store.Save(ctx, p, time.Time{}); err != nil {
		return View{}, err
	}
	return view(p), nil
}

// Update replaces a persona's fields with in.
func (a *App) Update(ctx context.Context, id string, in Input) (View, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, err := a.store.Get(ctx, id)
	if err != nil {
		return View{}, err
	}
	readAt := p.UpdatedAt()
	if !in.UpdatedAt.IsZero() && !in.UpdatedAt.Equal(readAt) {
		return View{}, apperror.New(409, "the persona was changed elsewhere — reload it and try again", aggregate.ErrPersonaChanged)
	}
	if err := apply(p, in); err != nil {
		return View{}, err
	}
	p.Touch(a.now().UTC())
	if err := a.store.Save(ctx, p, readAt); err != nil {
		return View{}, err
	}
	return view(p), nil
}

// Delete removes a persona of the owner's. A room still on it runs the
// default persona from its next turn.
func (a *App) Delete(ctx context.Context, id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, err := a.store.Get(ctx, id)
	if err != nil {
		return err
	}
	if err := p.Deletable(); err != nil {
		return apperror.New(400, err.Error(), err)
	}
	return a.store.Delete(ctx, id)
}

// Reset returns a built-in persona to how it ships.
func (a *App) Reset(ctx context.Context, id string) (View, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, err := a.store.Get(ctx, id)
	if err != nil {
		return View{}, err
	}
	if err := p.Resettable(); err != nil {
		return View{}, apperror.New(400, err.Error(), err)
	}
	if err := a.store.Delete(ctx, id); err != nil && apperror.As(err).StatusCode() != apperror.StatusNotFound {
		return View{}, err
	}
	p, err = a.store.Get(ctx, id)
	if err != nil {
		return View{}, err
	}
	return view(p), nil
}
