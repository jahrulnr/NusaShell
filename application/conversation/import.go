package appconversation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ImportHistoryFingerprint describes logical equality of two message
// histories in the *exported* projection — the transport supplies a hash
// of the ordered message DTOs so derived fields, internal pins, and
// harmless offsets cannot make identical content look different. The app
// never compares stored bytes or private state through it.
type ImportHistoryFingerprint func([]entity.Message) (string, error)

// ImportRename reports one name the plan settled: Field is "label" or
// "title", From the value the document carried, To the effective one.
type ImportRename struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// ImportPreview is what PreviewImport answers and what Import's
// expectedState binds: the effective room the document would become,
// whether it replaces an existing one, and the opaque State digest a
// confirm must echo back. ExportedAt is response metadata only — it
// takes no part in the no-op or state decisions.
type ImportPreview struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Label      string `json:"label"`
	ProjectID  string `json:"projectId"`
	AgentID    string `json:"agentId"`
	ProviderID string `json:"providerId"`
	ModelID    string `json:"modelId"`
	Runtime    string `json:"runtime"`
	// Studio is the media kind, present only when the effective runtime
	// is studio — the kind the room will generate.
	Studio        string `json:"studio,omitempty"`
	MessageCount  int    `json:"messageCount"`
	Existing      bool   `json:"existing"`
	WillOverwrite bool   `json:"willOverwrite"`
	NoOp          bool   `json:"noOp"`
	// Busy is advisory only: the room looked in-flight at preview time.
	// It never gates — the confirm's reservation is the authority.
	Busy       bool             `json:"busy,omitempty"`
	Renames    []ImportRename   `json:"renames"`
	Fallbacks  []ImportFallback `json:"fallbacks"`
	Warnings   []string         `json:"warnings"`
	ExportedAt time.Time        `json:"exportedAt"`
	State      string           `json:"state"`
	// MissingUploads is reserved for the upload reconciliation chapter;
	// it stays zero until then.
	MissingUploads int `json:"missingUploads"`
}

// ImportResult is the confirm's answer: the preview the applied plan
// produced, plus whether the call actually replaced stored content.
type ImportResult struct {
	ImportPreview
	Overwritten bool `json:"overwritten"`
}

// validateImportDocument re-asserts the document-level rules the decoder
// owns, for callers that built a document without it. A studio room must
// carry a complete media binding — kind plus both catalog ids — and no
// agent id; every other runtime carries no studio fields at all.
func validateImportDocument(doc ImportDocument) error {
	if err := valueobject.ValidID(doc.ID); err != nil {
		return apperror.New(400, "invalid id", fmt.Errorf("id %q: %w", doc.ID, err))
	}
	if doc.ExportedAt.IsZero() || doc.CreatedAt.IsZero() || doc.UpdatedAt.IsZero() {
		return apperror.New(400, "invalid timestamps",
			errors.New("exportedAt, createdAt and updatedAt are required"))
	}
	if _, ok := enum.ParseEnvironment(doc.Environment.String()); !ok {
		return apperror.New(400, "invalid environment",
			fmt.Errorf("environment %q", doc.Environment))
	}
	// The environment/target pair obeys the aggregate's one binding rule —
	// a scratch room runs the same setter the store hydration uses, so an
	// import can never carry a pair a live room could not hold.
	scratch, err := aggregate.NewConversation("")
	if err != nil {
		return apperror.New(500, "validate environment binding", err)
	}
	if err := scratch.SetEnvironment(doc.Environment, doc.EnvironmentTargetID); err != nil {
		return apperror.New(400, "invalid environment binding", err)
	}
	switch doc.Runtime {
	case enum.RuntimeHarness:
		if doc.AgentID != "" { // binding-constructor
			return apperror.New(400, "invalid binding",
				fmt.Errorf("agentId %q is not allowed on a harness room", doc.AgentID))
		}
	case enum.RuntimeAgent:
		if doc.AgentID == "" { // binding-constructor
			return apperror.New(400, "invalid binding",
				errors.New("agentId is required on an agent room"))
		}
	case enum.RuntimeStudio:
		if doc.AgentID != "" { // binding-constructor
			return apperror.New(400, "invalid binding",
				fmt.Errorf("agentId %q is not allowed on a studio room", doc.AgentID))
		}
		// The shared constructor owns the studio binding rule: a known
		// media kind and both catalog ids.
		if _, err := valueobject.NewStudioBinding(doc.ProviderID, doc.ModelID, doc.Studio); err != nil {
			return apperror.New(400, "invalid binding", err)
		}
		// A studio room only runs locally; a foreign environment would
		// import a room that can never serve a turn.
		if doc.Environment != enum.EnvironmentLocal {
			return apperror.New(400, "invalid environment",
				fmt.Errorf("environment %q is not allowed on a studio room", doc.Environment))
		}
	default:
		return apperror.New(400, "invalid runtime",
			fmt.Errorf("runtime %q", doc.Runtime))
	}
	if doc.Runtime != enum.RuntimeStudio {
		if doc.Studio != "" {
			return apperror.New(400, "invalid binding",
				fmt.Errorf("studio %q is not allowed on a %s room", doc.Studio, doc.Runtime))
		}
		if !doc.StudioOptions.IsZero() || !doc.StudioParams.IsZero() {
			return apperror.New(400, "invalid binding",
				errors.New("studio options and params require runtime \"studio\""))
		}
	}
	return nil
}

