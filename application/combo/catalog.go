// Package appcombo manages model combos: ordered lists of models that stand
// in for each other (ADR-0028). Catalog answers which member of a combo runs
// a turn; App is the management use case behind Settings.
package appcombo

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// The stable problem codes a combo answers with.
const (
	// CodeUnavailable: no member can run in the place asked about.
	CodeUnavailable = "combo_unavailable"
	// CodeExhausted: members ran, and none of them answered.
	CodeExhausted = "combo_exhausted"
)

var (
	// ErrGone is the cause of a combo that no longer exists.
	ErrGone = errors.New("the combo no longer exists")
	// ErrAllRemoved is the cause of a combo whose every member is gone from
	// its provider or from the agents.
	ErrAllRemoved = errors.New("every member of the combo was removed")
)

// Catalog reads combos together with what their members are today. It is the
// one reader the picker, the saves, and the turns share, so they cannot
// disagree about a member.
type Catalog struct {
	store     drepo.Combo
	providers drepo.Provider
	agents    drepo.Agent

	mu sync.Mutex
	// turns counts the turns each round-robin combo has started. It starts
	// over with the process: which member a list begins with after a restart
	// is nobody's promise.
	turns map[string]int
	// pick draws a random starter below n; tests replace it.
	pick func(n int) int
}

// NewCatalog wires the reader. agents may be nil where no agent can run.
func NewCatalog(store drepo.Combo, providers drepo.Provider, agents drepo.Agent) *Catalog {
	return &Catalog{store: store, providers: providers, agents: agents, turns: map[string]int{}, pick: rand.IntN}
}

// Member is one entry of a combo in one place.
type Member struct {
	valueobject.FusionSide
	// Skip says why the member cannot run in the place; "" when it can.
	Skip enum.ComboReason
	// Model is the catalog entry of a provider member; the zero value for
	// an agent or a model that no longer exists.
	Model entity.Model
	// OnThisMachine: the provider's server is this computer.
	OnThisMachine bool
}

// Get loads a combo. A combo that no longer exists is a 400 the owner can
// act on, since only a stored pick can name one.
func (c *Catalog) Get(ctx context.Context, id string) (*aggregate.Combo, error) {
	combo, err := c.store.Get(ctx, id)
	if apperror.As(err).StatusCode() == apperror.StatusNotFound && err != nil {
		return nil, apperror.NewCoded(400, CodeUnavailable, "this model combo no longer exists; pick another model", ErrGone)
	}
	return combo, err
}

// Members reads a combo's members as they are in place.
func (c *Catalog) Members(ctx context.Context, combo *aggregate.Combo, place dservice.ComboPlace) ([]Member, error) {
	providers := map[string]*aggregate.Provider{}
	out := make([]Member, 0, len(combo.Members()))
	for _, side := range combo.Members() {
		m := Member{FusionSide: side}
		b := side.Binding()
		var facts dservice.ComboMemberFacts
		if b.Kind() == enum.RuntimeAgent {
			if c.agents != nil {
				_, err := c.agents.Inspect(ctx, b.AgentID())
				if err != nil && apperror.As(err).StatusCode() != apperror.StatusNotFound {
					return nil, err
				}
				facts.AgentExists = err == nil
			}
		} else {
			prov, ok := providers[b.ProviderID()]
			if !ok {
				// Inspect, not Load: a key that cannot be read is found out
				// by the call, and is no reason to call the provider missing.
				snap, err := c.providers.Inspect(ctx, b.ProviderID())
				if err != nil && apperror.As(err).StatusCode() != apperror.StatusNotFound {
					return nil, err
				}
				prov = snap.Provider
				providers[b.ProviderID()] = prov
			}
			facts.Provider = prov
			if prov != nil {
				m.Model, _ = prov.Model(b.ModelID())
				m.OnThisMachine = prov.OnThisMachine()
			}
		}
		m.Skip = dservice.ComboMemberVerdict(place, b, facts)
		out = append(out, m)
	}
	return out, nil
}

