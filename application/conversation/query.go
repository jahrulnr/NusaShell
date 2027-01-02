package appconversation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"

	appjob "github.com/jahrulnr/nusashell/application/job"
	applocalmodel "github.com/jahrulnr/nusashell/application/localmodel"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Info returns the lightweight projection for one conversation.
//
// While a turn runs, the binding it uses answers "what is answering me now":
// the stored binding is what a later turn will use, which is a different
// question. Once the turn ends the active binding is empty and the stored one
// answers again — a failed turn never rebinds, so it reads as the old model.
func (app *ConversationApp) Info(ctx context.Context, id string) (drepo.ConversationInfo, error) {
	app.refreshConfig()
	deps := app.depsSnapshot()
	info, err := deps.Convs.Info(ctx, id)
	if err != nil {
		return info, err
	}
	if !info.SideDetachedAt.IsZero() || info.SidePrepared {
		return info, apperror.NewNotFoundError("conversation "+id, nil)
	}
	if _, _, err := deps.ProjectSide(ctx, &info); err != nil {
		return info, err
	}
	info.Runtime = enum.RuntimeOfBinding(info.AgentID, info.Studio)
	// Binding health is a fact about the stored owner intent. A running
	// fallback turn may answer with another model, but it never makes that
	// model the room's binding. One room's links answer both the health
	// verdict and the row's chats.
	stored := []drepo.ConversationInfo{info}
	var links []aggregate.ChannelLink
	if app.channelLinks != nil {
		if links, err = app.channelLinks.ListByConversation(ctx, id); err != nil {
			return info, err
		}
	}
	if err := decorateBindingHealth(ctx, deps, stored, links); err != nil {
		return info, err
	}
	status, fallback, chatLinks := stored[0].BindingStatus, stored[0].BindingFallback, stored[0].ChatLinks
	if active, ok := app.activeBinding(id); ok {
		info.Runtime = active.Kind
		info.AgentID = active.AgentID
		info.ProviderID = active.ProviderID
		info.ModelID = active.ModelID
	}
	info.BindingStatus, info.BindingFallback, info.ChatLinks = status, fallback, chatLinks
	resolveCwd(ctx, &info, deps)
	if info.FusionID != "" {
		for _, role := range enum.SideRoles() {
			side, ok, err := app.SideRoom(ctx, id, role)
			if err != nil {
				return info, err
			}
			if ok && !side.SidePrepared {
				if info.SideIDs == nil {
					info.SideIDs = map[enum.RoomRole]string{}
				}
				info.SideIDs[role] = side.ID
			}
		}
	}
	one := []drepo.ConversationInfo{info}
	if err := app.decorateLocalModels(ctx, deps, one); err != nil {
		return info, err
	}
	info.LocalModels = one[0].LocalModels
	return info, nil
}