// importStaleError is the app-side twin of the repository seam's coded
// refusal: the store state the preview described is gone.
func importStaleError(id string) error {
	return apperror.NewCoded(409, "conversation_import_stale",
		"conversation "+id+" changed since it was previewed; preview the import again", nil)
}

// importProtectedError mirrors the storage seam's refusal for rooms that
// belong to a live role.
func importProtectedError(id string) error {
	return apperror.NewCoded(409, "conversation_import_protected",
		"conversation "+id+" is reserved for a live worker role and cannot be imported over", nil)
}

// importComputation is one planning pass plus the reads the preview
// shows and the confirm verifies: effective document, stored version,
// history fingerprints, the no-op verdict, and the opaque state digest.
type importComputation struct {
	plan             importPlan
	version          *drepo.RoomImportVersion
	existingFP       string
	docFP            string
	noop             bool
	state            string
	renames          []ImportRename
	missingUploads   int
	unavailableOther int
}

// computeImport runs the shared read-only phase under one deps snapshot:
// plan names and bindings, fingerprint stored and incoming history when
// a room exists, and digest everything a confirm must reproduce.
func (app *ConversationApp) computeImport(ctx context.Context, deps appjob.Deps, doc ImportDocument, fingerprint ImportHistoryFingerprint) (importComputation, error) {
	plan, err := app.planImportDeps(ctx, deps, doc)
	if err != nil {
		return importComputation{}, err
	}
	// References are reconciled before anything reads them: the stored
	// room gets the same normalization so an unchanged live room does not
	// look different merely because its URIs predate the markers, and the
	// incoming side counts its own gaps for the preview and the state.
	normalized, missing, other, err := app.reconcileImportUploads(ctx, plan.Document.Messages)
	if err != nil {
		return importComputation{}, err
	}
	plan.Document.Messages = normalized
	comp := importComputation{
		plan: plan, renames: importRenames(doc, plan.Document),
		missingUploads: missing, unavailableOther: other,
	}

	docFP, err := fingerprint(plan.Document.Messages)
	if err != nil {
		return importComputation{}, err
	}
	comp.docFP = docFP

	if plan.Existing != nil {
		info := plan.Existing
		comp.version = &drepo.RoomImportVersion{
			Generation:   info.Generation,
			CreatedAt:    info.CreatedAt,
			UpdatedAt:    info.UpdatedAt,
			MessageCount: info.MessageCount,
		}
		existingMsgs, err := deps.Convs.LoadAt(ctx, info.ID, 0, 0)
		if err != nil {
			return importComputation{}, err
		}
		existingNorm, _, _, err := app.reconcileImportUploads(ctx, existingMsgs)
		if err != nil {
			return importComputation{}, err
		}
		existingFP, err := fingerprint(existingNorm)
		if err != nil {
			return importComputation{}, err
		}
		comp.existingFP = existingFP
		// Identical means identical in every portable respect: the same
		// effective metadata (timestamps compared as instants) and the
		// same logical history. Segment files and derived counters are
		// never consulted.
		comp.noop = len(existingMsgs) == len(plan.Document.Messages) &&
			existingFP == docFP && importMetadataEqual(plan.Document, *info)
	}
	comp.state = importStateDigest(comp)
	return comp, nil
}

