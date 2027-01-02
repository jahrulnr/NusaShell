package job

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	repo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Compact folds the live tail into a checkpoint on demand — the manual
// counterpart to the budget-triggered path in send. It queues like a
// send (never preempts): folding while a turn is mid-flight would race
// the mutations the worker is writing.
type Compact struct {
	Base
	Deps Deps
	Ctx  context.Context
	// Idle marks the fold the server starts before a warm prompt cache
	// expires. It runs exactly like the owner's; the starter logs its
	// outcome.
	Idle bool
}

// Execute runs the checkpoint dialogue on the worker's goroutine.
func (j *Compact) Execute(execCtx context.Context) (err error) {
	defer j.finish(&err)
	ctx := j.Cancellable(execCtx, j.Ctx)
	d := j.Deps
	convID := j.ConvID()
	// The room is claimed while the fold runs, so a runtime pick taken now is
	// answered (it waits for the next turn) instead of queuing behind a job that
	// can take minutes. Nothing about the fold's own runtime changes.
	//
	// A fold is not a turn, so it does NOT apply a parked pick: the pick belongs
	// to the room's next turn, never to the model that writes the summary.
	if d.Turns != nil {
		d.Turns.BeginTurn(convID)
		defer d.Turns.EndTurn(convID)
	}
	err = func() error {
		if err := ctx.Err(); err != nil {
			return apperror.New(408, "compaction canceled", err)
		}
		if err := d.recoverStreams(ctx, convID); err != nil {
			return err
		}
		conv, err := d.Convs.Load(ctx, convID)
		if err != nil {
			return err // 404 — no room, nothing to fold
		}
		// The fold's Send carries the room's content: bind its id so the
		// local-models-only gate reads the room's project (runTurn binds
		// the same key for turns).
		ctx = dservice.WithConversationID(ctx, convID)
		keepTail := d.Config.CompactKeepTail
		if !conv.Runtime().HarnessOwnsContext() {
			return apperror.New(409, "agent conversations manage their own context", nil)
		}
		if !conv.CanManualCompact(keepTail) {
			return apperror.New(400, "nothing to compact",
				fmt.Errorf("conversation %s has no new foldable history (messages %d, keep-tail %d)", convID, len(conv.Messages()), keepTail))
		}
		driver, err := d.environment(ctx, conv)
		if err != nil {
			return err
		}
		prov, model, svc, err := d.resolveProvider(ctx, convID, conv, driver, "", "")
		if err != nil {
			return err
		}
		// The request also carries the room's own picks — effort, upstream pin,
		// cache lifetime — as its turns do: another upstream or effort would
		// miss the prefix the room's last turn cached.
		if err := d.applySelection(ctx, &model, conv, SendOptions{}); err != nil {
			return err
		}
		// The fold sends the room's whole call surface — the same list the
		// turn builds — so it binds the same per-room limits first: the
		// identical scope and allowlist bindings runTurn performs before
		// cutting the catalog. Without them a scoped room's fold would offer
		// a wider list than its own turn.
		var scopeErr error
		ctx, scopeErr = d.bindRoomPolicy(ctx, conv)
		if scopeErr != nil {
			return scopeErr
		}
		// The system prompt is never stored, so a loaded room carries none.
		// The fold sends the head the room's unconfined turns send, so the
		// summary is written with the room's standing context and the request
		// shares the turn's cached prefix. After a start that head may not be
		// kept yet, and it is built as the next turn would build it. A
		// confined room, and one that people other than the owner write in,
		// folds without it: what the owner's head says must not reach a
		// summary that a contact's turn reads, and the fold has no turn origin
		// or contact brief to render their prompt from.
		if d.Heads.restore(conv) || !dservice.ConfinedWorkspace(ctx) && !slices.ContainsFunc(conv.Messages(), func(m entity.Message) bool {
			return m.Chat().Set() && !m.Chat().Owner
		}) {
			headCtx := withDeferredTools(dservice.WithModelID(ctx, model.ID()), roomToolSchemas(ctx, conv, driver, d.SummaryTool, d.FusionHasCritic(ctx, conv)).deferred)
			if head, err := d.HeadPrompt(headCtx, conv, driver); err == nil {
				conv.SetSystemPrompt(head)
			} else if d.Log != nil {
				d.Log.Warn("the thread is compacted without its system prompt", "conversation", convID, "error", err)
			}
		}
		return d.compact(ctx, convID, conv, driver, prov, model.ApplyUnknownContextDefaults(), svc, keepTail, nil)
	}()
	return err
}

