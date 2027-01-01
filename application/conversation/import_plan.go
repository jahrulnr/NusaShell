package appconversation

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"math/rand/v2"
	"slices"
	"strings"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ImportFallback reports one reference the plan could not keep: Field
// names the document field (projectId, agentId, providerId, modelId),
// From is the exported value, To the effective one — "" where the plan
// leaves the field unbound. Fallbacks are ordered projectId, agentId,
// providerId, modelId.
type ImportFallback struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// importPlan is the read-only decision an import preview shows and a
// confirm applies: the document with its effective names and bindings,
// the room it would replace when one exists, the naming decision, and
// every reference that could not be kept. Nothing here mutates the
// store or the caller's document.
type importPlan struct {
	Document ImportDocument
	Existing *drepo.ConversationInfo
	// Sides are the lead's attached side rooms found in the same List —
	// a side room's lead id lives in its marks, and the lead's side ids
	// are application-decorated, never stored, so the only way to know
	// them is to scan for rooms that work for this lead. One live room
	// per role is the contract; several of one role is a corrupt store,
	// not a plan.
	Sides []drepo.ConversationInfo
	// Protected marks an existing room the store itself refuses to
	// replace — resident, watch, review, or sidekick.
	Protected bool
	// WorkspaceAdjusted reports the exported workspace path was not
	// carried: the room keeps this install's workspace selection.
	WorkspaceAdjusted bool
	// EnvironmentFallback reports the exported environment had no driver
	// on this install and the room lands on the aggregate default.
	EnvironmentFallback bool
	// StudioOptionsReset reports the studio binding moved to the
	// configured same-kind default, so generation options belong to the
	// new model — the binding-change reset seedStudioOptions applies.
	StudioOptionsReset bool
	// StudioCleared reports no suitable same-kind studio default exists;
	// the room imports as an unbound harness with its transcript only.
	StudioCleared bool
	Rename        valueobject.RoomRename
	Fallbacks     []ImportFallback
}

// planImport decides what importing doc would do, without doing it. It is
// the one phase preview and confirm share: names resolve through the
// same RoomRename rule storage restore uses, a missing project clears to
// unassigned, and a missing runtime binding falls back to the configured
// threads role only when the target catalog really has it — otherwise
// the room lands unbound rather than guessing at another binding.
func (app *ConversationApp) planImport(ctx context.Context, doc ImportDocument) (importPlan, error) {
	app.refreshConfig()
	return app.planImportDeps(ctx, app.depsSnapshot(), doc)
}