// Exists reports whether the room's stored record is still present — the
// narrow probe board reads use to mark actors whose room was deleted.
// Unlike Info it answers storage, not visibility: it skips the projection
// decoration and the side-room rules, so a detached side room still
// exists.
func (app *ConversationApp) Exists(ctx context.Context, id string) (bool, error) {
	deps := app.depsSnapshot()
	_, err := deps.Convs.Info(ctx, id)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// AgentRoom reports whether the stored room runs an agent. A missing room
// is not one. Admission uses this so an agent turn opens as preparing.
func (app *ConversationApp) AgentRoom(convID string) bool {
	if convID == "" {
		return false
	}
	info, err := app.Info(context.Background(), convID)
	if err != nil {
		return false
	}
	return info.Kind().QueriesAgentSessionOptions()
}

// activeRuntime is the snapshot a running turn exposes: the kind and the
// identifiers it is actually using. A job that does not satisfy it answers
// nothing.
type activeRuntime interface {
	Active() (appjob.ActiveBinding, bool)
}

// activeBinding reads the running job's snapshot. ok=false when no turn runs
// or it already cleared the binding at its end.
func (app *ConversationApp) activeBinding(convID string) (appjob.ActiveBinding, bool) {
	app.mu.Lock()
	w := app.workers[convID]
	app.mu.Unlock()
	if w == nil {
		return appjob.ActiveBinding{}, false
	}
	job := w.Running()
	if job == nil {
		return appjob.ActiveBinding{}, false
	}
	binding, ok := job.(activeRuntime)
	if !ok {
		return appjob.ActiveBinding{}, false
	}
	return binding.Active()
}

// CanCompact reports whether manual compaction would fold new live history.
func (app *ConversationApp) CanCompact(ctx context.Context, id string) (bool, error) {
	deps := app.depsSnapshot()
	conv, err := deps.Convs.Load(ctx, id)
	if err != nil {
		return false, err
	}
	return conv.CanManualCompact(deps.Config.CompactKeepTail), nil
}

// List returns conversation projections ordered by recent activity. A
// fusion's sidekick room is not one of the owner's threads: it is reached
// through its lead, so it is not listed.
func (app *ConversationApp) List(ctx context.Context) ([]drepo.ConversationInfo, error) {
	app.refreshConfig()
	deps := app.depsSnapshot()
	rows, err := deps.Convs.List(ctx)
	if err != nil {
		return nil, err
	}
	roomExists := make(map[string]bool, len(rows))
	for _, r := range rows {
		roomExists[r.ID] = true
	}
	rows = slices.DeleteFunc(rows, func(r drepo.ConversationInfo) bool {
		return !r.Listed(func(id string) bool { return roomExists[id] })
	})
	if err := app.decorateRows(ctx, deps, rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// decorateRows is shared by List and Workers: one link read answers both
// the binding-health test and each row's chats — never a per-room query —
// and every row resolves its projected tool directory.
func (app *ConversationApp) decorateRows(ctx context.Context, deps appjob.Deps, rows []drepo.ConversationInfo) error {
	var links []aggregate.ChannelLink
	var err error
	if app.channelLinks != nil {
		if links, err = app.channelLinks.List(ctx); err != nil {
			return err
		}
	}
	if err := decorateBindingHealth(ctx, deps, rows, links); err != nil {
		return err
	}
	if err := app.decorateLocalModels(ctx, deps, rows); err != nil {
		return err
	}
	for i := range rows {
		resolveCwd(ctx, &rows[i], deps)
	}
	return nil
}

// decorateLocalModels fills each row's LocalModels projection (ADR-0021):
// one project list answers every row's switch, and the refusal text comes
// from the same static verdict the gate applies — no forwarding probe, so
// a list never waits on a model server. Providers and fusions load once
// per distinct id.
func (app *ConversationApp) decorateLocalModels(ctx context.Context, deps appjob.Deps, rows []drepo.ConversationInfo) error {
	if deps.Projects == nil {
		return nil
	}
	projects, err := deps.Projects.List(ctx)
	if err != nil {
		return err
	}
	on := make(map[string]bool, len(projects))
	anyOn := false
	for _, p := range projects {
		on[p.ID()] = p.LocalModelsOnly()
		anyOn = anyOn || p.LocalModelsOnly()
	}
	if !anyOn {
		return nil
	}
	provCache := map[string]*aggregate.Provider{}
	fusionCache := map[string]*aggregate.Fusion{}
	for i := range rows {
		rows[i].LocalModels.Only = on[rows[i].ProjectID]
		if rows[i].LocalModels.Only {
			rows[i].LocalModels.Refused = localRefusalText(ctx, deps, rows[i], provCache, fusionCache)
		}
	}
	return nil
}

// localRefusalText answers the gate's refusal sentence for the room's
// current runtime under the static rule — agent, fusion side, or the
// bound provider/model. "" admits.
func localRefusalText(ctx context.Context, deps appjob.Deps, info drepo.ConversationInfo, provCache map[string]*aggregate.Provider, fusionCache map[string]*aggregate.Fusion) string {
	refuse := func(kind applocalmodel.RefusalKind, prov *aggregate.Provider, m entity.Model) string {
		return (&applocalmodel.Refusal{Kind: kind, ProviderID: providerIDOf(prov), ModelID: m.ID()}).Text()
	}
	verdict := func(providerID, modelID string) string {
		if providerID == "" {
			return ""
		}
		prov, ok := provCache[providerID]
		if !ok {
			if deps.Providers == nil {
				return ""
			}
			p, err := deps.Providers.Load(ctx, providerID)
			if err != nil {
				return ""
			}
			prov, provCache[providerID] = p, p
		}
		m, ok := prov.Model(modelID)
		if !ok {
			return ""
		}
		switch dservice.ModelLocalVerdict(prov, m, false) {
		case dservice.LocalModelCloudProvider:
			return refuse(applocalmodel.RefuseCloudProvider, prov, m)
		case dservice.LocalModelForwards:
			return refuse(applocalmodel.RefuseForwards, prov, m)
		case dservice.LocalModelCloudModel:
			return refuse(applocalmodel.RefuseCloudModel, prov, m)
		}
		return ""
	}
	if info.ComboID != "" && deps.Combos != nil {
		return deps.Combos.RefusedLocalOnly(ctx, info.ComboID)
	}
	if info.Kind().MirrorsAgentCommands() {
		return refuse(applocalmodel.RefuseAgent, nil, entity.Model{})
	}
	if info.FusionID != "" {
		if deps.Fusions == nil {
			return ""
		}
		f, ok := fusionCache[info.FusionID]
		if !ok {
			fusion, err := deps.Fusions.Get(ctx, info.FusionID)
			if err != nil {
				return ""
			}
			f, fusionCache[info.FusionID] = fusion, fusion
		}
		for _, side := range []valueobject.FusionSide{f.Lead(), f.Sidekick()} {
			b := side.Binding()
			if b.Combo() != "" {
				if deps.Combos != nil {
					if text := deps.Combos.RefusedLocalOnly(ctx, b.Combo()); text != "" {
						return text
					}
				}
				continue
			}
			if b.Kind() == enum.RuntimeAgent {
				return refuse(applocalmodel.RefuseAgent, nil, entity.Model{})
			}
			if text := verdict(b.ProviderID(), b.ModelID()); text != "" {
				return text
			}
		}
		return ""
	}
	return verdict(info.ProviderID, info.ModelID)
}

func providerIDOf(p *aggregate.Provider) string {
	if p == nil {
		return ""
	}
	return p.ID()
}

// resolveCwd fills the projected tool directory: the bound workspace, or
// the environment driver's default when none is bound — the same
// resolution TurnWorkspace makes for a turn. An unregistered driver
// leaves it empty rather than failing the projection: the room still
// opens, its turns just cannot run.
func resolveCwd(ctx context.Context, info *drepo.ConversationInfo, deps appjob.Deps) {
	info.Cwd = info.Workspace
	if info.Cwd != "" {
		return
	}
	if driver, err := deps.Environment(ctx, info.Environment, info.EnvironmentTargetID); err == nil {
		info.Cwd = driver.FallbackRoot()
	}
}

// decorateBindingHealth computes every row from one provider/agent catalog
// read and the channel links the caller already read — never one catalog or
// link query per room. It also fills each row's ChatLinks.
func decorateBindingHealth(ctx context.Context, deps appjob.Deps, rows []drepo.ConversationInfo, links []aggregate.ChannelLink) error {
	if len(rows) == 0 {
		return nil
	}
	snap, err := appjob.LoadBindingSnapshot(ctx, deps.Providers, deps.Agents)
	if err != nil {
		return err
	}
	channelRooms := map[string]bool{}
	byRoom := map[string][]drepo.ChatLinkInfo{}
	for _, link := range links {
		c := link.Chat()
		channelRooms[link.ConversationID()] = true
		byRoom[link.ConversationID()] = append(byRoom[link.ConversationID()], drepo.ChatLinkInfo{
			Channel: c.Channel(), ChatID: c.ChatID(), Thread: c.Thread(), Key: c.Key(),
			Display: link.Display(), Group: link.IsGroup(), Since: link.CreatedAt(),
		})
	}
	appjob.DecorateBindingHealth(rows, snap, deps.Models, channelRooms)
	decorateComboHealth(ctx, deps, rows, channelRooms)
	for i := range rows {
		chatLinks := byRoom[rows[i].ID]
		slices.SortStableFunc(chatLinks, func(a, b drepo.ChatLinkInfo) int { return a.Since.Compare(b.Since) })
		rows[i].ChatLinks = chatLinks
	}
	return nil
}

// decorateComboHealth corrects the rows a model combo has a say in. A room on
// a combo is well while one of its models exists, whatever became of the one
// that served last; and a Threads role on a combo covers a room whose own
// model is gone.
func decorateComboHealth(ctx context.Context, deps appjob.Deps, rows []drepo.ConversationInfo, channelRooms map[string]bool) {
	if deps.Combos == nil {
		return
	}
	alive := map[string]bool{}
	lives := func(id string) bool {
		if _, ok := alive[id]; !ok {
			alive[id] = deps.Combos.Alive(ctx, id)
		}
		return alive[id]
	}
	role := deps.Models.Threads
	cover := valueobject.ComboOf(role.Provider, role.Model)
	for i := range rows {
		r := &rows[i]
		if r.BindingStatus == enum.BindingOK {
			continue
		}
		if r.ComboID != "" && lives(r.ComboID) {
			r.BindingStatus, r.BindingFallback = enum.BindingOK, nil
			continue
		}
		if cover != "" && r.BindingStatus != enum.BindingMissingAgent && !channelRooms[r.ID] && lives(cover) {
			r.BindingFallback = &valueobject.BindingFallbackPreview{Role: "threads", ProviderID: role.Provider, ModelID: role.Model}
		}
	}
}

// History returns a ranged slice of the conversation's global message history.
func (app *ConversationApp) History(ctx context.Context, id string, start, end int) ([]entity.Message, error) {
	deps := app.depsSnapshot()
	return deps.Convs.LoadAt(ctx, id, start, end)
}

// ToolSchemas resolves the catalog for a persisted room. An empty or
// not-yet-persisted room uses the local environment's starting catalog.
func (app *ConversationApp) ToolSchemas(ctx context.Context, convID string) ([]valueobject.ToolSchema, error) {
	deps := app.depsSnapshot()
	kind, targetID := aggregate.DefaultEnvironment, ""
	if convID != "" {
		conv, err := deps.Convs.Load(ctx, convID)
		if err == nil {
			kind, targetID = conv.Environment(), conv.EnvironmentTargetID()
		} else if apperror.As(err).StatusCode() != apperror.StatusNotFound {
			return nil, err
		}
	}
	driver, err := deps.Environment(ctx, kind, targetID)
	if err != nil {
		return nil, err
	}
	return driver.ToolSchemas(), nil
}

// Compact folds the live tail into a checkpoint on the room's worker —
// queued like a send so a running turn finishes first.
func (app *ConversationApp) Compact(ctx context.Context, convID string) error {
	res := make(chan error, 1)
	j := &appjob.Compact{Ctx: ctx}
	j.Result = res
	app.post(convID, j)
	select {
	case err := <-res:
		return err
	case <-ctx.Done():
		return apperror.New(408, "compact request canceled", ctx.Err())
	}
}

// Annotation is a partial change to a room's own metadata; a nil field
// keeps its value.
type Annotation struct {
	Title *string
	// IfTitle makes the title change conditional: it applies only while
	// the room still has this title, else 409.
	IfTitle   *string
	ProjectID *string // "" takes the room out of its project
	// FromProjectID makes the project move conditional: it applies only
	// while the room is in this project ("" = none), else 409.
	FromProjectID *string
	Pinned        *bool
	// MemoryOff keeps memory out of the room (true) or lets it back.
	MemoryOff *bool
	Label     *string // "" clears the @handle
	// Routing overrides where replies go; ResetRouting returns to default.
	Routing      *valueobject.Routing
	ResetRouting bool
	// AgentOptions are picks of the bound agent's session options, applied in
	// order after any runtime change; an empty value returns that option to
	// the agent's default.
	AgentOptions valueobject.ConfigSelections
	// Runtime rebinds the room without running a turn: the picker's
	// choice, applied at once so every ingress — a chat, an automation,
	// another browser — runs what the owner selected.
	Runtime *RuntimeBinding
	// Effort and Upstream are the picker's reasoning effort and aggregator
	// pin, kept on the room for the same reason.
	Effort   *enum.Effort
	Upstream *string
	// Persona switches the room's persona ("" or "default" = the default
	// one). A persona that suggests a model brings it with the picks that
	// ride it — effort and upstream for a provider model, session options for
	// an agent — unless the same annotation names its own.
	Persona *string
	// Fusion makes the room the lead of a fusion ("" = none). It brings the
	// fusion's lead as the room's runtime; a runtime pick that names no
	// fusion takes the room out of the one it leads.
	Fusion *string
	// AutoContinue is the room's pick for resuming an interrupted turn;
	// inherit follows the server default.
	AutoContinue *enum.AutoContinue
}

// RuntimeBinding is the picker's selection. It is the job's type: the
// application passes it through untouched.
type RuntimeBinding = appjob.RuntimeBinding

// Annotate applies an Annotation. A runtime binding, a reasoning effort, an
// upstream pin, and an agent session-option pick are never applied now: they are
// parked for the room's next turn, because a running turn owns the record they
// would be written to and a turn's runtime is fixed when it starts. Everything
// else is queued on the room's worker as before, and a room that actually
// changed is announced — the same notice a title or a fork sends.
//
// parked reports that a pick waits for the next turn: the difference between
// "accepted, applies to the next turn" and "done", which a caller must not blur.
func (app *ConversationApp) Annotate(ctx context.Context, convID string, a Annotation) (parked bool, err error) {
	owned, err := app.sideOwnsRuntime(ctx, convID)
	if err != nil {
		return false, err
	}
	if owned && (a.Runtime != nil || a.Effort != nil || a.Upstream != nil || len(a.AgentOptions) > 0) {
		return false, fusionOwnedRefusal()
	}
	if a.Persona != nil {
		if a, err = app.withPersona(ctx, convID, a); err != nil {
			return false, err
		}
		if owned {
			a.Runtime, a.Effort, a.Upstream, a.AgentOptions = nil, nil, nil, nil
		}
	}
	if a.Fusion != nil {
		if a, err = app.withFusion(ctx, convID, a); err != nil {
			return false, err
		}
	} else if a.Runtime != nil {
		// The picker chose a plain runtime: the room leaves its fusion.
		none := ""
		a.Fusion = &none
	}
	if sel, ok := pickOf(a); ok && app.running(convID) {
		if err := app.parkSelection(ctx, convID, a, sel); err != nil {
			return false, err
		}
		parked = true
		a.Runtime, a.Effort, a.Upstream, a.AgentOptions, a.Persona, a.Fusion = nil, nil, nil, nil, nil, nil
		if a.nothingElse() {
			return true, nil
		}
	}
	res := make(chan error, 1)
	j := &appjob.Annotate{Ctx: ctx, Title: a.Title, IfTitle: a.IfTitle, ProjectID: a.ProjectID, FromProjectID: a.FromProjectID, Pinned: a.Pinned, MemoryOff: a.MemoryOff,
		Label: a.Label, Routing: a.Routing, ResetRouting: a.ResetRouting, AgentOptions: a.AgentOptions, Runtime: a.Runtime,
		Effort: a.Effort, Upstream: a.Upstream, Persona: a.Persona, Fusion: a.Fusion, AutoContinue: a.AutoContinue}
	j.Result = res
	app.post(convID, j)
	select {
	case err := <-res:
		if err != nil {
			return parked, err
		}
		app.notifyChanged(convID)
		return parked, nil
	case <-ctx.Done():
		return parked, apperror.New(408, "update request canceled", ctx.Err())
	}
}

// AdoptBinding gives convID all that srcID runs on, while convID has no binding
// of its own, and answers whether it took it. It is queued on the room's worker
// like any annotation, so an owner's pick that lands first wins. A room whose
// turn runs is left alone: that turn is settling its binding.
func (app *ConversationApp) AdoptBinding(ctx context.Context, convID, srcID string) (bool, error) {
	if app.running(convID) {
		return false, nil
	}
	res := make(chan error, 1)
	j := &appjob.Annotate{Ctx: ctx, BindingOf: srcID}
	j.Result = res
	app.post(convID, j)
	select {
	case err := <-res:
		if errors.Is(err, aggregate.ErrRoomBound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		app.notifyChanged(convID)
		return true, nil
	case <-ctx.Done():
		return false, apperror.New(408, "update request canceled", ctx.Err())
	}
}

// pickOf answers the part of an annotation that waits for the next turn, if it
// carries one.
func pickOf(a Annotation) (drepo.PendingSelection, bool) {
	if a.Runtime == nil && a.Effort == nil && a.Upstream == nil && len(a.AgentOptions) == 0 && a.Persona == nil && a.Fusion == nil {
		return drepo.PendingSelection{}, false
	}
	sel := drepo.PendingSelection{}
	if a.Runtime != nil && !a.Runtime.IsZero() {
		b := *a.Runtime
		sel.Binding = &b
	}
	if a.Effort != nil {
		effort := *a.Effort
		sel.Effort = &effort
	}
	if a.Upstream != nil {
		upstream := *a.Upstream
		sel.Upstream = &upstream
	}
	if len(a.AgentOptions) > 0 {
		sel.Options = make(map[string]string, len(a.AgentOptions))
		for _, o := range a.AgentOptions {
			sel.Options[o.ID] = o.Value
		}
	}
	if a.Persona != nil {
		persona := *a.Persona
		sel.Persona = &persona
	}
	if a.Fusion != nil {
		fusion := *a.Fusion
		sel.Fusion = &fusion
	}
	return sel, true
}

// withFusion checks the fusion an annotation makes the room lead and binds
// the room to the fusion's lead: the lead is the runtime the owner talks
// to. "" takes the room out of its fusion and keeps its runtime. A lead
// that is gone refuses the pick, since the room would run something the
// owner did not choose.
func (app *ConversationApp) withFusion(ctx context.Context, convID string, a Annotation) (Annotation, error) {
	id := strings.TrimSpace(*a.Fusion)
	a.Fusion = &id
	if id == "" {
		return a, nil
	}
	deps := app.depsSnapshot()
	if deps.Fusions == nil {
		return a, apperror.New(503, "fusions are unavailable", nil)
	}
	f, err := deps.Fusions.Get(ctx, id)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return a, apperror.New(400, "unknown fusion", err)
		}
		return a, err
	}
	info, err := deps.Convs.Info(ctx, convID)
	if err != nil {
		return a, err
	}
	if err := f.CheckEnvironment(info.Environment); err != nil {
		return a, appjob.RoomMoveError(err, "")
	}
	scratch, err := aggregate.NewConversation("")
	if err != nil {
		return a, err
	}
	if err := scratch.SetEnvironment(info.Environment, info.EnvironmentTargetID); err != nil {
		return a, err
	}
	lead := f.Lead().Binding()
	if err := appjob.BindRuntime(ctx, deps, scratch, lead); err != nil {
		return a, err
	}
	a.Runtime = &lead
	return a, nil
}

// withPersona checks the persona an annotation switches to and brings the
// model it suggests and the picks riding it, for the fields the annotation
// leaves unset: an
// explicit pick in the same write is the owner's later word. The persona is
// named by its stored id, so "default" and "" are one.
func (app *ConversationApp) withPersona(ctx context.Context, convID string, a Annotation) (Annotation, error) {
	deps := app.depsSnapshot()
	if deps.Personas == nil {
		return a, apperror.New(503, "personas are unavailable", nil)
	}
	id := strings.TrimSpace(*a.Persona)
	if id == "" {
		id = aggregate.DefaultPersonaID
	}
	p, err := deps.Personas.Get(ctx, id)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return a, apperror.New(400, "unknown persona", err)
		}
		return a, err
	}
	a.Persona = &id
	b := p.Binding()
	if b.IsZero() || a.Runtime != nil {
		return a, nil
	}
	// A suggested model that is gone (its provider or agent deleted, or the
	// catalog dropped it) does not block the switch: the room keeps its own
	// model, and the persona editor shows the suggestion as missing. The
	// check is the binding's one applier, run on a scratch room that runs
	// where the room runs — an agent suggestion on another machine is one
	// the room cannot take, so it falls to the same keep-its-own-model path.
	info, err := deps.Convs.Info(ctx, convID)
	if err != nil {
		return a, err
	}
	scratch, err := aggregate.NewConversation("")
	if err != nil {
		return a, err
	}
	if err := scratch.SetEnvironment(info.Environment, info.EnvironmentTargetID); err != nil {
		return a, err
	}
	if err := appjob.BindRuntime(ctx, deps, scratch, b); err != nil {
		if apperror.As(err).StatusCode() == 400 {
			return a, nil
		}
		return a, err
	}
	a.Runtime = &b
	if b.Combo() != "" {
		return a, nil // each of its models brings its own settings
	}
	if e := p.Effort(); !e.IsUnset() && a.Effort == nil {
		a.Effort = &e
	}
	if u := p.Upstream(); u != "" && a.Upstream == nil {
		a.Upstream = &u
	}
	// Options join after the annotation's own, which win on the same id; the
	// job applies them after the rebind, which clears a changed agent's.
	for _, o := range p.AgentOptions() {
		if _, ok := a.AgentOptions.Value(o.ID); !ok {
			a.AgentOptions = append(a.AgentOptions, o)
		}
	}
	return a, nil
}