// importRenames reports where the plan's final names differ from what
// the document carried — normalization, collision suffixes, and minted
// handles all surface here.
func importRenames(source, effective ImportDocument) []ImportRename {
	renames := []ImportRename{}
	if effective.Label != source.Label {
		renames = append(renames, ImportRename{Field: "label", From: source.Label, To: effective.Label})
	}
	if effective.Title != source.Title {
		renames = append(renames, ImportRename{Field: "title", From: source.Title, To: effective.Title})
	}
	return renames
}

// importMetadataEqual compares the effective document against the stored
// room's portable metadata — the fields an identical re-import must
// match for the confirm to be a no-op.
func importMetadataEqual(doc ImportDocument, info drepo.ConversationInfo) bool {
	u := doc.Usage
	return doc.CreatedAt.Equal(info.CreatedAt) && doc.UpdatedAt.Equal(info.UpdatedAt) &&
		doc.Title == info.Title &&
		valueobject.NormalizeLabel(doc.Label) == valueobject.NormalizeLabel(info.Label) &&
		doc.ProjectID == info.ProjectID && doc.AgentID == info.AgentID &&
		doc.ProviderID == info.ProviderID && doc.ModelID == info.ModelID &&
		doc.Workspace == info.Workspace && doc.Environment == info.Environment &&
		doc.EnvironmentTargetID == info.EnvironmentTargetID &&
		doc.Pinned == info.Pinned && doc.Runtime == info.Kind() &&
		importStudioKey(doc.Studio, doc.StudioOptions, doc.StudioParams) ==
			importStudioKey(info.Studio, info.StudioOptions, info.StudioParams) &&
		u.InputTokens() == info.Usage.InputTokens() &&
		u.CacheReadTokens() == info.Usage.CacheReadTokens() &&
		u.CacheWriteTokens() == info.Usage.CacheWriteTokens() &&
		u.OutputTokens() == info.Usage.OutputTokens() &&
		importRoutingEqual(doc.Routing, info.Routing)
}

// importStudioState is the deterministic projection a studio room's
// generation binding reduces to for the state digest and the no-op
// equality. The valueobjects keep their fields private, so the getters
// build it: kind, endpoint, sorted option values, provider options per
// slug, and every call-owned param.
type importStudioState struct {
	Kind            string                    `json:"kind"`
	Endpoint        string                    `json:"endpoint"`
	Values          map[string]any            `json:"values"`
	ProviderOptions map[string]map[string]any `json:"providerOptions"`
	Params          importStudioParams        `json:"params"`
}

type importStudioParams struct {
	AspectRatio   string `json:"aspectRatio"`
	Size          string `json:"size"`
	Resolution    string `json:"resolution"`
	Count         int    `json:"count"`
	Duration      int    `json:"duration"`
	GenerateAudio *bool  `json:"generateAudio"`
}

// importStudioKey renders that projection as canonical JSON — map keys
// sort on marshal, so equal bindings always produce equal keys. It is
// empty outside a studio room.
func importStudioKey(kind enum.ModelType, opts valueobject.MediaOptions, params valueobject.StudioParams) string {
	if kind == "" {
		return ""
	}
	raw, err := json.Marshal(importStudioState{
		Kind:            kind.String(),
		Endpoint:        opts.Endpoint(),
		Values:          opts.Values(),
		ProviderOptions: opts.ProviderOptions(),
		Params: importStudioParams{
			AspectRatio:   params.AspectRatio(),
			Size:          params.Size(),
			Resolution:    params.Resolution(),
			Count:         params.Count(),
			Duration:      params.Duration(),
			GenerateAudio: params.GenerateAudio(),
		},
	})
	if err != nil {
		return ""
	}
	return string(raw)
}

func importRoutingEqual(a, b *valueobject.Routing) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.ReplyToOrigin == b.ReplyToOrigin && a.MirrorFinal == b.MirrorFinal &&
		a.NotifyApprovals == b.NotifyApprovals
}

