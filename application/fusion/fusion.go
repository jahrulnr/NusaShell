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

	appcombo "github.com/jahrulnr/nusashell/application/combo"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// App is the fusion management use case.
type App struct {
	store     drepo.Fusion
	providers drepo.Provider
	combos    *appcombo.Catalog
	now       func() time.Time
	mu        sync.Mutex // serializes read-modify-write per process
}

// New wires the use case. providers may be nil — away flags then stay
// empty and the gate still refuses at run time. combos answers the same for
// a side that runs on a model combo.
func New(store drepo.Fusion, providers drepo.Provider, combos *appcombo.Catalog) *App {
	return &App{store: store, providers: providers, combos: combos, now: time.Now}
}

// Side is one side of a pair: its runtime — an agent (agentId, with the model
// it reports in modelId) or a provider route (providerId + modelId) — and how
// it runs there: a reasoning effort on a provider side, session options on an
// agent side. The fusion owns these settings; every turn of the side runs
// with them.
type Side struct {
	AgentID    string                        `json:"agentId,omitempty"`
	ProviderID string                        `json:"providerId,omitempty"`
	ModelID    string                        `json:"modelId,omitempty"`
	Effort     string                        `json:"effort,omitempty"`
	Options    []valueobject.ConfigSelection `json:"options,omitempty"`
}

// View is the fusion projection.
type View struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Lead        Side   `json:"lead"`
	Sidekick    Side   `json:"sidekick"`
	// Critic is the optional reviewer side; the key is omitted when
	// the fusion has none.
	Critic *Side `json:"critic,omitempty"`
	// CriticRoom is what the critic keeps between two reviews: "new"
	// empties its room before each review, "reuse" keeps the earlier
	// ones.
	CriticRoom                string    `json:"criticRoom"`
	WaitTargetMinutes         int       `json:"waitTargetMinutes"`
	WaitUnlimitedWithProgress bool      `json:"waitUnlimitedWithProgress"`
	UpdatedAt                 time.Time `json:"updatedAt"`
	// Away marks what a local-models-only project cannot use (ADR-0021):
	// "agent" when either side is an agent, else the worst side's model
	// verdict. "" admits. Pickers disable it there; elsewhere ignored.
	Away string `json:"away,omitempty"`
}

func side(s valueobject.FusionSide) Side {
	b := s.Binding()
	out := Side{}
	if b.Kind() == enum.RuntimeAgent {
		out.AgentID, out.ModelID, out.Options = b.AgentID(), b.AgentModel(), s.Options()
	} else {
		out.ProviderID, out.ModelID, out.Effort = b.ProviderID(), b.ModelID(), string(s.Effort())
	}
	return out
}

func view(f *aggregate.Fusion) View {
	v := View{ID: f.ID(), Name: f.Name(), Description: f.Description(), Lead: side(f.Lead()), Sidekick: side(f.Sidekick()),
		CriticRoom:        f.CriticRoom().String(),
		WaitTargetMinutes: f.WaitTargetMinutes(), WaitUnlimitedWithProgress: f.WaitUnlimitedWithProgress(),
		UpdatedAt: f.UpdatedAt()}
	if critic, ok := f.Critic(); ok {
		s := side(critic)
		v.Critic = &s
	}
	return v
}

// Input is a whole fusion as the editor submits it.
type Input struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Lead        Side   `json:"lead"`
	Sidekick    Side   `json:"sidekick"`
	// Critic is the optional reviewer side. Absent, null, or an object
	// naming no runtime all mean no critic; the body is the whole fusion,
	// so leaving it out on a PUT clears it.
	Critic *Side `json:"critic,omitempty"`
	// CriticRoom is what the critic keeps between two reviews: "new"
	// (the default when absent) empties its room before each review,
	// "reuse" keeps the earlier ones.
	CriticRoom string `json:"criticRoom"`
	// WaitTargetMinutes is the sidekick-wait target in whole minutes and
	// WaitUnlimitedWithProgress whether a progress-capable client may wait
	// past it; a nil field takes the fusion default — an explicit false is
	// false.
	WaitTargetMinutes         *int  `json:"waitTargetMinutes"`
	WaitUnlimitedWithProgress *bool `json:"waitUnlimitedWithProgress"`
	// UpdatedAt is the version the edit was based on; a stored fusion that
	// moved since is refused with 409. Zero skips the check.
	UpdatedAt time.Time `json:"updatedAt"`
}