// nothingElse reports whether an annotation carries nothing but the pick that
// was just parked.
func (a Annotation) nothingElse() bool {
	return a.Title == nil && a.ProjectID == nil && a.Pinned == nil && a.MemoryOff == nil &&
		a.Label == nil && a.Routing == nil && !a.ResetRouting && a.AutoContinue == nil
}

// parkSelection writes the pick where the next turn will find it, validating a
// binding on the way: a deleted agent or a model the catalog dropped is refused
// while the owner is still here, not discovered at the turn.
func (app *ConversationApp) parkSelection(ctx context.Context, convID string, a Annotation, sel drepo.PendingSelection) error {
	deps := app.depsSnapshot()
	if a.Runtime != nil || a.Effort != nil || a.Upstream != nil {
		conv, err := deps.Convs.Load(ctx, convID)
		if err != nil {
			return err
		}
		if a.Runtime != nil {
			if err := appjob.BindRuntime(ctx, deps, conv, *a.Runtime); err != nil {
				return err
			}
		}
		if a.Effort != nil || a.Upstream != nil {
			// The turn that applies a parked pick drops an effort or upstream it
			// cannot take, so the refusal comes here, while the owner is present.
			kind, comboID, err := parkedKind(ctx, deps, conv, a.Runtime != nil)
			if err != nil {
				return err
			}
			if err := appjob.ComboPickRefusal(comboID, a.Effort, a.Upstream, len(a.AgentOptions)); err != nil {
				return err
			}
			if err := appjob.AgentPickRefusal(kind, a.Effort, a.Upstream); err != nil {
				return err
			}
		}
	}
	sel.AcceptedAt = time.Now().UTC()
	return deps.Convs.SavePendingSelection(ctx, convID, sel)
}