// Usable are the members of a combo that can run in place. None is an error
// that says why.
func (c *Catalog) Usable(ctx context.Context, id string, place dservice.ComboPlace) (*aggregate.Combo, []Member, error) {
	combo, err := c.Get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	members, err := c.Members(ctx, combo, place)
	if err != nil {
		return nil, nil, err
	}
	usable := slices.DeleteFunc(slices.Clone(members), func(m Member) bool { return m.Skip != "" })
	if len(usable) == 0 {
		return combo, nil, unavailable(combo.Name(), members, place)
	}
	return combo, usable, nil
}

// Names are the names of every stored combo, by id.
func (c *Catalog) Names(ctx context.Context) (map[string]string, error) {
	combos, err := c.store.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(combos))
	for _, combo := range combos {
		out[combo.ID()] = combo.Name()
	}
	return out, nil
}

// Name is how the owner knows a combo; its id when it cannot be read.
func (c *Catalog) Name(ctx context.Context, id string) string {
	if combo, err := c.store.Get(ctx, id); err == nil {
		return combo.Name()
	}
	return id
}

// Alive reports whether a combo has a member that still exists, wherever it
// may run.
func (c *Catalog) Alive(ctx context.Context, id string) bool {
	combo, err := c.store.Get(ctx, id)
	if err != nil {
		return false
	}
	members, err := c.Members(ctx, combo, dservice.ComboPlace{Agents: true})
	return err == nil && slices.ContainsFunc(members, func(m Member) bool { return !m.Skip.Missing() })
}

// RefusedLocalOnly says why a combo cannot run in a project that uses local
// models only; "" when a member can, or the combo cannot be read.
func (c *Catalog) RefusedLocalOnly(ctx context.Context, id string) string {
	combo, err := c.store.Get(ctx, id)
	if err != nil {
		return ""
	}
	place := dservice.ComboPlace{LocalModelsOnly: true}
	members, err := c.Members(ctx, combo, place)
	if err != nil {
		return ""
	}
	return refusedText(combo.Name(), members, place)
}

// unavailable is the refusal of a combo with nobody left in a place.
func unavailable(name string, members []Member, place dservice.ComboPlace) error {
	cause := ErrAllRemoved
	if slices.ContainsFunc(members, func(m Member) bool { return !m.Skip.Missing() }) {
		cause = nil
	}
	return apperror.NewCoded(400, CodeUnavailable, refusedText(name, members, place), cause)
}

// refusedText says why no member can run in a place, "" when one can.
func refusedText(name string, members []Member, place dservice.ComboPlace) string {
	skipped := func(r enum.ComboReason) bool {
		return slices.ContainsFunc(members, func(m Member) bool { return m.Skip == r })
	}
	switch {
	case slices.ContainsFunc(members, func(m Member) bool { return m.Skip == "" }):
		return ""
	case place.LocalModelsOnly && skipped(enum.ComboNotLocal):
		return fmt.Sprintf("No model in “%s” runs on this computer, and this project uses local models only. Add a local model to the combo, or pick another model.", name)
	case skipped(enum.ComboAgentPlace):
		return fmt.Sprintf("Only agents are left in “%s”, and agents cannot run here. Add a provider model to the combo, or pick another model.", name)
	default:
		return fmt.Sprintf("Every model in “%s” has been removed. Add one in Settings → Combos, or pick another model.", name)
	}
}

// Need is what the turn asks of a member beyond the place.
type Need struct {
	// Images: the new message carries an image.
	Images bool
	// Tokens is the size of the history a member has to take; 0 = unknown.
	Tokens int
	// Paused reports an agent that is waiting out a rate limit.
	Paused func(valueobject.RuntimeBinding) bool
}