// planImportDeps is planImport under one caller-held deps snapshot, so a
// preview and its confirm read every repository through the same view.
func (app *ConversationApp) planImportDeps(ctx context.Context, deps appjob.Deps, doc ImportDocument) (importPlan, error) {
	plan := importPlan{Document: doc}

	infos, err := deps.Convs.List(ctx)
	if err != nil {
		return importPlan{}, err
	}
	current := make([]valueobject.RoomName, 0, len(infos))
	byID := make(map[string]drepo.ConversationInfo, len(infos))
	for _, info := range infos {
		current = append(current, valueobject.RoomName{ID: info.ID, Label: info.Label, Title: info.Title})
		byID[info.ID] = info
		if info.ID == doc.ID {
			continue
		}
		// A side room's own record names its lead through its marks;
		// the lead's side ids are decorated, never stored, so the link
		// is only visible from this side. One room per role may claim
		// the lead; a second of the same role is a corrupt store.
		if info.WorksFor(doc.ID) {
			role := info.Role()
			for _, side := range plan.Sides {
				if side.Role() == role {
					return importPlan{}, apperror.NewCoded(409, "conversation_import_busy",
						"several rooms claim "+doc.ID+" as their "+role.String()+" lead", nil)
				}
			}
			plan.Sides = append(plan.Sides, info)
		}
	}

	var existing *drepo.ConversationInfo
	sameNames := false
	if info, ok := byID[doc.ID]; ok {
		cp := info
		existing = &cp
		sameNames = valueobject.NormalizeLabel(doc.Label) == valueobject.NormalizeLabel(info.Label) &&
			strings.TrimSpace(doc.Title) == strings.TrimSpace(info.Title)
		// The same kinds the storage seam refuses to replace: rooms carrying
		// a live role — resident, watch, sidekick, sandboxed — belong to
		// that role and an import must not orphan them.
		plan.Protected = info.Marks.ImportProtected()
	}
	plan.Existing = existing

	// A same-ID room whose incoming names match keeps them verbatim —
	// the overwrite path. Anything else is placed as a new room so a
	// label or title a third room holds can never be introduced by the
	// overwrite, and so a new id's collisions resolve normally.
	resolverCurrent := current
	if !sameNames {
		filtered := make([]valueobject.RoomName, 0, len(current))
		for _, c := range current {
			if c.ID != doc.ID {
				filtered = append(filtered, c)
			}
		}
		resolverCurrent = filtered
	}
	intn := importNameIntn(doc.ID)
	rn := valueobject.ResolveRoomNames(resolverCurrent,
		[]valueobject.RoomName{{ID: doc.ID, Label: doc.Label, Title: doc.Title}}, intn)[0]

	// Per field, an incoming name identical to the stored one is not
	// re-decided: a pre-existing duplicate another room shares is not a
	// new conflict the import introduced.
	if existing != nil {
		if valueobject.NormalizeLabel(doc.Label) == valueobject.NormalizeLabel(existing.Label) {
			rn.Label = valueobject.NormalizeLabel(doc.Label)
			rn.LabelChanged = false
		}
		if strings.TrimSpace(doc.Title) == strings.TrimSpace(existing.Title) {
			rn.Title = doc.Title
			rn.TitleChanged = false
		}
	}

	// Blank labels mint only for a room the store does not already know —
	// the creation rule, PickLabel over the same normalized taken set,
	// seeded so an unchanged store yields the same handle every call. An
	// existing room's cleared handle stays cleared.
	if valueobject.NormalizeLabel(rn.Label) == "" {
		if existing == nil {
			used := make(map[string]bool, len(resolverCurrent))
			for _, c := range resolverCurrent {
				if l := valueobject.NormalizeLabel(c.Label); l != "" {
					used[l] = true
				}
			}
			rn.Label = valueobject.PickLabel(used, intn)
			rn.LabelChanged = true
		} else {
			rn.Label = ""
			rn.LabelChanged = false
		}
	} else {
		rn.Label = valueobject.NormalizeLabel(rn.Label)
	}
	// Side order is the role order, so the state hash and every reader
	// see the same list.
	slices.SortFunc(plan.Sides, func(a, b drepo.ConversationInfo) int {
		return slices.Index(enum.SideRoles(), a.Role()) - slices.Index(enum.SideRoles(), b.Role())
	})
	plan.Rename = rn
	plan.Document.Label = rn.Label
	plan.Document.Title = rn.Title

	app.planImportEnvironment(deps, &plan)
	if err := app.planImportProject(ctx, deps, &plan); err != nil {
		return importPlan{}, err
	}
	if err := app.planImportBinding(ctx, deps, &plan); err != nil {
		return importPlan{}, err
	}
	return plan, nil
}

// planImportEnvironment decides the room's execution binding without
// ever resolving the source install's paths. An existing room keeps the
// workspace, environment, and target this install already selected for
// it whenever it holds a workspace or an SSH binding — a targetless SSH
// room is still this install's unbound record, not the export's to
// overwrite. Every other outcome leaves the workspace empty so the
// matched project or the environment driver's own default applies — an
// exported absolute path is never persisted as a capability. An exported
// SSH or container binding survives verbatim, target included or empty: the
// room keeps it and refuses execution until a target that exists here is
// bound, rather than run on this computer instead. Any other non-default environment survives only when
// this install registers its driver; an unavailable one falls back to
// the aggregate default, reported through EnvironmentFallback. Only the
// driver registry is consulted — no driver is ever initiated.
func (app *ConversationApp) planImportEnvironment(deps appjob.Deps, plan *importPlan) {
	doc := &plan.Document
	srcWorkspace := doc.Workspace
	if existing := plan.Existing; existing != nil && (existing.Workspace != "" || existing.Environment.HasTarget()) {
		doc.Workspace = existing.Workspace
		doc.Environment = existing.Environment
		doc.EnvironmentTargetID = existing.EnvironmentTargetID
	} else {
		doc.Workspace = ""
		if !doc.Environment.HasTarget() && doc.Environment != aggregate.DefaultEnvironment {
			driver, ok := deps.Environments[doc.Environment]
			if !ok || driver == nil {
				doc.Environment = aggregate.DefaultEnvironment
				doc.EnvironmentTargetID = ""
				plan.EnvironmentFallback = true
			}
		}
	}
	if srcWorkspace != "" && srcWorkspace != doc.Workspace {
		plan.WorkspaceAdjusted = true
	}
}