// importStateInput is the deterministic digest preimage: the plan
// summary (effective document, renames, fallbacks, history fingerprints),
// the stored incarnation a replace must still find, and the attached
// sidekick's identity. State, Busy, warnings, and ExportedAt take no
// part.
type importStateInput struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Label       string `json:"label"`
	ProjectID   string `json:"projectId"`
	AgentID     string `json:"agentId"`
	ProviderID  string `json:"providerId"`
	ModelID     string `json:"modelId"`
	Runtime     string `json:"runtime"`
	Workspace   string `json:"workspace"`
	Environment string `json:"environment"`
	// EnvironmentTargetID binds the state digest to the exported target:
	// a retargeted SSH room cannot confirm against an older preview.
	EnvironmentTargetID string               `json:"environmentTargetId,omitempty"`
	Pinned              bool                 `json:"pinned"`
	Sandboxed           bool                 `json:"sandboxed"`
	CreatedAt           time.Time            `json:"createdAt"`
	UpdatedAt           time.Time            `json:"updatedAt"`
	Usage               importStateUsage     `json:"usage"`
	Routing             *valueobject.Routing `json:"routing"`
	MessageCount        int                  `json:"messageCount"`
	MessageFP           string               `json:"messageFingerprint"`
	MissingUploads      int                  `json:"missingUploads"`
	UnavailableOther    int                  `json:"unavailableOther"`
	// Studio is the canonical projection of a studio room's generation
	// binding — kind, options, and call-owned params — so a changed
	// options or params document cannot confirm against an older preview.
	Studio string `json:"studio,omitempty"`
	// The workspace/environment adjustments bind the state for callers
	// that never see the exact request bytes the transport hashes.
	WorkspaceAdjusted   bool                 `json:"workspaceAdjusted"`
	EnvironmentFallback bool                 `json:"environmentFallback"`
	Renames             []ImportRename       `json:"renames"`
	Fallbacks           []ImportFallback     `json:"fallbacks"`
	Existing            *importStateVersion  `json:"existing,omitempty"`
	ExistingFP          string               `json:"existingFingerprint"`
	Sidekick            *importStateSidekick `json:"sidekick,omitempty"`
}

type importStateUsage struct {
	Input      int `json:"input"`
	CacheRead  int `json:"cacheRead"`
	CacheWrite int `json:"cacheWrite"`
	Output     int `json:"output"`
}

