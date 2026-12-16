package appconversation

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

var planTestTime = time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)

// The planner reads three catalogs and the room list; every stub embeds
// its port so any method the plan does not own — above all writes —
// panics instead of silently succeeding.
type planConvs struct {
	drepo.Conversation
	infos []drepo.ConversationInfo
	err   error
}

func (r *planConvs) List(context.Context) ([]drepo.ConversationInfo, error) {
	return r.infos, r.err
}

type planProjects struct {
	drepo.Project
	ids map[string]bool
	err error
}

func (r *planProjects) Get(_ context.Context, id string) (*aggregate.Project, error) {
	if r.err != nil {
		return nil, r.err
	}
	if !r.ids[id] {
		return nil, apperror.NewNotFoundError("project "+id, nil)
	}
	return &aggregate.Project{}, nil
}

type planProviders struct {
	drepo.Provider
	snaps      []drepo.ProviderSnapshot
	listErr    error
	inspect    map[string]bool
	inspectErr error
}

func (r *planProviders) InspectList(context.Context) ([]drepo.ProviderSnapshot, error) {
	return r.snaps, r.listErr
}

func (r *planProviders) Inspect(_ context.Context, id string) (drepo.ProviderSnapshot, error) {
	if r.inspectErr != nil {
		return drepo.ProviderSnapshot{}, r.inspectErr
	}
	for _, s := range r.snaps {
		if s.ID == id {
			return s, nil
		}
	}
	if r.inspect != nil && r.inspect[id] {
		return drepo.ProviderSnapshot{ID: id}, nil
	}
	return drepo.ProviderSnapshot{}, apperror.NewNotFoundError("provider "+id, nil)
}

type planAgents struct {
	drepo.Agent
	agents []aggregate.Agent
	err    error
}

func (r *planAgents) List(context.Context) ([]aggregate.Agent, error) {
	return r.agents, r.err
}