// planImportStudio resolves a studio room's media binding. A pair that
// names a real model serving the room's kind is kept verbatim — kind,
// options, and call-owned params exactly as exported. Anything else —
// missing provider, missing model, or a model that does not serve the
// kind — tries the configured same-kind role, and only a concrete
// provider+model pair whose catalog entry really serves the kind: the
// binding-change rule then resets options to that model's saved
// defaults while the call-owned params stay, and threads, agent, and
// fusion are never consulted. With no valid same-kind pair the
// transcript still imports, as an unbound harness — never a dangling
// studio binding.
func (app *ConversationApp) planImportStudio(ctx context.Context, deps appjob.Deps, plan *importPlan) error {
	doc := &plan.Document
	kind := doc.Studio
	src := *doc

	if _, ok, err := app.studioCatalogModel(ctx, deps, doc.ProviderID, doc.ModelID, kind); err != nil {
		return err
	} else if ok {
		return nil
	}

	role := studioMediaRole(deps.Models, kind)
	if role.Assigned() && role.Agent == "" && role.Fusion == "" && role.Provider != "" && role.Model != "" {
		if m, ok, err := app.studioCatalogModel(ctx, deps, role.Provider, role.Model, kind); err != nil {
			return err
		} else if ok {
			plan.Fallbacks = append(plan.Fallbacks,
				ImportFallback{Field: "providerId", From: src.ProviderID, To: role.Provider},
				ImportFallback{Field: "modelId", From: src.ModelID, To: role.Model})
			doc.ProviderID, doc.ModelID = role.Provider, role.Model
			doc.StudioOptions = m.MediaOptions()
			plan.StudioOptionsReset = true
			return nil
		}
	}

	plan.Fallbacks = append(plan.Fallbacks,
		ImportFallback{Field: "providerId", From: src.ProviderID},
		ImportFallback{Field: "modelId", From: src.ModelID},
		ImportFallback{Field: "runtime", From: enum.RuntimeStudio.String(), To: enum.RuntimeHarness.String()})
	doc.Runtime = enum.RuntimeHarness
	doc.ProviderID, doc.ModelID = "", ""
	doc.Studio = ""
	doc.StudioOptions = valueobject.MediaOptions{}
	doc.StudioParams = valueobject.StudioParams{}
	plan.StudioCleared = true
	return nil
}

// studioCatalogModel answers the catalog model a studio binding names,
// requiring it to serve the room's media kind — the same check the
// studio executor applies before a generation, read through the
// provider port's non-secret Inspect. A missing provider, missing
// model, wrong declared type, or absent catalog all read as not-ok;
// only a catalog read failure is an error. No generation is initiated.
func (app *ConversationApp) studioCatalogModel(ctx context.Context, deps appjob.Deps, providerID, modelID string, kind enum.ModelType) (entity.Model, bool, error) {
	if deps.Providers == nil {
		return entity.Model{}, false, nil
	}
	snap, err := deps.Providers.Inspect(ctx, providerID)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return entity.Model{}, false, nil
		}
		return entity.Model{}, false, err
	}
	if snap.Provider == nil {
		return entity.Model{}, false, nil
	}
	m, ok := snap.Provider.Model(modelID)
	if !ok || !m.ServesType(kind) {
		return entity.Model{}, false, nil
	}
	return m, true, nil
}

// studioMediaRole is the configured role a studio kind falls back to:
// image, video, speech, and music each own one slot in the models config.
func studioMediaRole(models config.ModelsConfig, kind enum.ModelType) config.ModelRole {
	switch kind {
	case enum.ModelTypeImage:
		return models.Image
	case enum.ModelTypeVideo:
		return models.Video
	case enum.ModelTypeSpeech:
		return models.Speech
	case enum.ModelTypeMusic:
		return models.Music
	}
	return config.ModelRole{}
}

// planImportProject clears a project reference the room cannot keep: the
// target install does not have it, or the room lands on another machine,
// where a project's folders mean nothing. There is no default project to
// fall back to, so the room lands unassigned and the loss is reported.
// Only a stable not-found clears on the install's side; any other read
// failure is the caller's problem, propagated. The environment is already
// decided when this runs, so the remote-machine rule reads the plan's own
// answer, not the document's exported one.
func (app *ConversationApp) planImportProject(ctx context.Context, deps appjob.Deps, plan *importPlan) error {
	doc := &plan.Document
	if doc.ProjectID == "" {
		return nil
	}
	if !doc.Environment.InProject() {
		plan.Fallbacks = append(plan.Fallbacks, ImportFallback{Field: "projectId", From: doc.ProjectID})
		doc.ProjectID = ""
		return nil
	}
	if deps.Projects == nil {
		return nil
	}
	if _, err := deps.Projects.Get(ctx, doc.ProjectID); err != nil {
		if apperror.As(err).StatusCode() != apperror.StatusNotFound {
			return err
		}
		plan.Fallbacks = append(plan.Fallbacks, ImportFallback{Field: "projectId", From: doc.ProjectID})
		doc.ProjectID = ""
	}
	return nil
}