type importStateVersion struct {
	Generation   string    `json:"generation"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
	MessageCount int       `json:"messageCount"`
}

type importStateSidekick struct {
	ID         string `json:"id"`
	Generation string `json:"generation"`
}

func importStateDigest(comp importComputation) string {
	doc := comp.plan.Document
	u := doc.Usage
	in := importStateInput{
		ID: doc.ID, Title: doc.Title, Label: doc.Label,
		ProjectID: doc.ProjectID, AgentID: doc.AgentID,
		ProviderID: doc.ProviderID, ModelID: doc.ModelID,
		Runtime: doc.Runtime.String(), Workspace: doc.Workspace,
		Environment: doc.Environment.String(), EnvironmentTargetID: doc.EnvironmentTargetID,
		Pinned:    doc.Pinned,
		Sandboxed: doc.Sandboxed,
		CreatedAt: doc.CreatedAt, UpdatedAt: doc.UpdatedAt,
		Usage: importStateUsage{
			Input: u.InputTokens(), CacheRead: u.CacheReadTokens(),
			CacheWrite: u.CacheWriteTokens(), Output: u.OutputTokens(),
		},
		Routing:             doc.Routing,
		MessageCount:        len(doc.Messages),
		MessageFP:           comp.docFP,
		MissingUploads:      comp.missingUploads,
		UnavailableOther:    comp.unavailableOther,
		Studio:              importStudioKey(doc.Studio, doc.StudioOptions, doc.StudioParams),
		WorkspaceAdjusted:   comp.plan.WorkspaceAdjusted,
		EnvironmentFallback: comp.plan.EnvironmentFallback,
		Renames:             comp.renames,
		Fallbacks:           comp.plan.Fallbacks,
		ExistingFP:          comp.existingFP,
	}
	if comp.version != nil {
		in.Existing = &importStateVersion{
			Generation: comp.version.Generation, CreatedAt: comp.version.CreatedAt,
			UpdatedAt: comp.version.UpdatedAt, MessageCount: comp.version.MessageCount,
		}
	}
	if comp.plan.Sidekick != nil {
		in.Sidekick = &importStateSidekick{ID: comp.plan.Sidekick.ID, Generation: comp.plan.Sidekick.Generation}
	}
	raw, err := json.Marshal(in)
	if err != nil {
		// The preimage is plain values; a marshal failure is a bug, not
		// data — surface it rather than digesting nothing.
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// importPreview renders one computation as the public preview.
func (app *ConversationApp) importPreview(comp importComputation) ImportPreview {
	doc := comp.plan.Document
	prev := ImportPreview{
		ID:             doc.ID,
		Title:          doc.Title,
		Label:          doc.Label,
		ProjectID:      doc.ProjectID,
		AgentID:        doc.AgentID,
		ProviderID:     doc.ProviderID,
		ModelID:        doc.ModelID,
		Runtime:        doc.Runtime.String(),
		MessageCount:   len(doc.Messages),
		Existing:       comp.plan.Existing != nil,
		WillOverwrite:  comp.plan.Existing != nil && !comp.noop,
		NoOp:           comp.noop,
		Renames:        comp.renames,
		Fallbacks:      comp.plan.Fallbacks,
		Warnings:       []string{},
		ExportedAt:     doc.ExportedAt,
		State:          comp.state,
		MissingUploads: comp.missingUploads,
	}
	if prev.Fallbacks == nil {
		prev.Fallbacks = []ImportFallback{}
	}
	ids := []string{doc.ID}
	if comp.plan.Sidekick != nil {
		ids = append(ids, comp.plan.Sidekick.ID)
	}
	prev.Busy = comp.plan.EphemeralWorker || app.importAdmissionBusy(ids...)
	if prev.WillOverwrite {
		prev.Warnings = append(prev.Warnings,
			"overwrite replaces the existing room: its picks and their screenshots, saved thread view, and media descriptions are removed and nothing merges; uploads not linked to picks remain")
		if comp.plan.Sidekick != nil {
			prev.Warnings = append(prev.Warnings,
				"the attached sidekick room "+comp.plan.Sidekick.ID+" is deleted with the overwrite")
		}
	}
	if doc.Runtime == enum.RuntimeStudio {
		prev.Studio = doc.Studio.String()
	}
	if comp.plan.Protected {
		prev.Warnings = append(prev.Warnings,
			"the existing room is reserved for a live role and cannot be replaced")
	}
	if comp.missingUploads > 0 {
		prev.Warnings = append(prev.Warnings, fmt.Sprintf(
			"%d uploaded file(s) are not stored in this install; they import as unavailable", comp.missingUploads))
	}
	if comp.unavailableOther > 0 {
		prev.Warnings = append(prev.Warnings, fmt.Sprintf(
			"%d attachment reference(s) cannot be carried over and import as unavailable", comp.unavailableOther))
	}
	if comp.plan.WorkspaceAdjusted {
		prev.Warnings = append(prev.Warnings,
			"the exported workspace path is not carried over; the room uses this install's workspace selection")
	}
	if comp.plan.EnvironmentFallback {
		prev.Warnings = append(prev.Warnings,
			"the exported environment is not available on this install; the room imports on the default environment")
	}
	if comp.plan.StudioOptionsReset {
		prev.Warnings = append(prev.Warnings,
			"the studio binding moved to this install's configured default; generation options reset to that model's saved options")
	}
	if comp.plan.StudioCleared {
		prev.Warnings = append(prev.Warnings,
			"no suitable studio model is configured on this install; the room imports as an unbound harness keeping only its transcript")
	}
	return prev
}

// PreviewImport answers what importing doc would do — names, binding
// fallbacks, overwrite/no-op verdict, warnings — without touching the
// store. fingerprint is required: it is the caller's equality rule over
// the exported message projection.
func (app *ConversationApp) PreviewImport(ctx context.Context, doc ImportDocument, fingerprint ImportHistoryFingerprint) (ImportPreview, error) {
	if fingerprint == nil {
		return ImportPreview{}, errors.New("import preview requires a history fingerprint")
	}
	if err := validateImportDocument(doc); err != nil {
		return ImportPreview{}, err
	}
	if err := ctx.Err(); err != nil {
		return ImportPreview{}, err
	}
	app.refreshConfig()
	deps := app.depsSnapshot()
	comp, err := app.computeImport(ctx, deps, doc, fingerprint)
	if err != nil {
		return ImportPreview{}, err
	}
	return app.importPreview(comp), nil
}

// Import applies an import whose preview the caller echoes back through
// expectedState. Missing state is 428; a state that no longer matches a
// freshly recomputed plan under the room reservation is the coded 409 —
// a room that changed, appeared, or vanished since the preview is never
// silently accepted.
//
// The confirm reserves the lead and its attached sidekick as one
// operation, replans under the reservation, verifies the sidekick's
// identity survived the gap, then publishes through the repository's
// ImportLive seam. An identical document is a no-op: nothing is written,
// cleaned, or notified, and the stored generation stays.
func (app *ConversationApp) Import(ctx context.Context, doc ImportDocument, expectedState string, fingerprint ImportHistoryFingerprint) (ImportResult, error) {
	if fingerprint == nil {
		return ImportResult{}, errors.New("import confirm requires a history fingerprint")
	}
	if expectedState == "" {
		return ImportResult{}, apperror.NewCoded(428, "conversation_import_preview_required",
			"import preview required: confirm with the state its preview returned", nil)
	}
	if err := validateImportDocument(doc); err != nil {
		return ImportResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return ImportResult{}, err
	}
	app.refreshConfig()
	deps := app.depsSnapshot()
	importer, ok := deps.Convs.(drepo.ConversationImporter)
	if !ok {
		return ImportResult{}, apperror.New(503, "conversation store cannot publish imports", nil)
	}

	// The pre-reservation plan discovers the sidekick the lead carries;
	// both ids reserve as one operation so no work can slip between them.
	prelim, err := app.planImportDeps(ctx, deps, doc)
	if err != nil {
		return ImportResult{}, err
	}
	ids := []string{doc.ID}
	if prelim.Sidekick != nil {
		ids = append(ids, prelim.Sidekick.ID)
	}
	release, err := app.reserveImportRooms(ids...)
	if err != nil {
		return ImportResult{}, err
	}
	held := true
	defer func() {
		if held {
			release()
		}
	}()

	comp, err := app.computeImport(ctx, deps, doc, fingerprint)
	if err != nil {
		return ImportResult{}, err
	}
	// The sidekick found before the reservation must still be the one
	// the replan sees — a swap in between means the preview is stale.
	if !sameImportSidekick(prelim.Sidekick, comp.plan.Sidekick) {
		return ImportResult{}, importStaleError(doc.ID)
	}
	if comp.plan.Protected {
		return ImportResult{}, importProtectedError(doc.ID)
	}
	if comp.plan.EphemeralWorker {
		return ImportResult{}, importBusy(doc.ID)
	}
	if comp.state != expectedState {
		return ImportResult{}, importStaleError(doc.ID)
	}

	prev := app.importPreview(comp)
	// An identical document confirms as a no-op: the reservation is
	// released, nothing is written, cleaned, or announced, and the
	// stored incarnation keeps its generation.
	if comp.noop {
		release()
		held = false
		return ImportResult{ImportPreview: prev, Overwritten: false}, nil
	}

	// Open durable inputs — waiting, held, or claimed — under the
	// generation already recorded would be discarded by the replacement;
	// that is busy, not an import.
	if err := app.importOpenInputs(ctx, deps, comp); err != nil {
		return ImportResult{}, err
	}
	// Respect the caller's context up to the publish boundary; once
	// admitted, the commit and its cleanup run detached.
	if err := ctx.Err(); err != nil {
		return ImportResult{}, err
	}
	publishCtx := context.WithoutCancel(ctx)

	var expected *drepo.RoomImportVersion
	if comp.version != nil {
		expected = comp.version
	}
	if err := importer.ImportLive(publishCtx, importRoomFromDocument(comp.plan.Document), expected); err != nil {
		return ImportResult{}, err
	}

	// Post-commit cleanup, only for an actual replacement. The sidekick
	// goes first — the lead's new incarnation must not find the old
	// sidekick still holding its report — then the old lead incarnation's
	// queue records, sessions, and artifacts. A failed sidekick delete is
	// a warning, never a rollback: the lead's swap already committed.
	var sidekickDeleted bool
	var postWarnings []string
	if comp.plan.Existing != nil {
		if comp.plan.Sidekick != nil {
			sidekick := comp.plan.Sidekick
			if derr := deps.Convs.Delete(publishCtx, sidekick.ID); derr != nil {
				app.importWarn(deps, "import sidekick delete failed",
					"conversation", sidekick.ID, "error", derr)
				postWarnings = append(postWarnings, fmt.Sprintf(
					"the attached sidekick room %s could not be deleted; it may remain visible", sidekick.ID))
			} else {
				sidekickDeleted = true
				deps.CleanupRemovedRoom(publishCtx, sidekick.ID, sidekick.Generation,
					sidekick.AgentID, sidekick.AgentSession, false)
				app.mu.Lock()
				delete(app.arrivals, sidekick.ID)
				app.mu.Unlock()
				app.forgetCompletionState(sidekick.ID)
				_ = app.cleanupDeletedFiles(publishCtx, sidekick.ID)
			}
		}
		old := comp.plan.Existing
		deps.CleanupRemovedRoom(publishCtx, doc.ID, old.Generation, old.AgentID, old.AgentSession, true)
		app.mu.Lock()
		delete(app.arrivals, doc.ID)
		app.mu.Unlock()
		app.forgetCompletionState(doc.ID)
		_ = app.cleanupDeletedFiles(publishCtx, doc.ID)
	}

	release()
	held = false
	// The advisory Busy marked work in flight at plan time; a successful
	// publication leaves the room idle, and the response says so.
	prev.Busy = false
	prev.Warnings = append(prev.Warnings, postWarnings...)
	// Notify only after the reservation is gone: a client's reload must
	// find the committed state, not a half-cleaned one.
	app.notifyChanged(doc.ID)
	if sidekickDeleted {
		app.notifyChanged(comp.plan.Sidekick.ID)
	}
	return ImportResult{ImportPreview: prev, Overwritten: comp.plan.Existing != nil}, nil
}

// importOpenInputs refuses the import while the rooms being replaced
// still hold open durable inputs — waiting, held, or claimed under the
// generation already recorded. The queue is read, never minted.
func (app *ConversationApp) importOpenInputs(ctx context.Context, deps appjob.Deps, comp importComputation) error {
	if deps.Inputs == nil {
		return nil
	}
	type inputCheck struct{ id, gen string }
	checks := []inputCheck{}
	if comp.plan.Existing != nil {
		checks = append(checks, inputCheck{comp.plan.Document.ID, comp.plan.Existing.Generation})
	}
	if comp.plan.Sidekick != nil {
		checks = append(checks, inputCheck{comp.plan.Sidekick.ID, comp.plan.Sidekick.Generation})
	}
	for _, c := range checks {
		waiting, err := deps.Inputs.Queue(ctx, c.id, c.gen, time.Now())
		if err != nil {
			return err
		}
		if len(waiting) > 0 {
			return importBusy(c.id)
		}
		claimed, err := deps.Inputs.Claimed(ctx, c.id, c.gen)
		if err != nil {
			return err
		}
		if len(claimed) > 0 {
			return importBusy(c.id)
		}
	}
	return nil
}

// sameImportSidekick reports whether the sidekick the pre-reservation
// plan found is still the one the replan sees — same room, same
// incarnation.
func sameImportSidekick(a, b *drepo.ConversationInfo) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.ID == b.ID && a.Generation == b.Generation
}

// importRoomFromDocument translates the effective document into the
// storage seam's room shape.
func importRoomFromDocument(doc ImportDocument) drepo.ImportedRoom {
	u := doc.Usage
	return drepo.ImportedRoom{
		ID: doc.ID, Title: doc.Title, Label: doc.Label,
		AgentID: doc.AgentID, ProjectID: doc.ProjectID, Workspace: doc.Workspace,
		ProviderID: doc.ProviderID, ModelID: doc.ModelID,
		Environment: doc.Environment.String(), EnvironmentTargetID: doc.EnvironmentTargetID,
		Pinned:    doc.Pinned,
		Sandboxed: doc.Sandboxed,
		Studio:    doc.Studio, StudioOptions: doc.StudioOptions, StudioParams: doc.StudioParams,
		Routing: doc.Routing,
		Usage: drepo.ImportedUsage{
			InputTokens: u.InputTokens(), CacheReadTokens: u.CacheReadTokens(),
			CacheWriteTokens: u.CacheWriteTokens(), OutputTokens: u.OutputTokens(),
		},
		CreatedAt: doc.CreatedAt, UpdatedAt: doc.UpdatedAt,
		Messages: doc.Messages,
	}
}

// importWarn reports a best-effort cleanup failure without failing the
// committed import.
func (app *ConversationApp) importWarn(deps appjob.Deps, msg string, args ...any) {
	if deps.Log != nil {
		deps.Log.Warn(msg, args...)
		return
	}
	slog.Warn(msg, args...)
}