func planProvider(t *testing.T, id string, modelIDs ...string) drepo.ProviderSnapshot {
	t.Helper()
	prov, err := aggregate.NewProvider(id, id, "http://127.0.0.1:1", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	models := make([]entity.Model, 0, len(modelIDs))
	for _, mid := range modelIDs {
		m, err := entity.NewModel(mid)
		if err != nil {
			t.Fatal(err)
		}
		models = append(models, m)
	}
	prov.SetModels(models)
	return drepo.ProviderSnapshot{ID: id, Provider: &prov}
}

func planAgent(t *testing.T, id string) aggregate.Agent {
	t.Helper()
	a, err := aggregate.NewAgent(id, id, "agent-cmd", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func planApp(convs *planConvs, projects *planProjects, providers *planProviders, agents *planAgents, role config.ModelRole) *ConversationApp {
	app := &ConversationApp{}
	app.deps.Convs = convs
	app.deps.Projects = projects
	app.deps.Providers = providers
	app.deps.Agents = agents
	app.deps.Models.Threads = role
	return app
}

func planDoc() ImportDocument {
	return ImportDocument{
		ExportedAt:  planTestTime,
		ID:          "c_new",
		Title:       "Imported",
		ProviderID:  "gw_old",
		ModelID:     "m_old",
		Environment: enum.EnvironmentLocal,
		Runtime:     enum.RuntimeHarness,
		CreatedAt:   planTestTime,
		UpdatedAt:   planTestTime,
	}
}

func planRoom(id, label, title string) drepo.ConversationInfo {
	return drepo.ConversationInfo{ID: id, Label: label, Title: title}
}

func fallbackFields(plan importPlan) map[string]ImportFallback {
	out := make(map[string]ImportFallback, len(plan.Fallbacks))
	for _, f := range plan.Fallbacks {
		out[f.Field] = f
	}
	return out
}

// A new room takes a minted label and a "(2)" title next to a collision,
// and a missing provider+model pair falls back to the configured threads
// role — deterministically, identically on every call.
func TestPlanImportNewRoomNamingFallback(t *testing.T) {
	convs := &planConvs{infos: []drepo.ConversationInfo{
		planRoom("c_other", "taken", "Imported"),
	}}
	providers := &planProviders{snaps: []drepo.ProviderSnapshot{
		planProvider(t, "gw1", "m1"),
	}}
	projects := &planProjects{ids: map[string]bool{}}
	app := planApp(convs, projects, providers, &planAgents{}, config.ModelRole{Provider: "gw1", Model: "m1"})

	doc := planDoc()
	doc.ProjectID = "p_gone"
	first, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	second, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}

	if first.Document.Label == "" || first.Document.Label == "taken" {
		t.Fatalf("label = %q, want a minted free handle", first.Document.Label)
	}
	if first.Document.Title != "Imported (2)" {
		t.Fatalf("title = %q, want the (2) suffix", first.Document.Title)
	}
	if first.Document.Label != second.Document.Label || first.Document.Title != second.Document.Title {
		t.Fatal("naming is not deterministic across calls")
	}
	if first.Rename.Label != first.Document.Label || first.Rename.Title != first.Document.Title {
		t.Fatalf("rename %q/%q disagrees with document %q/%q", first.Rename.Label, first.Rename.Title, first.Document.Label, first.Document.Title)
	}
	if !first.Rename.LabelChanged || !first.Rename.TitleChanged {
		t.Fatalf("changed flags = %v/%v, want both set", first.Rename.LabelChanged, first.Rename.TitleChanged)
	}
	if first.Existing != nil {
		t.Fatal("new room reported an existing projection")
	}
	if first.Document.ProjectID != "" {
		t.Fatal("missing project was not cleared")
	}
	if first.Document.ProviderID != "gw1" || first.Document.ModelID != "m1" || first.Document.Runtime != enum.RuntimeHarness {
		t.Fatalf("binding = %s/%s %s", first.Document.ProviderID, first.Document.ModelID, first.Document.Runtime)
	}

	fb := fallbackFields(first)
	if len(first.Fallbacks) != 3 {
		t.Fatalf("fallbacks = %+v, want projectId+providerId+modelId order", first.Fallbacks)
	}
	if first.Fallbacks[0].Field != "projectId" || first.Fallbacks[0].From != "p_gone" || first.Fallbacks[0].To != "" {
		t.Fatalf("fallback[0] = %+v", first.Fallbacks[0])
	}
	if fb["providerId"].To != "gw1" || fb["modelId"].From != "m_old" || fb["modelId"].To != "m1" {
		t.Fatalf("binding fallbacks = %+v", first.Fallbacks)
	}
	if _, hasAgent := fb["agentId"]; hasAgent {
		t.Fatal("agentId reported though the source named none")
	}
}

// A same-ID room whose exported names match the stored ones is an
// overwrite: names stay, flags stay clear, and the projection is the
// stored room.
func TestPlanImportSameIDNamesUntouched(t *testing.T) {
	convs := &planConvs{infos: []drepo.ConversationInfo{
		{ID: "c1", Label: "foo", Title: "Room", ProviderID: "gw1", ModelID: "m1"},
	}}
	providers := &planProviders{snaps: []drepo.ProviderSnapshot{planProvider(t, "gw1", "m1")}}
	app := planApp(convs, &planProjects{}, providers, &planAgents{}, config.ModelRole{})

	doc := planDoc()
	doc.ID, doc.Label, doc.Title = "c1", "foo", "Room"
	doc.ProviderID, doc.ModelID = "gw1", "m1"
	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.Label != "foo" || plan.Document.Title != "Room" {
		t.Fatalf("names = %q/%q", plan.Document.Label, plan.Document.Title)
	}
	if plan.Rename.LabelChanged || plan.Rename.TitleChanged {
		t.Fatal("same-name overwrite reported a rename")
	}
	if plan.Existing == nil || plan.Existing.ID != "c1" {
		t.Fatal("existing projection missing")
	}
	if len(plan.Fallbacks) != 0 {
		t.Fatalf("fallbacks = %+v, want none for a valid binding", plan.Fallbacks)
	}
}

// A different id carrying another room's label and title collides like
// any new room: fresh handle, "(2)" title — checked against the other
// rooms, never the displaced one's old names.
func TestPlanImportNewIDCollisions(t *testing.T) {
	convs := &planConvs{infos: []drepo.ConversationInfo{
		planRoom("c_taken", "free", "Claimed"),
	}}
	providers := &planProviders{snaps: []drepo.ProviderSnapshot{planProvider(t, "gw1", "m1")}}
	app := planApp(convs, &planProjects{}, providers, &planAgents{}, config.ModelRole{})

	doc := planDoc()
	doc.Label, doc.Title = "free", "Claimed"
	doc.ProviderID, doc.ModelID = "", ""
	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.Label == "free" || plan.Document.Label == "" {
		t.Fatalf("label = %q, want a fresh handle", plan.Document.Label)
	}
	if plan.Document.Title != "Claimed (2)" {
		t.Fatalf("title = %q", plan.Document.Title)
	}
}

// An overwrite whose incoming names differ is placed as new: a label a
// third room holds is never introduced, and the displaced room's own
// names stop counting.
func TestPlanImportOverwriteThirdRoomCollision(t *testing.T) {
	convs := &planConvs{infos: []drepo.ConversationInfo{
		{ID: "c1", Label: "old", Title: "Old"},
		planRoom("c2", "new", "New"),
	}}
	providers := &planProviders{snaps: []drepo.ProviderSnapshot{planProvider(t, "gw1", "m1")}}
	app := planApp(convs, &planProjects{}, providers, &planAgents{}, config.ModelRole{})

	doc := planDoc()
	doc.ID, doc.Label, doc.Title = "c1", "new", "New"
	doc.ProviderID, doc.ModelID = "", ""
	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.Label == "new" || plan.Document.Label == "" {
		t.Fatalf("label = %q, want a fresh handle — c2 holds new", plan.Document.Label)
	}
	if plan.Document.Title != "New (2)" {
		t.Fatalf("title = %q, want New (2)", plan.Document.Title)
	}
}

// A missing agent falls back to the configured threads agent; its
// optional model rides as the room's hint.
func TestPlanImportMissingAgentFallback(t *testing.T) {
	convs := &planConvs{}
	providers := &planProviders{}
	agents := &planAgents{agents: []aggregate.Agent{planAgent(t, "ag_threads")}}
	app := planApp(convs, &planProjects{}, providers, agents, config.ModelRole{Agent: "ag_threads", Model: "m_hint"})

	doc := planDoc()
	doc.Runtime = enum.RuntimeAgent
	doc.AgentID = "ag_gone"
	doc.ProviderID, doc.ModelID = "", ""
	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.Runtime != enum.RuntimeAgent || plan.Document.AgentID != "ag_threads" || plan.Document.ModelID != "m_hint" {
		t.Fatalf("binding = %s %s %s", plan.Document.Runtime, plan.Document.AgentID, plan.Document.ModelID)
	}
	if len(plan.Fallbacks) != 1 || plan.Fallbacks[0].Field != "agentId" || plan.Fallbacks[0].From != "ag_gone" || plan.Fallbacks[0].To != "ag_threads" {
		t.Fatalf("fallbacks = %+v", plan.Fallbacks)
	}
}

// A stale or fusion threads role cannot cover a missing binding: the
// room lands unbound rather than guessing.
func TestPlanImportUnboundOutcomes(t *testing.T) {
	for _, role := range []config.ModelRole{
		{Fusion: "f_1"},
		{Agent: "ag_stale"},
		{Provider: "gw_stale", Model: "m_stale"},
		{},
	} {
		convs := &planConvs{}
		providers := &planProviders{snaps: []drepo.ProviderSnapshot{planProvider(t, "gw1", "m1")}}
		agents := &planAgents{agents: []aggregate.Agent{planAgent(t, "ag_real")}}
		app := planApp(convs, &planProjects{}, providers, agents, role)

		doc := planDoc()
		plan, err := app.planImport(t.Context(), doc)
		if err != nil {
			t.Fatalf("role %+v: %v", role, err)
		}
		if plan.Document.Runtime != enum.RuntimeHarness || plan.Document.AgentID != "" || plan.Document.ProviderID != "" || plan.Document.ModelID != "" {
			t.Fatalf("role %+v: binding = %s/%s/%s/%s, want unbound harness", role, plan.Document.Runtime, plan.Document.AgentID, plan.Document.ProviderID, plan.Document.ModelID)
		}
		fb := fallbackFields(plan)
		if fb["providerId"].To != "" || fb["modelId"].To != "" {
			t.Fatalf("role %+v: fallbacks = %+v", role, plan.Fallbacks)
		}
	}
}

// A present provider+model pair is retained untouched; a room with no
// binding at all stays unbound without reports.
func TestPlanImportValidAndEmptyRetained(t *testing.T) {
	convs := &planConvs{}
	providers := &planProviders{snaps: []drepo.ProviderSnapshot{planProvider(t, "gw1", "m1")}}
	agents := &planAgents{agents: []aggregate.Agent{planAgent(t, "ag1")}}
	app := planApp(convs, &planProjects{}, providers, agents, config.ModelRole{Provider: "gw1", Model: "m1"})

	doc := planDoc()
	doc.ProviderID, doc.ModelID = "gw1", "m1"
	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.ProviderID != "gw1" || plan.Document.ModelID != "m1" {
		t.Fatalf("binding = %s/%s", plan.Document.ProviderID, plan.Document.ModelID)
	}
	if len(plan.Fallbacks) != 0 {
		t.Fatalf("fallbacks = %+v", plan.Fallbacks)
	}

	empty := planDoc()
	empty.ProviderID, empty.ModelID = "", ""
	plan, err = app.planImport(t.Context(), empty)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Fallbacks) != 0 || plan.Document.ProviderID != "" {
		t.Fatalf("unbound doc: fallbacks %+v binding %s", plan.Fallbacks, plan.Document.ProviderID)
	}
}

// Provider-only and model-missing cases report exactly the fields that
// changed: a lone missing provider reports providerId alone; a missing
// model on a kept provider reports modelId alone; a provider swap
// reports both.
func TestPlanImportMissingFieldReports(t *testing.T) {
	convs := &planConvs{}
	agents := &planAgents{}

	// Provider alone, absent from the catalog.
	providers := &planProviders{snaps: []drepo.ProviderSnapshot{planProvider(t, "gw1", "m1")}}
	app := planApp(convs, &planProjects{}, providers, agents, config.ModelRole{Provider: "gw1", Model: "m1"})
	doc := planDoc()
	doc.ModelID = ""
	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Fallbacks) != 1 || plan.Fallbacks[0].Field != "providerId" {
		t.Fatalf("provider-only fallbacks = %+v", plan.Fallbacks)
	}
	if plan.Document.ProviderID != "gw1" || plan.Document.ModelID != "m1" {
		t.Fatalf("provider-only binding = %s/%s", plan.Document.ProviderID, plan.Document.ModelID)
	}

	// Provider kept, model missing, fallback on the same provider.
	providers = &planProviders{snaps: []drepo.ProviderSnapshot{planProvider(t, "gw_old", "m_other", "m1"), planProvider(t, "gw1", "m1")}}
	app = planApp(convs, &planProjects{}, providers, agents, config.ModelRole{Provider: "gw_old", Model: "m1"})
	doc = planDoc() // gw_old/m_old: provider present, model absent
	plan, err = app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Fallbacks) != 1 || plan.Fallbacks[0].Field != "modelId" || plan.Fallbacks[0].To != "m1" {
		t.Fatalf("same-provider fallbacks = %+v", plan.Fallbacks)
	}
	if plan.Document.ProviderID != "gw_old" || plan.Document.ModelID != "m1" {
		t.Fatalf("same-provider binding = %s/%s", plan.Document.ProviderID, plan.Document.ModelID)
	}

	// Model missing and the fallback moves provider: both fields report.
	app = planApp(convs, &planProjects{}, providers, agents, config.ModelRole{Provider: "gw1", Model: "m1"})
	plan, err = app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Fallbacks) != 2 || plan.Fallbacks[0].Field != "providerId" || plan.Fallbacks[1].Field != "modelId" {
		t.Fatalf("provider-swap fallbacks = %+v", plan.Fallbacks)
	}
	if plan.Document.ProviderID != "gw1" || plan.Document.ModelID != "m1" {
		t.Fatalf("provider-swap binding = %s/%s", plan.Document.ProviderID, plan.Document.ModelID)
	}
}