// parkedKind is the kind the next turn runs once a pick parks, and the combo
// it runs on. bound says
// the pick's own binding is already applied to conv, and then conv answers.
// Otherwise a binding that already waits decides, and the room's own kind
// answers when nothing waits. The parked binding's kind owns the pick.
func parkedKind(ctx context.Context, deps appjob.Deps, conv *aggregate.Conversation, bound bool) (kind enum.Runtime, comboID string, err error) {
	if bound {
		return conv.Runtime(), conv.ComboID(), nil
	}
	waiting, ok, err := deps.Convs.PendingSelection(ctx, conv.ID())
	if err != nil {
		return "", "", err
	}
	if ok && waiting.Binding != nil && !waiting.Binding.IsZero() {
		return waiting.Binding.Kind(), waiting.Binding.Combo(), nil
	}
	return conv.Runtime(), conv.ComboID(), nil
}

// Pending answers what the room waits to apply on its next turn.
//
// A pick a running turn already applied is in play, not waiting: it is hidden
// until that turn ends. The comparison is by acceptedAt, so a pick taken after
// the consumption is a different generation and stays visible. This is the only
// filter — the turn jobs read Convs.PendingSelection directly, because a filtered
// read would tell the applying turn that nothing waits.
func (app *ConversationApp) Pending(ctx context.Context, convID string) (drepo.PendingSelection, bool, error) {
	sel, ok, err := app.depsSnapshot().Convs.PendingSelection(ctx, convID)
	if err != nil || !ok {
		return sel, ok, err
	}
	app.mu.Lock()
	consumed, inPlay := app.consumed[convID]
	app.mu.Unlock()
	if inPlay && !sel.AcceptedAt.IsZero() && sel.AcceptedAt.Equal(consumed) {
		return drepo.PendingSelection{}, false, nil
	}
	return sel, true, nil
}