// Annotate changes a room's own metadata — title, project, pin — as a
// queued job, so it cannot race the metadata a running turn saves. A nil
// field keeps its value; an empty ProjectID takes the room out of its
// project.
type Annotate struct {
	Base
	Deps  Deps
	Ctx   context.Context
	Title *string
	// IfTitle, when set, makes the title change a compare-and-set: a room
	// whose title is no longer this (the owner renamed it) is refused
	// with 409.
	IfTitle   *string
	ProjectID *string
	// FromProjectID, when set, makes the project move a compare-and-set:
	// a room no longer in that project ("" = none) is refused with 409.
	FromProjectID *string
	Pinned        *bool
	MemoryOff     *bool
	// Label sets the room's @handle ("" clears); it must be free.
	Label *string
	// Routing overrides where replies go; ResetRouting returns the room
	// to the server default.
	Routing      *valueobject.Routing
	ResetRouting bool
	// AgentOptions set the bound agent's session options in order, after
	// any Runtime change; an empty value returns one to the agent's default.
	AgentOptions valueobject.ConfigSelections
	// Runtime rebinds the room without running a turn — what the model
	// picker does.
	Runtime *RuntimeBinding
	// BindingOf names a room whose whole binding this one takes, as a
	// compare-and-set: a room that has a binding, or a pick waiting for its
	// next turn, is refused with 409.
	BindingOf string
	// Effort and Upstream are the picker's reasoning effort and aggregator
	// pin for the room; "default" and "" return them to the model's and the
	// provider's own.
	Effort   *enum.Effort
	Upstream *string
	// Persona switches the room's persona; the caller already checked that
	// it exists.
	Persona *string
	// Fusion makes the room the lead of a fusion ("" = none); the caller
	// already checked that it exists and set Runtime to its lead.
	Fusion *string
	// AutoContinue is the room's pick for resuming an interrupted turn;
	// inherit follows the server default.
	AutoContinue *enum.AutoContinue
}

// RuntimeBinding is the picker's selection applied to a room on its own,
// without a turn. The value object refuses an empty, partial, or mixed
// target, so a caller cannot assemble one by filling fields.
type RuntimeBinding = valueobject.RuntimeBinding

// BindRuntime applies a binding the constructors already made whole. The
// kind says which existence check and which room method run. It is the
// one applier: a parked pick is validated through it when it arrives and
// applied through it when a turn starts.
func BindRuntime(ctx context.Context, d Deps, conv *aggregate.Conversation, b RuntimeBinding) error {
	if b.IsZero() {
		return apperror.New(400, "a runtime binding needs an agentId, or a providerId and modelId", nil)
	}
	if id := b.Combo(); id != "" {
		if d.Combos == nil {
			return apperror.New(503, "model combos unavailable", nil)
		}
		if _, _, err := d.Combos.Usable(ctx, id, d.ComboPlace(ctx, conv.Environment(), conv.Marks(), conv.ProjectID())); err != nil {
			return err
		}
		if err := conv.SetCombo(id); err != nil {
			return RoomMoveError(err, "invalid model combo")
		}
		return nil
	}
	if err := bindOne(ctx, d, conv, b); err != nil {
		return err
	}
	// A model picked for the room takes it off its combo.
	return conv.SetCombo("")
}

