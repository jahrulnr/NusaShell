package appcombo

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// App is the combo management use case.
type App struct {
	store   drepo.Combo
	catalog *Catalog
	usedBy  func(ctx context.Context, comboID string) ([]string, error)
	now     func() time.Time
	mu      sync.Mutex // serializes read-modify-write per process
}

// New wires the use case. usedBy names the settings that run on a combo, in
// the owner's words; nil means none are checked.
func New(store drepo.Combo, catalog *Catalog, usedBy func(ctx context.Context, comboID string) ([]string, error)) *App {
	return &App{store: store, catalog: catalog, usedBy: usedBy, now: time.Now}
}

// MemberInput is one member as the editor submits it: an agent (agentId, with
// the model it runs in modelId) or a provider model (providerId + modelId),
// and how it runs: a reasoning effort on a provider model, session options on
// an agent.
type MemberInput struct {
	AgentID    string                        `json:"agentId,omitempty"`
	ProviderID string                        `json:"providerId,omitempty"`
	ModelID    string                        `json:"modelId,omitempty"`
	Effort     string                        `json:"effort,omitempty"`
	Options    []valueobject.ConfigSelection `json:"options,omitempty"`
}

// Skips says where a member is passed over, and why: one reason per place,
// "" where it runs. here is this computer, remote any environment that
// cannot run agents, localOnly a project that uses local models only.
type Skips struct {
	Here      enum.ComboReason `json:"here,omitempty"`
	Remote    enum.ComboReason `json:"remote,omitempty"`
	LocalOnly enum.ComboReason `json:"localOnly,omitempty"`
}

// MemberView is a member with what the catalogs say about it now.
type MemberView struct {
	MemberInput
	Skips Skips `json:"skips"`
	// ContextWindow is the history a provider model can take, in tokens; 0
	// for an agent, which manages its own.
	ContextWindow int `json:"contextWindow,omitempty"`
	// Images reports whether the member takes image input. An agent always
	// does as far as the combo is concerned: it is handed the file.
	Images bool `json:"images"`
}

// Places is the refusal of a combo nobody can run in, per place; "" where a
// member is left. A picker disables the combo there and shows the text.
type Places struct {
	Here      string `json:"here,omitempty"`
	Remote    string `json:"remote,omitempty"`
	LocalOnly string `json:"localOnly,omitempty"`
}

// View is the combo projection.
type View struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Mode        string       `json:"mode"`
	Members     []MemberView `json:"members"`
	Refused     Places       `json:"refused"`
	UpdatedAt   time.Time    `json:"updatedAt"`
}

// Input is a whole combo as the editor submits it.
type Input struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Mode is ordered (the default when absent), round_robin, or random.
	Mode    string        `json:"mode"`
	Members []MemberInput `json:"members"`
	// UpdatedAt is the version the edit was based on; a stored combo that
	// moved since is refused with 409. Zero skips the check.
	UpdatedAt time.Time `json:"updatedAt"`
}

func (m MemberInput) member() (valueobject.FusionSide, error) {
	agentID, providerID, modelID := strings.TrimSpace(m.AgentID), strings.TrimSpace(m.ProviderID), strings.TrimSpace(m.ModelID)
	var b valueobject.RuntimeBinding
	var err error
	switch {
	case agentID != "" && providerID != "":
		return valueobject.FusionSide{}, errors.New("a combo member is an agent or a provider model, not both")
	case agentID != "":
		b, err = valueobject.NewAgentBinding(agentID, modelID)
	default:
		b, err = valueobject.NewHarnessBinding(providerID, modelID)
	}
	if err != nil {
		return valueobject.FusionSide{}, err
	}
	effort, ok := enum.ParseEffort(m.Effort)
	if !ok && m.Effort != "" {
		return valueobject.FusionSide{}, fmt.Errorf("%q is not a known reasoning effort", m.Effort)
	}
	return valueobject.NewFusionSide(b, effort, m.Options)
}