// behind says why a member goes after the ones that can take the turn as it
// is; "" when it can take it itself.
func (n Need) behind(m Member) enum.ComboReason {
	if m.Binding().Kind() == enum.RuntimeAgent {
		// An agent reads files itself and compacts its own session.
		if n.Paused != nil && n.Paused(m.Binding()) {
			return enum.ComboRateLimited
		}
		return ""
	}
	if n.Images && !m.Model.AcceptsInput(enum.ModalityImage) {
		return enum.ComboNoImages
	}
	if n.Tokens > m.Model.BudgetWindow() {
		return enum.ComboTooLong
	}
	return ""
}

// Walk is one turn's way through a combo. The starter is fixed when it is
// built; each Next is the member that takes over.
type Walk struct {
	Combo *aggregate.Combo
	queue []step
	// passed are the members that stepped aside since the last TakePassed;
	// all are every one of the turn.
	passed, all []valueobject.ComboPass
	// down are providers no member can get an answer from: a refused
	// credential or no connection is about the provider, not the model.
	down map[string]enum.ComboReason
}

// step is one entry of the queue: a member to run, or one to note and pass.
type step struct {
	Member
	note enum.ComboReason
}

// Start builds the walk of one turn. A combo with nobody left in the place is
// an error that says why.
func (c *Catalog) Start(ctx context.Context, id string, place dservice.ComboPlace, need Need) (*Walk, error) {
	combo, err := c.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	members, err := c.Members(ctx, combo, place)
	if err != nil {
		return nil, err
	}
	var usable []int
	for i, m := range members {
		if m.Skip == "" {
			usable = append(usable, i)
		}
	}
	if len(usable) == 0 {
		return nil, unavailable(combo.Name(), members, place)
	}
	first := 0
	switch combo.Mode() {
	case enum.ComboRoundRobin:
		c.mu.Lock()
		first = usable[c.turns[id]%len(usable)]
		c.turns[id]++
		c.mu.Unlock()
	case enum.ComboRandom:
		first = usable[c.pick(len(usable))]
	}
	ready := slices.ContainsFunc(usable, func(i int) bool { return need.behind(members[i]) == "" })
	w := &Walk{Combo: combo, down: map[string]enum.ComboReason{}}
	var last []step
	for i := range members {
		m := members[(first+i)%len(members)]
		switch behind := need.behind(m); {
		case m.Skip != "":
			w.queue = append(w.queue, step{Member: m, note: m.Skip})
		case ready && behind != "":
			w.queue = append(w.queue, step{Member: m, note: behind})
			last = append(last, step{Member: m})
		default:
			w.queue = append(w.queue, step{Member: m})
		}
	}
	w.queue = append(w.queue, last...)
	return w, nil
}

// Next is the member that serves now; ok is false when nobody is left.
func (w *Walk) Next() (Member, bool) {
	for len(w.queue) > 0 {
		s := w.queue[0]
		w.queue = w.queue[1:]
		if s.note == "" {
			s.note = w.down[s.Binding().ProviderID()]
		}
		if s.note == "" {
			// A member put behind the others is here after all: it is not
			// one that stepped aside.
			own := func(p valueobject.ComboPass) bool { return p.BindingEndpoint == s.Binding().Endpoint() }
			w.passed = slices.DeleteFunc(w.passed, own)
			w.all = slices.DeleteFunc(w.all, own)
			return s.Member, true
		}
		w.note(s.Member, s.note)
	}
	return Member{}, false
}

func (w *Walk) note(m Member, reason enum.ComboReason) {
	p := valueobject.ComboPass{BindingEndpoint: m.Binding().Endpoint(), Reason: reason}
	if !slices.ContainsFunc(w.all, func(o valueobject.ComboPass) bool { return o.BindingEndpoint == p.BindingEndpoint }) {
		w.passed, w.all = append(w.passed, p), append(w.all, p)
	}
}

// Failed records that a member was asked and did not answer.
func (w *Walk) Failed(m Member, reason enum.ComboReason) {
	if id := m.Binding().ProviderID(); id != "" && reason.Provider() {
		w.down[id] = reason
	}
	w.note(m, reason)
}