// A blank label on a room the store already knows stays blank — the
// cleared handle is not re-minted.
func TestPlanImportExistingBlankLabelStaysBlank(t *testing.T) {
	convs := &planConvs{infos: []drepo.ConversationInfo{planRoom("c1", "", "Room")}}
	providers := &planProviders{snaps: []drepo.ProviderSnapshot{planProvider(t, "gw1", "m1")}}
	app := planApp(convs, &planProjects{}, providers, &planAgents{}, config.ModelRole{})

	doc := planDoc()
	doc.ID, doc.Label, doc.Title = "c1", "", "Room"
	doc.ProviderID, doc.ModelID = "", ""
	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.Label != "" {
		t.Fatalf("label = %q, want the cleared handle kept", plan.Document.Label)
	}
	if plan.Rename.LabelChanged {
		t.Fatal("blank label reported a change")
	}
}

// planMediaModel builds a catalog entry whose declared type is kind —
// the only thing ServesType reads when a type is declared.
func planMediaModel(t *testing.T, id string, kind enum.ModelType, opts valueobject.MediaOptions) entity.Model {
	t.Helper()
	m, err := entity.NewModel(id)
	if err != nil {
		t.Fatal(err)
	}
	m.SetModelType(kind)
	m.SetMediaOptions(opts)
	return m
}