// planImportBinding keeps a still-present binding verbatim — an agent's
// model id is its own hint, never checked remotely — and resolves a
// missing one against the configured threads role, but only when the
// target catalog really holds the fallback. A fusion role, a stale
// assignment, or no assignment at all leaves the room unbound: the plan
// never guesses another agent, provider, or model. Studio rooms are
// untouched this chapter.
func (app *ConversationApp) planImportBinding(ctx context.Context, deps appjob.Deps, plan *importPlan) error {
	doc := &plan.Document
	if doc.Runtime == enum.RuntimeStudio {
		return app.planImportStudio(ctx, deps, plan)
	}
	info := drepo.ConversationInfo{
		Runtime:    doc.Runtime,
		AgentID:    doc.AgentID,
		ProviderID: doc.ProviderID,
		ModelID:    doc.ModelID,
	}
	snap, err := appjob.LoadBindingSnapshot(ctx, deps.Providers, deps.Agents)
	if err != nil {
		return err
	}

	var missingAgent, missingProvider, missingModel bool
	switch kind := info.Kind(); {
	case kind.MirrorsAgentCommands():
		missingAgent = snap.Status(info) == enum.BindingMissingAgent
	case doc.ProviderID != "" && doc.ModelID == "" && deps.Providers != nil:
		// A provider string alone still names a reference: the pair
		// status cannot see it, so the catalog is asked directly. No
		// source model is invented for it.
		if _, err := deps.Providers.Inspect(ctx, doc.ProviderID); err != nil {
			if apperror.As(err).StatusCode() != apperror.StatusNotFound {
				return err
			}
			missingProvider = true
		}
	case doc.ProviderID != "" && doc.ModelID != "":
		switch snap.Status(info) {
		case enum.BindingMissingProvider:
			missingProvider = true
		case enum.BindingMissingModel:
			missingModel = true
		}
	}
	if !missingAgent && !missingProvider && !missingModel {
		return nil
	}

	role := deps.Models.Threads
	var fbAgent, fbProvider, fbModel string
	switch {
	case role.Fusion != "":
		// A fusion is room orchestration, not a portable binding.
	case role.Agent != "":
		probe := drepo.ConversationInfo{Runtime: enum.RuntimeAgent, AgentID: role.Agent}
		if snap.Status(probe) == enum.BindingOK {
			fbAgent, fbModel = role.Agent, role.Model
		}
	case role.Provider != "" && role.Model != "":
		probe := drepo.ConversationInfo{Runtime: enum.RuntimeHarness, ProviderID: role.Provider, ModelID: role.Model}
		if snap.Status(probe) == enum.BindingOK {
			fbProvider, fbModel = role.Provider, role.Model
		}
	}

	src := *doc
	switch {
	case fbAgent != "":
		doc.Runtime = enum.RuntimeAgent
		doc.AgentID = fbAgent
		doc.ProviderID = ""
		doc.ModelID = fbModel
	case fbProvider != "":
		doc.Runtime = enum.RuntimeHarness
		doc.AgentID = ""
		doc.ProviderID = fbProvider
		doc.ModelID = fbModel
	default:
		doc.Runtime = enum.RuntimeHarness
		doc.AgentID = ""
		doc.ProviderID = ""
		doc.ModelID = ""
	}

	// Reports name the missing sources and anything the swap cleared;
	// a binding the fallback gained where nothing was missing stays in
	// Document for the caller to show.
	if missingAgent || (src.Runtime.MirrorsAgentCommands() && doc.AgentID != src.AgentID) {
		plan.Fallbacks = append(plan.Fallbacks, ImportFallback{Field: "agentId", From: src.AgentID, To: doc.AgentID})
	}
	if missingProvider || (src.ProviderID != "" && doc.ProviderID != src.ProviderID) {
		plan.Fallbacks = append(plan.Fallbacks, ImportFallback{Field: "providerId", From: src.ProviderID, To: doc.ProviderID})
	}
	if (missingProvider && src.ModelID != "") || missingModel || (src.ModelID != "" && doc.ModelID != src.ModelID) {
		plan.Fallbacks = append(plan.Fallbacks, ImportFallback{Field: "modelId", From: src.ModelID, To: doc.ModelID})
	}
	return nil
}

// importNameIntn is the planner's deterministic PickLabel source: the
// same document id and the same taken set always mint the same handle,
// so a preview and its confirm cannot disagree about the name.
func importNameIntn(seed string) func(int) int {
	sum := sha256.Sum256([]byte(seed))
	rng := rand.New(rand.NewPCG(binary.BigEndian.Uint64(sum[:8]), binary.BigEndian.Uint64(sum[8:16])))
	return rng.IntN
}