// CanFollow reports whether a member can take over once m fails for reason.
func (w *Walk) CanFollow(m Member, reason enum.ComboReason) bool {
	return slices.ContainsFunc(w.Standby(), func(s Member) bool {
		return !reason.Provider() || s.Binding().ProviderID() == "" || s.Binding().ProviderID() != m.Binding().ProviderID()
	})
}

// Restrict rules out the members whose runtime the turn may not use.
func (w *Walk) Restrict(allowed func(enum.Runtime) bool) {
	for i := range w.queue {
		if !allowed(w.queue[i].Binding().Kind()) {
			w.queue[i].note = enum.ComboNotAllowed
		}
	}
}

// Standby are the members that can still take over, in order.
func (w *Walk) Standby() []Member {
	var out []Member
	for _, s := range w.queue {
		if s.note == "" && w.down[s.Binding().ProviderID()] == "" {
			out = append(out, s.Member)
		}
	}
	return out
}

// TakePassed hands over the members that stepped aside since the last call,
// for the line the thread shows. Members the place rules out every time are
// left out: the picker already marks them.
func (w *Walk) TakePassed() []valueobject.ComboPass {
	out := slices.DeleteFunc(w.passed, func(p valueobject.ComboPass) bool { return p.Reason.Static() })
	w.passed = nil
	return out
}

// Exhausted is the error of a turn nobody answered. cause is what the last
// member said. A combo whose only member failed answers with that member's
// own error: there is nothing to add to it.
func (w *Walk) Exhausted(cause error) error {
	if len(w.all) < 2 {
		return cause
	}
	parts := make([]string, 0, len(w.all))
	for _, p := range w.all {
		parts = append(parts, endpointName(p.BindingEndpoint)+" "+reasonText(p.Reason))
	}
	return apperror.NewCoded(503, CodeExhausted,
		fmt.Sprintf("None of the models in “%s” could answer: %s.", w.Combo.Name(), strings.Join(parts, "; ")), cause)
}

// SwitchText is the line a thread stores when a member takes over, as the
// next model reads it. worked says a member before it did part of the turn,
// cut that its last answer broke off.
func (w *Walk) SwitchText(passed []valueobject.ComboPass, to Member, worked, cut bool) string {
	parts := make([]string, 0, len(passed))
	for _, p := range passed {
		parts = append(parts, endpointName(p.BindingEndpoint)+" "+reasonText(p.Reason))
	}
	text := fmt.Sprintf("This turn went on with %s, from the model combo “%s”: %s.", endpointName(to.Binding().Endpoint()), w.Combo.Name(), strings.Join(parts, "; "))
	if worked {
		text += " Part of the work is already done above: go on from there and do not repeat a finished step."
	}
	if cut {
		text += " The last answer above broke off. Answer in full, because the reader may not have seen the cut part."
	}
	return text
}

func endpointName(e valueobject.BindingEndpoint) string {
	if e.AgentID != "" { // binding-constructor
		if e.ModelID != "" {
			return e.AgentID + " (" + e.ModelID + ")"
		}
		return e.AgentID
	}
	return e.ProviderID + "/" + e.ModelID
}

// reasonText finishes the sentence "<model> …".
func reasonText(r enum.ComboReason) string {
	switch r {
	case enum.ComboMissingProvider, enum.ComboMissingModel, enum.ComboMissingAgent:
		return "is not set up any more"
	case enum.ComboAgentPlace:
		return "cannot run here"
	case enum.ComboNotAllowed:
		return "is not allowed in this chat"
	case enum.ComboNotLocal:
		return "does not run on this computer"
	case enum.ComboRateLimited:
		return "reached its rate limit"
	case enum.ComboQuota:
		return "ran out of quota"
	case enum.ComboCredential:
		return "refused the sign-in"
	case enum.ComboUnreachable:
		return "could not be reached"
	case enum.ComboTimeout:
		return "did not answer in time"
	case enum.ComboRefused:
		return "refused the request"
	case enum.ComboBrokeOff:
		return "broke off"
	case enum.ComboTooLong:
		return "is too small for this thread"
	case enum.ComboNoImages:
		return "cannot see images"
	}
	return "failed"
}