func planMediaProvider(t *testing.T, id string, models ...entity.Model) drepo.ProviderSnapshot {
	t.Helper()
	prov, err := aggregate.NewProvider(id, id, "http://127.0.0.1:1", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetModels(models)
	return drepo.ProviderSnapshot{ID: id, Provider: &prov}
}

func planStudioDoc() ImportDocument {
	doc := planDoc()
	doc.Runtime = enum.RuntimeStudio
	doc.Studio = enum.ModelTypeImage
	doc.ProviderID, doc.ModelID = "gw_img", "m_img"
	return doc
}

func planStudioApp(convs *planConvs, providers *planProviders, image config.ModelRole) *ConversationApp {
	app := planApp(convs, &planProjects{}, providers, &planAgents{}, config.ModelRole{})
	app.deps.Models.Image = image
	return app
}

// A studio pair the target catalog really serves keeps the whole binding
// verbatim — kind, options, and call-owned params — with no fallback and
// no options reset.
func TestPlanImportStudioKeepsHealthyBinding(t *testing.T) {
	opts, err := valueobject.NewMediaOptions("up-a", map[string]any{"resolution": "2K"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	params, err := valueobject.NewStudioParams("16:9", "", "", 2, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	providers := &planProviders{snaps: []drepo.ProviderSnapshot{
		planMediaProvider(t, "gw_img", planMediaModel(t, "m_img", enum.ModelTypeImage, opts)),
	}}
	app := planStudioApp(&planConvs{}, providers, config.ModelRole{})

	doc := planStudioDoc()
	doc.StudioOptions, doc.StudioParams = opts, params
	before := importStudioKey(doc.Studio, doc.StudioOptions, doc.StudioParams)

	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.Runtime != enum.RuntimeStudio || plan.Document.ProviderID != "gw_img" ||
		plan.Document.ModelID != "m_img" || plan.Document.Studio != enum.ModelTypeImage {
		t.Fatalf("binding = %s %s/%s kind %s", plan.Document.Runtime, plan.Document.ProviderID, plan.Document.ModelID, plan.Document.Studio)
	}
	if got := importStudioKey(plan.Document.Studio, plan.Document.StudioOptions, plan.Document.StudioParams); got != before {
		t.Fatalf("studio state changed: %s -> %s", before, got)
	}
	if len(plan.Fallbacks) != 0 || plan.StudioOptionsReset || plan.StudioCleared {
		t.Fatalf("fallbacks=%+v reset=%v cleared=%v", plan.Fallbacks, plan.StudioOptionsReset, plan.StudioCleared)
	}
}

// A missing pair falls back to the configured same-kind role only when
// the catalog proves that model serves the kind: options reset to the
// target model's saved defaults (the binding-change rule) while the
// call-owned params stay.
func TestPlanImportStudioFallsBackToSameKindRole(t *testing.T) {
	roleOpts, err := valueobject.NewMediaOptions("", map[string]any{"quality": "high"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	providers := &planProviders{snaps: []drepo.ProviderSnapshot{
		planMediaProvider(t, "gw_cfg", planMediaModel(t, "m_cfg", enum.ModelTypeImage, roleOpts)),
	}}
	app := planStudioApp(&planConvs{}, providers,
		config.ModelRole{Provider: "gw_cfg", Model: "m_cfg"})

	doc := planStudioDoc()
	doc.ProviderID, doc.ModelID = "gw_gone", "m_gone"
	doc.StudioOptions, _ = valueobject.NewMediaOptions("up-old", map[string]any{"resolution": "4K"}, nil)
	doc.StudioParams, _ = valueobject.NewStudioParams("1:1", "", "", 1, 5, nil)

	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.Runtime != enum.RuntimeStudio || plan.Document.ProviderID != "gw_cfg" ||
		plan.Document.ModelID != "m_cfg" || plan.Document.Studio != enum.ModelTypeImage {
		t.Fatalf("binding = %s %s/%s kind %s", plan.Document.Runtime, plan.Document.ProviderID, plan.Document.ModelID, plan.Document.Studio)
	}
	if got := plan.Document.StudioOptions.Values(); got["quality"] != "high" {
		t.Fatalf("options = %+v, want the target model's saved defaults", got)
	}
	if plan.Document.StudioParams.AspectRatio() != "1:1" || plan.Document.StudioParams.Duration() != 5 {
		t.Fatalf("params = %+v, want the call-owned values retained", plan.Document.StudioParams)
	}
	if !plan.StudioOptionsReset || plan.StudioCleared {
		t.Fatalf("reset=%v cleared=%v", plan.StudioOptionsReset, plan.StudioCleared)
	}
	fb := fallbackFields(plan)
	if fb["providerId"].To != "gw_cfg" || fb["modelId"].To != "m_cfg" || fb["providerId"].From != "gw_gone" {
		t.Fatalf("fallbacks = %+v", plan.Fallbacks)
	}
}

// A pair whose model declares another kind is as missing as an absent
// one: the same-kind role is tried, and with none configured the room
// imports as an unbound harness — never a dangling studio binding.
func TestPlanImportStudioUnbindsWithoutSameKindRole(t *testing.T) {
	providers := &planProviders{snaps: []drepo.ProviderSnapshot{
		planMediaProvider(t, "gw_vid", planMediaModel(t, "m_vid", enum.ModelTypeVideo, valueobject.MediaOptions{})),
	}}
	app := planStudioApp(&planConvs{}, providers, config.ModelRole{})

	doc := planStudioDoc()
	doc.ProviderID, doc.ModelID = "gw_vid", "m_vid"
	doc.StudioOptions, _ = valueobject.NewMediaOptions("up-a", map[string]any{"x": "y"}, nil)
	doc.StudioParams, _ = valueobject.NewStudioParams("16:9", "", "", 1, 0, nil)

	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.Runtime != enum.RuntimeHarness || plan.Document.ProviderID != "" ||
		plan.Document.ModelID != "" || plan.Document.Studio != "" {
		t.Fatalf("binding = %s %s/%s kind %q", plan.Document.Runtime, plan.Document.ProviderID, plan.Document.ModelID, plan.Document.Studio)
	}
	if !plan.Document.StudioOptions.IsZero() || !plan.Document.StudioParams.IsZero() {
		t.Fatal("studio options/params survived an unbound import")
	}
	if !plan.StudioCleared || plan.StudioOptionsReset {
		t.Fatalf("cleared=%v reset=%v", plan.StudioCleared, plan.StudioOptionsReset)
	}
	fb := fallbackFields(plan)
	if fb["runtime"].From != enum.RuntimeStudio.String() || fb["runtime"].To != enum.RuntimeHarness.String() {
		t.Fatalf("fallbacks = %+v", plan.Fallbacks)
	}
}

// A music studio falls back to the configured Music role the same way the
// other media kinds fall back to theirs: the pair must really serve music.
func TestPlanImportStudioMusicRoleFallback(t *testing.T) {
	providers := &planProviders{snaps: []drepo.ProviderSnapshot{
		planMediaProvider(t, "gw_mus", planMediaModel(t, "m_mus", enum.ModelTypeMusic, valueobject.MediaOptions{})),
	}}
	app := planApp(&planConvs{}, &planProjects{}, providers, &planAgents{}, config.ModelRole{})
	app.deps.Models.Music = config.ModelRole{Provider: "gw_mus", Model: "m_mus"}

	doc := planStudioDoc()
	doc.Studio = enum.ModelTypeMusic
	doc.ProviderID, doc.ModelID = "gw_gone", "m_gone"

	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.Runtime != enum.RuntimeStudio || plan.Document.Studio != enum.ModelTypeMusic ||
		plan.Document.ProviderID != "gw_mus" || plan.Document.ModelID != "m_mus" {
		t.Fatalf("binding = %s kind %s %s/%s", plan.Document.Runtime, plan.Document.Studio, plan.Document.ProviderID, plan.Document.ModelID)
	}
}

// A configured role only counts when its pair really serves the kind: a
// role naming a video model cannot carry an image room.
func TestPlanImportStudioRoleMustServeKind(t *testing.T) {
	providers := &planProviders{snaps: []drepo.ProviderSnapshot{
		planMediaProvider(t, "gw_vid", planMediaModel(t, "m_vid", enum.ModelTypeVideo, valueobject.MediaOptions{})),
	}}
	app := planStudioApp(&planConvs{}, providers,
		config.ModelRole{Provider: "gw_vid", Model: "m_vid"})

	doc := planStudioDoc()
	doc.ProviderID, doc.ModelID = "gw_gone", "m_gone"

	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.Runtime != enum.RuntimeHarness || !plan.StudioCleared {
		t.Fatalf("binding = %s cleared=%v", plan.Document.Runtime, plan.StudioCleared)
	}
}

// An agent- or fusion-shaped role is never a studio fallback: only a
// concrete provider+model pair is consulted.
func TestPlanImportStudioIgnoresNonProviderRoles(t *testing.T) {
	providers := &planProviders{snaps: []drepo.ProviderSnapshot{
		planMediaProvider(t, "gw_cfg", planMediaModel(t, "m_cfg", enum.ModelTypeImage, valueobject.MediaOptions{})),
	}}
	app := planStudioApp(&planConvs{}, providers, config.ModelRole{Agent: "ag_x"})

	doc := planStudioDoc()
	doc.ProviderID, doc.ModelID = "gw_gone", "m_gone"

	plan, err := app.planImport(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Document.Runtime != enum.RuntimeHarness || !plan.StudioCleared {
		t.Fatalf("binding = %s cleared=%v", plan.Document.Runtime, plan.StudioCleared)
	}
}

// Read failures propagate: a broken room list, a project store error,
// and a catalog read failure all surface instead of planning blind.
func TestPlanImportPropagatesErrors(t *testing.T) {
	boom := errors.New("disk on fire")

	app := planApp(&planConvs{err: boom}, &planProjects{}, &planProviders{}, &planAgents{}, config.ModelRole{})
	if _, err := app.planImport(t.Context(), planDoc()); !errors.Is(err, boom) {
		t.Fatalf("list error = %v", err)
	}

	app = planApp(&planConvs{}, &planProjects{err: boom}, &planProviders{}, &planAgents{}, config.ModelRole{})
	doc := planDoc()
	doc.ProjectID = "p1"
	if _, err := app.planImport(t.Context(), doc); !errors.Is(err, boom) {
		t.Fatalf("project error = %v", err)
	}

	providers := &planProviders{listErr: boom}
	app = planApp(&planConvs{}, &planProjects{}, providers, &planAgents{}, config.ModelRole{})
	if _, err := app.planImport(t.Context(), planDoc()); !errors.Is(err, boom) {
		t.Fatalf("provider catalog error = %v", err)
	}

	agents := &planAgents{err: boom}
	providers = &planProviders{}
	app = planApp(&planConvs{}, &planProjects{}, providers, agents, config.ModelRole{})
	if _, err := app.planImport(t.Context(), planDoc()); !errors.Is(err, boom) {
		t.Fatalf("agent catalog error = %v", err)
	}
}