// apply writes every field of in onto c, refusing the whole edit on the first
// invalid one.
func apply(c *aggregate.Combo, in Input) error {
	mode := enum.ComboOrdered
	if in.Mode != "" {
		mode = enum.ComboMode(in.Mode)
	}
	members := make([]valueobject.FusionSide, 0, len(in.Members))
	for i, m := range in.Members {
		side, err := m.member()
		if err != nil {
			return apperror.New(400, fmt.Sprintf("model %d: %s", i+1, err), err)
		}
		members = append(members, side)
	}
	if err := errors.Join(c.Rename(in.Name), c.SetDescription(in.Description), c.SetMode(mode), c.SetMembers(members)); err != nil {
		return apperror.New(400, err.Error(), err)
	}
	return nil
}

func (a *App) view(ctx context.Context, c *aggregate.Combo) (View, error) {
	v := View{ID: c.ID(), Name: c.Name(), Description: c.Description(), Mode: c.Mode().String(), UpdatedAt: c.UpdatedAt(),
		Members: make([]MemberView, 0, len(c.Members()))}
	for _, m := range c.Members() {
		e := m.Binding().Endpoint()
		v.Members = append(v.Members, MemberView{MemberInput: MemberInput{AgentID: e.AgentID, ProviderID: e.ProviderID, ModelID: e.ModelID,
			Effort: m.Effort().String(), Options: m.Options()}})
	}
	for _, p := range []struct {
		place   dservice.ComboPlace
		skip    func(*Skips) *enum.ComboReason
		refused *string
	}{
		{dservice.ComboPlace{Agents: true}, func(s *Skips) *enum.ComboReason { return &s.Here }, &v.Refused.Here},
		{dservice.ComboPlace{}, func(s *Skips) *enum.ComboReason { return &s.Remote }, &v.Refused.Remote},
		{dservice.ComboPlace{LocalModelsOnly: true}, func(s *Skips) *enum.ComboReason { return &s.LocalOnly }, &v.Refused.LocalOnly},
	} {
		members, err := a.catalog.Members(ctx, c, p.place)
		if err != nil {
			return View{}, err
		}
		for i, m := range members {
			*p.skip(&v.Members[i].Skips) = m.Skip
			if m.Binding().Kind() == enum.RuntimeAgent {
				v.Members[i].Images = true
			} else if m.Model.ID() != "" {
				v.Members[i].ContextWindow, v.Members[i].Images = m.Model.BudgetWindow(), m.Model.AcceptsInput(enum.ModalityImage)
			}
		}
		*p.refused = refusedText(c.Name(), members, p.place)
	}
	return v, nil
}

// List returns every combo by creation.
func (a *App) List(ctx context.Context) ([]View, error) {
	combos, err := a.store.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(combos))
	for _, c := range combos {
		v, err := a.view(ctx, c)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Create stores a new combo.
func (a *App) Create(ctx context.Context, in Input) (View, error) {
	c, err := aggregate.NewCombo("", in.Name, a.now().UTC())
	if err != nil {
		return View{}, apperror.New(400, err.Error(), err)
	}
	if err := apply(c, in); err != nil {
		return View{}, err
	}
	if err := a.store.Save(ctx, c, time.Time{}); err != nil {
		return View{}, err
	}
	return a.view(ctx, c)
}

// Update replaces a combo's fields with in.
func (a *App) Update(ctx context.Context, id string, in Input) (View, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c, err := a.store.Get(ctx, id)
	if err != nil {
		return View{}, err
	}
	readAt := c.UpdatedAt()
	if !in.UpdatedAt.IsZero() && !in.UpdatedAt.Equal(readAt) {
		return View{}, apperror.New(409, "the combo was changed elsewhere — reload it and try again", aggregate.ErrComboChanged)
	}
	if err := apply(c, in); err != nil {
		return View{}, err
	}
	c.Touch(a.now().UTC())
	if err := a.store.Save(ctx, c, readAt); err != nil {
		return View{}, err
	}
	return a.view(ctx, c)
}

// Delete removes a combo. One a setting runs on is refused, because that
// setting would be left with nothing. A thread on it goes on with the member
// that served last.
func (a *App) Delete(ctx context.Context, id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.usedBy != nil {
		places, err := a.usedBy(ctx, id)
		if err != nil {
			return err
		}
		if len(places) > 0 {
			return apperror.NewCoded(409, "combo_in_use", "This combo is used by "+strings.Join(places, ", ")+". Pick another model there first.", nil)
		}
	}
	return a.store.Delete(ctx, id)
}