// AgentOptions lists the session options of the room's agent, with the
// owner's picks as their current values — a stored pick the option no longer
// offers is not one it can call current.
func (app *ConversationApp) AgentOptions(ctx context.Context, convID string) ([]dservice.AgentOption, dservice.OptionsState, dservice.OptionsSource, error) {
	deps := app.depsSnapshot()
	info, err := deps.Convs.Info(ctx, convID)
	if err != nil {
		return nil, dservice.OptionsUnavailable, dservice.OptionsSourceNone, err
	}
	sideOpts, owned, err := deps.ProjectSide(ctx, &info)
	if err != nil {
		return nil, dservice.OptionsUnavailable, dservice.OptionsSourceNone, err
	}
	picks := info.AgentOptions
	if owned {
		picks = sideOpts
	}
	opts, state, source, err := app.optionReport(ctx, deps, info)
	if err != nil {
		return nil, state, source, err
	}
	if !info.Kind().QueriesAgentSessionOptions() {
		// A room that runs no agent has no options to report.
		return []dservice.AgentOption{}, dservice.OptionsReady, dservice.OptionsSourceNone, nil
	}
	for i, o := range opts {
		// A stored value this option does not offer is not a current one: the
		// session would refuse it, and the picker must not draw it as applied.
		if v, ok := picks.Value(o.ID); ok && o.Offers(v) {
			opts[i].Current = v
		}
	}
	// A stored pick whose id the offered list does not carry is deferred —
	// a stored intent, retried when the option materializes, never the
	// active choice. It shows as its own marked entry, named from the
	// stored catalog when that remembers the id.
	deferred := make([]dservice.AgentOption, 0)
	for _, pick := range picks {
		if slices.ContainsFunc(opts, func(o dservice.AgentOption) bool { return o.ID == pick.ID }) {
			continue
		}
		entry := dservice.AgentOption{ID: pick.ID, Name: pick.ID, Type: "select", Deferred: pick.Value}
		if deps.AgentCatalog != nil {
			if cat, err := deps.AgentCatalog.Catalog(ctx, info.AgentID); err == nil {
				if j := slices.IndexFunc(cat.Options, func(o dservice.AgentOption) bool { return o.ID == pick.ID }); j >= 0 {
					stored := cat.Options[j]
					entry.Name, entry.Description, entry.Category, entry.Type, entry.Choices =
						stored.Name, stored.Description, stored.Category, stored.Type, stored.Choices
				}
			}
		}
		deferred = append(deferred, entry)
	}
	// The agent's state stands as it answered. An empty live session is
	// OptionsEmpty, transient, and must never read as the permanent ready.
	out := append(opts, deferred...)
	if out == nil {
		out = []dservice.AgentOption{}
	}
	return out, state, source, nil
}