// bindOne puts a room on one model, agent, or media model.
func bindOne(ctx context.Context, d Deps, conv *aggregate.Conversation, b RuntimeBinding) error {
	switch b.Kind() {
	case enum.RuntimeAgent:
		if d.Agents == nil {
			return apperror.New(503, "agents unavailable", nil)
		}
		if _, err := d.Agents.Load(ctx, b.AgentID()); err != nil {
			if apperror.As(err).StatusCode() == apperror.StatusNotFound {
				return apperror.New(400, "unknown agent", err)
			}
			return err
		}
		if err := conv.BindAgent(b.AgentID()); err != nil {
			return RoomMoveError(err, "invalid agent")
		}
		if b.AgentModel() != "" {
			// The id passes through verbatim — a bracketed id is a split or
			// member id the runtime resolves (#285 design B); no picks are
			// written to the room from it.
			conv.SetModelID(strings.TrimSpace(b.AgentModel()))
		}
		return nil
	case enum.RuntimeHarness:
		if conv.Studio() != "" {
			return apperror.New(400, "a studio room cannot switch to a provider chat route", nil)
		}
		if d.Providers == nil {
			return apperror.New(503, "providers unavailable", nil)
		}
		prov, err := d.Providers.Load(ctx, b.ProviderID())
		if err != nil {
			if apperror.As(err).StatusCode() == apperror.StatusNotFound {
				return apperror.New(400, "unknown provider", err)
			}
			return err
		}
		if _, ok := prov.Model(b.ModelID()); !ok {
			return apperror.New(400, "unknown model",
				fmt.Errorf("provider %s catalog has no model %s", b.ProviderID(), b.ModelID()))
		}
		conv.UnbindAgent()
		conv.SetProviderID(b.ProviderID())
		conv.SetModelID(b.ModelID())
		return nil
	case enum.RuntimeStudio:
		if d.Providers == nil {
			return apperror.New(503, "providers unavailable", nil)
		}
		if conv.Environment() != enum.EnvironmentLocal {
			return apperror.New(400, "studio rooms run only in the local environment", nil)
		}
		if conv.Studio() == "" {
			if err := conv.SetStudio(b.Studio()); err != nil {
				return apperror.New(400, "invalid studio binding", err)
			}
		} else if conv.Studio() != b.Studio() {
			return apperror.New(400, fmt.Sprintf("this studio room makes %s, not %s", conv.Studio(), b.Studio()), nil)
		}
		prov, err := d.Providers.Load(ctx, b.ProviderID())
		if err != nil {
			if apperror.As(err).StatusCode() == apperror.StatusNotFound {
				return apperror.New(400, "unknown provider", err)
			}
			return err
		}
		model, ok := prov.Model(b.ModelID())
		if !ok {
			return apperror.New(400, "unknown model",
				fmt.Errorf("provider %s catalog has no model %s", b.ProviderID(), b.ModelID()))
		}
		if !model.ServesType(b.Studio()) {
			return apperror.New(400, fmt.Sprintf("the studio binding names %s, which is not a %s model", b.ModelID(), b.Studio()), nil)
		}
		if err := seedStudioOptions(conv, b.ProviderID(), b.ModelID(), model, false); err != nil {
			return err
		}
		conv.SetProviderID(b.ProviderID())
		conv.SetModelID(b.ModelID())
		return nil
	}
	return apperror.New(500, "unknown runtime", fmt.Errorf("%s", b.Kind()))
}