// runtime is the side's runtime from its fields; the zero binding when none is
// named.
func (s Side) runtime(which string) (valueobject.RuntimeBinding, error) {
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

// fusionSide is the side as the fusion stores it, checked by the domain.
func (s Side) fusionSide(which string) (valueobject.FusionSide, error) {
	b, err := s.runtime(which)
	if err != nil {
		return valueobject.FusionSide{}, err
	}
	if b.IsZero() {
		return valueobject.FusionSide{}, errors.New("a fusion needs a " + which + ": an agent or a provider model")
	}
	effort, ok := enum.ParseEffort(s.Effort)
	if !ok && s.Effort != "" {
		return valueobject.FusionSide{}, errors.New("the " + which + " effort is not a known reasoning effort")
	}
	return valueobject.NewFusionSide(b, effort, s.Options)
}

// optionalFusionSide is fusionSide for a side a fusion may leave out: a
// nil side, or one naming no runtime, is the zero side — no critic.
func (s *Side) optionalFusionSide(which string) (valueobject.FusionSide, error) {
	if s == nil {
		return valueobject.FusionSide{}, nil
	}
	b, err := s.runtime(which)
	if err != nil {
		return valueobject.FusionSide{}, err
	}
	if b.IsZero() {
		return valueobject.FusionSide{}, nil
	}
	return s.fusionSide(which)
}

// apply writes every field of in onto f, refusing the whole edit on the
// first invalid one.
func apply(f *aggregate.Fusion, in Input) error {
	lead, err := in.Lead.fusionSide("lead")
	if err != nil {
		return apperror.New(400, err.Error(), err)
	}
	sidekick, err := in.Sidekick.fusionSide("sidekick")
	if err != nil {
		return apperror.New(400, err.Error(), err)
	}
	critic, err := in.Critic.optionalFusionSide("critic")
	if err != nil {
		return apperror.New(400, err.Error(), err)
	}
	if err := errors.Join(f.Rename(in.Name), f.SetDescription(in.Description), f.SetPair(lead, sidekick)); err != nil {
		return apperror.New(400, err.Error(), err)
	}
	f.SetCritic(critic)
	room := enum.CriticRoomNew
	if in.CriticRoom != "" {
		var ok bool
		if room, ok = enum.ParseCriticRoom(in.CriticRoom); !ok {
			return apperror.New(400, "critic room must be new or reuse", nil)
		}
	}
	if err := f.SetCriticRoom(room); err != nil {
		return apperror.New(400, err.Error(), err)
	}
	target, unlimited := aggregate.FusionWaitTargetDefaultMinutes, aggregate.FusionWaitUnlimitedWithProgressDefault
	if in.WaitTargetMinutes != nil {
		target = *in.WaitTargetMinutes
	}
	if in.WaitUnlimitedWithProgress != nil {
		unlimited = *in.WaitUnlimitedWithProgress
	}
	if err := f.SetWaitSettings(target, unlimited); err != nil {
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
		v := view(f)
		v.Away = a.away(ctx, f)
		out = append(out, v)
	}
	return out, nil
}

// away answers the fusion's worst side verdict under the static
// local-model rule: an agent side reads "agent"; a provider side reads
// its model's reason. Provider lookup failures leave the side unmarked —
// the run's own gate still refuses.
func (a *App) away(ctx context.Context, f *aggregate.Fusion) string {
	if a.providers == nil {
		return ""
	}
	worst := ""
	for _, side := range []valueobject.FusionSide{f.Lead(), f.Sidekick()} {
		b := side.Binding()
		if b.Combo() != "" {
			if a.combos != nil && worst == "" && a.combos.RefusedLocalOnly(ctx, b.Combo()) != "" {
				worst = dservice.LocalModelCloudProvider.Away()
			}
			continue
		}
		if b.Kind() == enum.RuntimeAgent {
			return string(dservice.LocalModelAgent)
		}
		if b.ProviderID() == "" {
			continue
		}
		prov, err := a.providers.Load(ctx, b.ProviderID())
		if err != nil {
			continue
		}
		m, ok := prov.Model(b.ModelID())
		if !ok {
			continue
		}
		if reason := dservice.ModelLocalVerdict(prov, m, false); reason != "" && worst == "" {
			worst = reason.Away()
		}
	}
	return worst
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
	v := view(f)
	v.Away = a.away(ctx, f)
	return v, nil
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
	v := view(f)
	v.Away = a.away(ctx, f)
	return v, nil
}

// Delete removes a fusion. A room still on it runs its lead alone from its
// next turn.
func (a *App) Delete(ctx context.Context, id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.store.Delete(ctx, id)
}