// optionReport reads the room's option catalog — the report the picker draws:
// the live session's when one runs, the agent's own defaults otherwise. It
// answers nil, nil when the room runs no agent, and 503 when a room that does
// cannot be asked: a caller must not treat "cannot tell" as "anything goes".
func (app *ConversationApp) optionReport(ctx context.Context, deps appjob.Deps, info drepo.ConversationInfo) ([]dservice.AgentOption, dservice.OptionsState, dservice.OptionsSource, error) {
	if !info.Kind().QueriesAgentSessionOptions() {
		return nil, dservice.OptionsReady, dservice.OptionsSourceNone, nil
	}
	if deps.AgentRuntime == nil || deps.Agents == nil {
		return nil, dservice.OptionsUnavailable, dservice.OptionsSourceNone, apperror.New(503, "agent options are unavailable", nil)
	}
	agent, err := deps.Agents.Load(ctx, info.AgentID)
	if err != nil {
		return nil, dservice.OptionsUnavailable, dservice.OptionsSourceNone, err
	}
	return deps.AgentRuntime.Options(ctx, agent, info.ID, info.ModelID)
}

// SetAgentOption validates the owner's pick against the agent's catalog,
// applies it to the room's live session, and records it only once the agent
// takes it. Two paths can refuse it and both must: a value the agent rejects
// would make every later turn re-apply it and fail, and a room with no live
// session — every room after a restart — has nothing to apply the pick to, so
// the catalog is the only thing standing between the store and a value the
// agent never took.
func (app *ConversationApp) SetAgentOption(ctx context.Context, convID, id, value string) (parked bool, err error) {
	owned, err := app.sideOwnsRuntime(ctx, convID)
	if err != nil {
		return false, err
	}
	if owned {
		return false, fusionOwnedRefusal()
	}
	deps := app.depsSnapshot()
	if value != "" {
		info, err := deps.Convs.Info(ctx, convID)
		if err != nil {
			return false, err
		}
		opts, _, _, err := app.optionReport(ctx, deps, info)
		if err != nil {
			return false, err
		}
		if opts != nil {
			i := slices.IndexFunc(opts, func(o dservice.AgentOption) bool { return o.ID == id })
			if i < 0 {
				// Not offered — storable only when some catalog knows the id
				// (a deferred pick retried on materialize). The stored
				// catalog is that memory; its read failure refuses the
				// write, and an id no catalog knows is refused outright.
				var stored drepo.AgentCatalog
				if deps.AgentCatalog != nil {
					if stored, err = deps.AgentCatalog.Catalog(ctx, info.AgentID); err != nil {
						return false, apperror.New(503, "the agent catalog could not be read", err)
					}
				}
				j := slices.IndexFunc(stored.Options, func(o dservice.AgentOption) bool { return o.ID == id })
				if j < 0 {
					return false, apperror.New(400, fmt.Sprintf("the agent offers no option %q", id), nil)
				}
				if !stored.Options[j].Offers(value) {
					return false, apperror.New(400, fmt.Sprintf("option %q does not offer %q", id, value), nil)
				}
			} else if !opts[i].Offers(value) {
				return false, apperror.New(400, fmt.Sprintf("option %q does not offer %q", id, value), nil)
			}
		}
		if app.running(convID) {
			// A turn fixes its runtime when it starts, so applying the pick to
			// the live session now would change a session under a running turn.
			// It waits for the next turn instead — no refusal, no half state.
			return true, app.parkSelection(ctx, convID, Annotation{}, drepo.PendingSelection{Options: map[string]string{id: value}})
		}
		if deps.AgentRuntime != nil {
			if err := deps.AgentRuntime.SetOption(ctx, convID, id, value); err != nil {
				return false, err
			}
		}
	}
	return app.Annotate(ctx, convID, Annotation{AgentOptions: valueobject.ConfigSelections{{ID: id, Value: value}}})
}