// Execute applies the changes on the worker's goroutine.
func (j *Annotate) Execute(execCtx context.Context) (err error) {
	defer j.finish(&err)
	ctx := j.Cancellable(execCtx, j.Ctx)
	d := j.Deps
	err = func() error {
		if err := ctx.Err(); err != nil {
			return apperror.New(408, "update canceled", err)
		}
		conv, err := d.Convs.Load(ctx, j.ConvID())
		if err != nil {
			return err
		}
		if j.Title != nil {
			if j.IfTitle != nil && conv.Title() != *j.IfTitle {
				return apperror.New(409, "the thread was renamed meanwhile", nil)
			}
			conv.SetTitle(*j.Title)
		}
		if j.ProjectID != nil {
			if j.FromProjectID != nil && conv.ProjectID() != *j.FromProjectID {
				return apperror.New(409, "the thread moved to another project", nil)
			}
			if *j.ProjectID != "" {
				if d.Projects == nil {
					return apperror.New(503, "projects unavailable", nil)
				}
				if _, err := d.Projects.Get(ctx, *j.ProjectID); err != nil {
					if apperror.As(err).StatusCode() == apperror.StatusNotFound {
						return apperror.New(400, "unknown project", err)
					}
					return err
				}
			}
			if err := conv.SetProject(*j.ProjectID); err != nil {
				return RoomMoveError(err, "invalid project")
			}
		}
		if j.Pinned != nil {
			conv.SetPinned(*j.Pinned)
		}
		if j.MemoryOff != nil {
			conv.SetMemoryOff(*j.MemoryOff)
		}
		if j.AutoContinue != nil {
			if err := conv.SetAutoContinue(*j.AutoContinue); err != nil {
				return apperror.New(400, "invalid autoContinue", err)
			}
		}
		if j.Label != nil {
			label, err := d.checkLabel(ctx, conv.ID(), *j.Label)
			if err != nil {
				return err
			}
			if err := conv.SetLabel(label); err != nil {
				return apperror.New(400, "invalid label", err)
			}
		}
		switch {
		case j.ResetRouting:
			conv.SetRouting(nil)
		case j.Routing != nil:
			conv.SetRouting(j.Routing)
		}
		if j.Runtime != nil {
			if err := BindRuntime(ctx, d, conv, *j.Runtime); err != nil {
				return err
			}
		}
		if j.BindingOf != "" {
			if waiting, ok, err := d.Convs.PendingSelection(ctx, conv.ID()); err != nil {
				return err
			} else if ok && (waiting.Binding != nil || waiting.Fusion != nil) {
				return apperror.New(409, aggregate.ErrRoomBound.Error(), aggregate.ErrRoomBound)
			}
			src, err := d.Convs.Load(ctx, j.BindingOf)
			if err != nil {
				return err
			}
			if err := conv.AdoptBinding(*src); errors.Is(err, aggregate.ErrRoomBound) {
				return apperror.New(409, err.Error(), err)
			} else if err != nil {
				return RoomMoveError(err, "invalid binding")
			}
		}
		if err := ComboPickRefusal(conv.ComboID(), j.Effort, j.Upstream, len(j.AgentOptions)); err != nil {
			return err
		}
		// Options after the rebind: binding another agent clears the old
		// one's picks, and these belong to the agent the room now runs.
		for _, o := range j.AgentOptions {
			if err := conv.SetAgentOption(o.ID, o.Value); err != nil {
				return apperror.New(400, err.Error(), err)
			}
		}
		// Effort and upstream are picks of a provider call, judged on the runtime
		// this PATCH leaves the room on: after its own rebind, so a switch to a
		// provider keeps them, and a switch to an agent refuses them. The refusal
		// comes before anything is saved, so a refused PATCH changes nothing.
		if err := AgentPickRefusal(conv.Runtime(), j.Effort, j.Upstream); err != nil {
			return err
		}
		if j.Effort != nil {
			conv.SetEffort(*j.Effort)
		}
		if j.Upstream != nil {
			conv.SetUpstream(strings.TrimSpace(*j.Upstream))
		}
		if j.Persona != nil {
			if err := conv.SetPersona(*j.Persona); err != nil {
				return apperror.New(400, "invalid persona", err)
			}
		}
		fusionBefore, fusionAfter := "", ""
		if j.Fusion != nil {
			fusionBefore = conv.FusionID()
			if err := conv.SetFusion(*j.Fusion); err != nil {
				return RoomMoveError(err, "invalid fusion")
			}
			fusionAfter = conv.FusionID()
		}
		// The explicit pick just became the room's value NOW — any parked
		// older generation of the same fields is superseded by it, and only
		// those fields drop without notice. Everything else stays parked:
		// its notice at the next turn is the one channel it has.
		cover := repo.Covered{
			Runtime:  j.Runtime != nil,
			Effort:   j.Effort != nil,
			Upstream: j.Upstream != nil,
			Persona:  j.Persona != nil,
			Fusion:   j.Fusion != nil,
			Options:  optionKeys(j.AgentOptions),
		}
		// A write that supersedes a parked pick is refused before it saves when
		// that pick cannot be read: the save would land, and the unreadable
		// generation would survive it unseen.
		if cover.Runtime || cover.Effort || cover.Upstream || cover.Persona || cover.Fusion || len(cover.Options) > 0 {
			if _, _, err := d.Convs.PendingSelection(ctx, conv.ID()); err != nil {
				return apperror.New(500, "the room's waiting pick cannot be read, so nothing was saved", err)
			}
		}
		retainedBefore := retainedSidesSnapshot(conv)
		if err := DetachSidesForFusionChange(ctx, d, conv, fusionBefore, fusionAfter); err != nil {
			return apperror.New(500, "the fusion changed but its old side could not be detached", err)
		}
		if err := d.Convs.Save(ctx, conv); err != nil {
			if !retainedSidesEqual(conv, retainedBefore) {
				return apperror.New(500, "the fusion changed and the old side detached, but the thread state could not be saved", err)
			}
			return err
		}
		if err := d.Convs.SupersedePendingSelection(ctx, conv.ID(), cover); err != nil {
			// The pick IS the room's value now — the save above landed —
			// but the parked generation survives to fold over it at the
			// next turn. The error must name that consequence: nothing
			// about this failure reads as "the pick did not apply".
			return apperror.New(500, "the pick was applied but the parked generation could not be cleared", err)
		}
		return nil
	}()
	return err
}

// optionKeys names the session-option keys the picks carry.
func optionKeys(opts valueobject.ConfigSelections) []string {
	var keys []string
	for _, o := range opts {
		keys = append(keys, o.ID)
	}
	return keys
}
