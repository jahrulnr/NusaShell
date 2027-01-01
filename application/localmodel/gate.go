// Package localmodel is the ADR-0021 gate: a project marked local models
// only keeps every model call that carries its content on this machine.
// The gate wraps each model port at composition so no caller reaches an
// unwrapped adapter, resolves whose content a call carries from the
// context (the room's project plus declared projects), and refuses what
// the rule does not admit — cloud providers and models, forwarding
// servers, agents, undeclared content, and state it cannot read.
package localmodel

import (
	"context"
	"errors"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// CodeLocalModelsOnly is the stable problem code every refusal maps to.
const CodeLocalModelsOnly = "local_models_only"

// ErrRefused is the sentinel every gate refusal unwraps to, so background
// callers can skip quietly with errors.Is.
var ErrRefused = errors.New("local models only")

// RefusalKind names which rule a refusal broke.
type RefusalKind int

const (
	RefuseCloudProvider RefusalKind = iota
	RefuseForwards
	RefuseCloudModel
	RefuseAgent
	RefuseCannotCheck
	RefuseUndeclared
)

// Refusal is the typed cause inside a gate refusal: which rule broke and
// which provider/model it was about. It is never returned alone — the gate
// wraps it in the app's error contract so HTTP answers 409 with
// CodeLocalModelsOnly.
type Refusal struct {
	Kind                RefusalKind
	ProviderID, ModelID string
}

// Is lets errors.Is(err, ErrRefused) hold for the wrapped refusal.
func (r *Refusal) Is(target error) bool { return target == ErrRefused }

func (r *Refusal) Error() string { return r.Text() }

// Text is the owner-facing sentence for this refusal.
func (r *Refusal) Text() string {
	switch r.Kind {
	case RefuseCloudProvider, RefuseCloudModel:
		return "This project uses local models only, and " + r.ProviderID + "/" + r.ModelID + " runs outside this machine. Pick a local model, or turn the switch off in the project settings."
	case RefuseForwards:
		return "This project uses local models only, and " + r.ProviderID + "/" + r.ModelID + " is passed on to another server. Pick a local model, or turn the switch off in the project settings."
	case RefuseAgent:
		return "This project uses local models only. NusaShell cannot see where an agent sends content, so agents are not available here. Pick a local model, or turn the switch off in the project settings."
	case RefuseCannotCheck:
		return "This project uses local models only, and NusaShell could not check whether " + r.ProviderID + "/" + r.ModelID + " stays on this machine. Make sure the model server is running, then try again."
	default: // RefuseUndeclared and anything unreadable
		return "A project uses local models only, and NusaShell could not tell whose content this call carries, so it was not sent."
	}
}

// RoomProject is the narrow conversation read the gate needs: a room's
// project id. drepo.Conversation satisfies it.
type RoomProject interface {
	Info(ctx context.Context, convID string) (drepo.ConversationInfo, error)
}

// Gate decides whether a model call or a content hand-off is admitted
// under the local-models-only rule. It reads project and room state live
// on every call — a switch flipped in Settings binds the very next call.
type Gate struct {
	projects drepo.Project
	rooms    RoomProject
	forward  dservice.ModelForwarding
	ready    func(ctx context.Context, provider string) error
}

// UseReady asks fn before every admitted model call whether the server
// behind the provider can take it. It is set once, before the first call.
func (g *Gate) UseReady(fn func(ctx context.Context, provider string) error) { g.ready = fn }

// New wires the gate. forward may be nil only when no local-only project
// can exist; a nil probe refuses every would-be-admitted model as
// unverifiable, so composition always provides one.
func New(projects drepo.Project, rooms RoomProject, forward dservice.ModelForwarding) *Gate {
	return &Gate{projects: projects, rooms: rooms, forward: forward}
}

func (g *Gate) refuse(kind RefusalKind, prov *aggregate.Provider, model entity.Model) error {
	r := &Refusal{Kind: kind}
	if prov != nil {
		r.ProviderID = prov.ID()
	}
	if model.ID() != "" {
		r.ModelID = model.ID()
	}
	return apperror.NewCoded(409, CodeLocalModelsOnly, r.Text(), r)
}

// switchedContent resolves whose content the call carries and returns the
// subset of involved projects that have the switch on. A nil map admits.
// An error means state could not be read — the caller refuses.
func (g *Gate) switchedContent(ctx context.Context) (map[string]bool, error) {
	list, err := g.projects.List(ctx)
	if err != nil {
		return nil, err
	}
	flags := make(map[string]bool, len(list))
	anyOn := false
	for _, p := range list {
		flags[p.ID()] = p.LocalModelsOnly()
		anyOn = anyOn || p.LocalModelsOnly()
	}
	if !anyOn {
		return nil, nil // the common path: no probe, no room read, no network
	}
	var ids []string
	roomKnown := false
	if convID := dservice.ConversationID(ctx); convID != "" {
		roomKnown = true
		// A caller holding the room's aggregate binds its project directly:
		// the first turn resolves its model before the send job persists
		// the room, so the stored read cannot answer yet. The binding adds
		// to the stored answer, never replaces it.
		boundProject, bound := dservice.RoomProject(ctx)
		if bound && boundProject != "" {
			ids = append(ids, boundProject)
		}
		info, err := g.rooms.Info(ctx, convID)
		if err != nil {
			if !bound || apperror.As(err).StatusCode() != apperror.StatusNotFound {
				return nil, err
			}
			// The room is not persisted yet; the bound aggregate project is
			// the claim, and no binding means the room has no project.
		} else if info.ProjectID != "" {
			ids = append(ids, info.ProjectID)
		}
	}
	ids = append(ids, dservice.ContentProjects(ctx)...)
	if !roomKnown && !dservice.ContentDeclared(ctx) {
		return nil, errUndeclared
	}
	// A declared or room-named project that is not in the list is state
	// the gate cannot read — a deleted project, a stale id. While any
	// project is on, that is a refusal, not an admission.
	for _, id := range ids {
		if _, ok := flags[id]; !ok {
			return nil, errUnknownProject
		}
	}
	on := map[string]bool{}
	for _, id := range ids {
		if flags[id] {
			on[id] = true
		}
	}
	return on, nil
}

var errUndeclared = errors.New("content owner undeclared")
var errUnknownProject = errors.New("content owner project unknown")

// Admit decides one model call: with no switched-on project involved it
// returns nil without probing; otherwise the (provider, model) pair must
// stay on this machine.
func (g *Gate) Admit(ctx context.Context, prov *aggregate.Provider, model entity.Model) error {
	on, err := g.switchedContent(ctx)
	if err != nil {
		if errors.Is(err, errUndeclared) {
			return g.refuse(RefuseUndeclared, prov, model)
		}
		return g.refuse(RefuseUndeclared, prov, model)
	}
	if len(on) == 0 {
		return nil
	}
	return g.checkModel(ctx, prov, model)
}

// checkModel applies the static rule, then the forwarding probe when the
// pair otherwise looks local.
func (g *Gate) checkModel(ctx context.Context, prov *aggregate.Provider, model entity.Model) error {
	reason := dservice.ModelLocalVerdict(prov, model, false)
	if reason == dservice.LocalModelOK {
		if g.forward == nil {
			return g.refuse(RefuseCannotCheck, prov, model)
		}
		forwards, err := g.forward.Forwards(ctx, prov, model)
		if err != nil {
			return g.refuse(RefuseCannotCheck, prov, model)
		}
		if forwards {
			reason = dservice.LocalModelForwards
		}
	}
	switch reason {
	case dservice.LocalModelCloudProvider:
		return g.refuse(RefuseCloudProvider, prov, model)
	case dservice.LocalModelForwards:
		return g.refuse(RefuseForwards, prov, model)
	case dservice.LocalModelCloudModel:
		return g.refuse(RefuseCloudModel, prov, model)
	}
	return nil
}

// AdmitWebProvider decides one provider-native web search or fetch call:
// the caller holds the provider identity a turn bound (endpoint,
// aggregator, model) but not the aggregate. The refusal names the endpoint
// where a provider id is unknown.
func (g *Gate) AdmitWebProvider(ctx context.Context, p dservice.WebProvider) error {
	on, err := g.switchedContent(ctx)
	if err != nil {
		return g.refuse(RefuseUndeclared, nil, entity.Model{})
	}
	if len(on) == 0 {
		return nil
	}
	reason := dservice.LocalModelVerdictParts(aggregate.EndpointOnThisMachine(p.Endpoint), p.Aggregator, p.Model, false)
	if reason == dservice.LocalModelOK {
		if g.forward == nil {
			return g.refuseWeb(RefuseCannotCheck, p)
		}
		forwards, err := g.forward.ForwardsEndpoint(ctx, p.Endpoint, p.Model)
		if err != nil {
			return g.refuseWeb(RefuseCannotCheck, p)
		}
		if forwards {
			reason = dservice.LocalModelForwards
		}
	}
	switch reason {
	case dservice.LocalModelCloudProvider:
		return g.refuseWeb(RefuseCloudProvider, p)
	case dservice.LocalModelForwards:
		return g.refuseWeb(RefuseForwards, p)
	case dservice.LocalModelCloudModel:
		return g.refuseWeb(RefuseCloudModel, p)
	}
	return nil
}

func (g *Gate) refuseWeb(kind RefusalKind, p dservice.WebProvider) error {
	r := &Refusal{Kind: kind, ProviderID: p.Endpoint, ModelID: p.Model}
	return apperror.NewCoded(409, CodeLocalModelsOnly, r.Text(), r)
}

// AdmitAgent decides one agent call: agents are refused wherever switched
// content is involved, because where an agent sends content is not visible.
func (g *Gate) AdmitAgent(ctx context.Context) error {
	on, err := g.switchedContent(ctx)
	if err != nil || len(on) > 0 {
		return g.refuse(RefuseAgent, nil, entity.Model{})
	}
	return nil
}

// MayHandTo reports whether content of sourceProjectID may reach the
// reader — a room (readerConvID) or a project (readerProjectID). Content
// of a project without the switch is free to go anywhere; content of a
// switched-on project reaches only rooms under the same rule. An error
// means reader state could not be read.
func (g *Gate) MayHandTo(ctx context.Context, sourceProjectID, readerConvID, readerProjectID string) (bool, error) {
	if sourceProjectID == "" {
		return true, nil
	}
	src, err := g.projects.Get(ctx, sourceProjectID)
	if err != nil {
		return false, err
	}
	if !src.LocalModelsOnly() {
		return true, nil
	}
	reader := readerProjectID
	if reader == "" && readerConvID != "" {
		info, err := g.rooms.Info(ctx, readerConvID)
		if err != nil {
			return false, err
		}
		reader = info.ProjectID
	}
	if reader == "" {
		return false, nil
	}
	dst, err := g.projects.Get(ctx, reader)
	if err != nil {
		return false, err
	}
	return dst.LocalModelsOnly(), nil
}

// LocalOnly reports whether the project has the switch on — the answer the
// conversation view and pickers render.
func (g *Gate) LocalOnly(ctx context.Context, projectID string) (bool, error) {
	if projectID == "" {
		return false, nil
	}
	p, err := g.projects.Get(ctx, projectID)
	if err != nil {
		return false, err
	}
	return p.LocalModelsOnly(), nil
}