// AgentCommands lists the slash commands the room's agent offers: the live
// session's report, or the last report this conversation stored for the same
// agent while no live session has reported yet.
func (app *ConversationApp) AgentCommands(ctx context.Context, convID string) []dservice.AgentCommand {
	deps := app.depsSnapshot()
	if deps.AgentRuntime == nil {
		return []dservice.AgentCommand{}
	}
	info, err := deps.Convs.Info(ctx, convID)
	if err != nil {
		return []dservice.AgentCommand{}
	}
	if _, _, err := deps.ProjectSide(ctx, &info); err != nil || !info.Kind().MirrorsAgentCommands() {
		return []dservice.AgentCommand{}
	}
	return deps.AgentRuntime.Commands(ctx, convID, info.AgentID)
}

func fusionOwnedRefusal() error {
	return apperror.NewCoded(409, "fusion_owned", "This room runs the model and options its fusion sets. Change them in Settings → Fusions.", nil)
}

// sideOwnsRuntime reports whether the room's next turn runs a fusion's
// side. A missing room keeps its current error.
func (app *ConversationApp) sideOwnsRuntime(ctx context.Context, convID string) (bool, error) {
	deps := app.depsSnapshot()
	info, err := deps.Convs.Info(ctx, convID)
	if err != nil {
		return false, err
	}
	_, ok, err := deps.ProjectSide(ctx, &info)
	return ok, err
}
