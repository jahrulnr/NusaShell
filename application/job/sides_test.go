package job

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
)

// sideDeps wires what SideNotes reads: the provider catalog, the fusion
// store, the agent store and its persisted catalog, and the model
// database lookup.
type sideDeps struct {
	d         Deps
	providers drepo.Provider
	agents    drepo.Agent
	catalog   drepo.AgentCatalogStore
	fusions   *memFusions
}

func newSideDeps(t *testing.T) *sideDeps {
	t.Helper()
	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	agents := repoagent.New(t.TempDir(), nil)
	fusions := &memFusions{m: map[string]*aggregate.Fusion{}}
	return &sideDeps{
		providers: providers,
		agents:    agents,
		catalog:   agents,
		fusions:   fusions,
		d: Deps{
			Providers:    providers,
			Agents:       agents,
			AgentCatalog: agents,
			Fusions:      fusions,
		},
	}
}

// saveProvider stores provider id with the given models.
func (s *sideDeps) saveProvider(t *testing.T, id string, models ...entity.Model) {
	t.Helper()
	prov, err := aggregate.NewProvider(id, "stub-"+id, "http://unused", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetModels(models)
	if err := s.providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
}

// leadConv is an unsaved lead room on fusion f — SideNotes reads the
// binding, never the store.
func leadConv(t *testing.T, f *aggregate.Fusion) *aggregate.Conversation {
	t.Helper()
	conv, err := aggregate.NewConversation("lead")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetFusion(f.ID()); err != nil {
		t.Fatal(err)
	}
	return conv
}

func modelWith(t *testing.T, id string, inputs []enum.Modality, window int) entity.Model {
	t.Helper()
	m, err := entity.NewModel(id)
	if err != nil {
		t.Fatal(err)
	}
	m.SetInputModalities(inputs)
	m.SetContextWindow(window)
	return m
}

// An API side whose catalog declares image input and a real context window
// reads as such; a declared 256000 — the stored default — prints too, while
// an undeclared 0 prints nothing.
func TestSideNotesAPISideDeclared(t *testing.T) {
	s := newSideDeps(t)
	s.saveProvider(t, "gw1",
		modelWith(t, "m-lead", nil, 0),
		modelWith(t, "m-side", []enum.Modality{enum.ModalityText, enum.ModalityImage}, 128_000),
		modelWith(t, "m-critic", []enum.Modality{enum.ModalityText}, entity.DefaultUnknownContextWindow),
	)
	lead, _ := valueobject.NewHarnessBinding("gw1", "m-lead")
	side, _ := valueobject.NewHarnessBinding("gw1", "m-side")
	critic, _ := valueobject.NewHarnessBinding("gw1", "m-critic")
	ls, _ := valueobject.NewFusionSide(lead, "", nil)
	ss, _ := valueobject.NewFusionSide(side, "", nil)
	cs, _ := valueobject.NewFusionSide(critic, "", nil)
	f := fusionWith(t, s.fusions, ls, ss)
	f.SetCritic(cs)

	got, err := s.d.SideNotes(t.Context(), leadConv(t, f))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "- Sidekick, `m-side`: reads text and images. Context window: 128000 tokens.") {
		t.Fatalf("sidekick line missing or wrong:\n%s", got)
	}
	if !strings.Contains(got, "- Critic, `m-critic`: reads text only. It cannot see images. Context window: 256000 tokens.") {
		t.Fatalf("critic line missing or wrong:\n%s", got)
	}
	// The lead's own model is not a side.
	if strings.Contains(got, "m-lead") {
		t.Fatalf("unexpected content:\n%s", got)
	}
}

// An API side the catalog says nothing about falls back to the public
// model database; a model neither knows reads as unknown.
func TestSideNotesAPISideDatabaseFallback(t *testing.T) {
	s := newSideDeps(t)
	s.d.ModelInputs = func(_ context.Context, id string) (string, []enum.Modality) {
		if id == "db-model" {
			return "db-model", []enum.Modality{enum.ModalityText, enum.ModalityImage}
		}
		return "", nil
	}
	s.saveProvider(t, "gw1",
		modelWith(t, "m-lead", nil, 0),
		modelWith(t, "db-model", nil, 0),
	)
	lead, _ := valueobject.NewHarnessBinding("gw1", "m-lead")
	side, _ := valueobject.NewHarnessBinding("gw1", "db-model")
	ls, _ := valueobject.NewFusionSide(lead, "", nil)
	ss, _ := valueobject.NewFusionSide(side, "", nil)
	f := fusionWith(t, s.fusions, ls, ss)
	got, err := s.d.SideNotes(t.Context(), leadConv(t, f))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "- Sidekick, `db-model`: reads text and images.") {
		t.Fatalf("database fallback line missing:\n%s", got)
	}

	// Unknown everywhere.
	s2 := newSideDeps(t)
	s2.d.ModelInputs = func(context.Context, string) (string, []enum.Modality) { return "", nil }
	s2.saveProvider(t, "gw1",
		modelWith(t, "m-lead", nil, 0),
		modelWith(t, "mystery", nil, 0),
	)
	lead2, _ := valueobject.NewHarnessBinding("gw1", "m-lead")
	side2, _ := valueobject.NewHarnessBinding("gw1", "mystery")
	ls2, _ := valueobject.NewFusionSide(lead2, "", nil)
	ss2, _ := valueobject.NewFusionSide(side2, "", nil)
	f2 := fusionWith(t, s2.fusions, ls2, ss2)
	got2, err := s2.d.SideNotes(t.Context(), leadConv(t, f2))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got2, "- Sidekick, `mystery`: image input unknown.") {
		t.Fatalf("unknown line missing:\n%s", got2)
	}
	// An undeclared window (0) prints nothing.
	if strings.Contains(got2, "Context window") {
		t.Fatalf("undeclared window printed:\n%s", got2)
	}
}

// The database's own spelling rides the name when it differs from the
// id the side spells.
func TestSideNotesDatabaseMatchSuffix(t *testing.T) {
	s := newSideDeps(t)
	s.d.ModelInputs = func(_ context.Context, id string) (string, []enum.Modality) {
		return "claude-opus-5-6", []enum.Modality{enum.ModalityText, enum.ModalityImage}
	}
	s.saveProvider(t, "gw1",
		modelWith(t, "m-lead", nil, 0),
		modelWith(t, "opus", nil, 0),
	)
	lead, _ := valueobject.NewHarnessBinding("gw1", "m-lead")
	side, _ := valueobject.NewHarnessBinding("gw1", "opus")
	ls, _ := valueobject.NewFusionSide(lead, "", nil)
	ss, _ := valueobject.NewFusionSide(side, "", nil)
	f := fusionWith(t, s.fusions, ls, ss)
	got, err := s.d.SideNotes(t.Context(), leadConv(t, f))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "- Sidekick, `opus` (`claude-opus-5-6`): reads text and images.") {
		t.Fatalf("match suffix missing:\n%s", got)
	}
}

// A deleted provider reads as unknown, not as an error.
func TestSideNotesDeletedProvider(t *testing.T) {
	s := newSideDeps(t)
	lead, _ := valueobject.NewHarnessBinding("gw1", "m-lead")
	side, _ := valueobject.NewHarnessBinding("gone", "m-side")
	ls, _ := valueobject.NewFusionSide(lead, "", nil)
	ss, _ := valueobject.NewFusionSide(side, "", nil)
	f := fusionWith(t, s.fusions, ls, ss)
	got, err := s.d.SideNotes(t.Context(), leadConv(t, f))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "- Sidekick, `m-side`: image input unknown.") {
		t.Fatalf("deleted provider line missing:\n%s", got)
	}
}

// An agent side reads its model's inputs from the stored agent catalog
// when the agent reported them — here supportsImages false, text only.
func TestSideNotesAgentSideCatalog(t *testing.T) {
	s := newSideDeps(t)
	a, err := aggregate.NewAgent("agent1", "Fake", "/bin/true", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.agents.Save(t.Context(), &a); err != nil {
		t.Fatal(err)
	}
	if err := s.catalog.SaveCatalog(t.Context(), "agent1", drepo.AgentCatalog{
		Models: []dservice.AgentModel{
			{ID: "grp", Members: []dservice.AgentModelMember{{ID: "vision-model"}}, InputModalities: []enum.Modality{enum.ModalityText}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	lead, _ := valueobject.NewHarnessBinding("gw1", "m-lead")
	binding, err := valueobject.NewAgentBinding("agent1", "vision-model")
	if err != nil {
		t.Fatal(err)
	}
	ls, _ := valueobject.NewFusionSide(lead, "", nil)
	ss, err := valueobject.NewFusionSide(binding, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	f := fusionWith(t, s.fusions, ls, ss)
	got, err := s.d.SideNotes(t.Context(), leadConv(t, f))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "- Sidekick, `vision-model`: reads text only. It cannot see images.") {
		t.Fatalf("agent catalog line missing:\n%s", got)
	}
}

// An agent side with no model anywhere runs the agent's default, which
// NusaShell cannot name.
func TestSideNotesAgentSideDefaultModel(t *testing.T) {
	s := newSideDeps(t)
	a, err := aggregate.NewAgent("agent1", "Fake", "/bin/true", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.agents.Save(t.Context(), &a); err != nil {
		t.Fatal(err)
	}
	lead, _ := valueobject.NewHarnessBinding("gw1", "m-lead")
	binding, _ := valueobject.NewAgentBinding("agent1", "")
	ls, _ := valueobject.NewFusionSide(lead, "", nil)
	ss, _ := valueobject.NewFusionSide(binding, "", nil)
	f := fusionWith(t, s.fusions, ls, ss)
	got, err := s.d.SideNotes(t.Context(), leadConv(t, f))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "- Sidekick, the agent's default model: image input unknown.") {
		t.Fatalf("default-model line missing:\n%s", got)
	}
}

// An agent side with no bound model takes the model its session options
// pick — here the agent's own default option.
func TestSideNotesAgentSideModelFromOptions(t *testing.T) {
	s := newSideDeps(t)
	a, err := aggregate.NewAgent("agent1", "Fake", "/bin/true", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetDefaults(valueobject.ConfigSelections{{ID: "model", Value: "picked-model"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.agents.Save(t.Context(), &a); err != nil {
		t.Fatal(err)
	}
	s.d.ModelInputs = func(_ context.Context, id string) (string, []enum.Modality) {
		if id == "picked-model" {
			return "picked-model", []enum.Modality{enum.ModalityText, enum.ModalityImage}
		}
		return "", nil
	}
	lead, _ := valueobject.NewHarnessBinding("gw1", "m-lead")
	binding, _ := valueobject.NewAgentBinding("agent1", "")
	ls, _ := valueobject.NewFusionSide(lead, "", nil)
	ss, _ := valueobject.NewFusionSide(binding, "", nil)
	f := fusionWith(t, s.fusions, ls, ss)
	got, err := s.d.SideNotes(t.Context(), leadConv(t, f))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "- Sidekick, `picked-model`: reads text and images.") {
		t.Fatalf("option-picked model line missing:\n%s", got)
	}
}

// The critic's line follows the sidekick's, and a fusion without one
// carries a single line.
func TestSideNotesCriticLine(t *testing.T) {
	s := newSideDeps(t)
	lead, _ := valueobject.NewHarnessBinding("gw1", "m-lead")
	side, _ := valueobject.NewHarnessBinding("gw1", "m-side")
	critic, _ := valueobject.NewHarnessBinding("gw1", "m-critic")
	ls, _ := valueobject.NewFusionSide(lead, "", nil)
	ss, _ := valueobject.NewFusionSide(side, "", nil)
	cs, _ := valueobject.NewFusionSide(critic, "", nil)
	f := fusionWith(t, s.fusions, ls, ss)
	f.SetCritic(cs)
	got, err := s.d.SideNotes(t.Context(), leadConv(t, f))
	if err != nil {
		t.Fatal(err)
	}
	sidekickAt := strings.Index(got, "- Sidekick,")
	criticAt := strings.Index(got, "- Critic,")
	if sidekickAt < 0 || criticAt < 0 || sidekickAt > criticAt {
		t.Fatalf("lines out of order or missing:\n%s", got)
	}
	if !strings.Contains(got, "- Critic, `m-critic`: image input unknown.") {
		t.Fatalf("critic line missing:\n%s", got)
	}
}

// A room that leads no fusion — a plain room, a sidekick room, a room
// whose fusion is gone — gets "".
func TestSideNotesNonLeadRooms(t *testing.T) {
	s := newSideDeps(t)
	plain, _ := aggregate.NewConversation("plain")
	if got, err := s.d.SideNotes(t.Context(), plain); err != nil || got != "" {
		t.Fatalf("plain room = %q, %v", got, err)
	}
	sidekick, _ := aggregate.NewConversation("side")
	if err := sidekick.SetSideOf(enum.RoomSidekick, "lead"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.d.SideNotes(t.Context(), sidekick); err != nil || got != "" {
		t.Fatalf("sidekick room = %q, %v", got, err)
	}
	lead, _ := valueobject.NewHarnessBinding("gw1", "m-lead")
	side, _ := valueobject.NewHarnessBinding("gw1", "m-side")
	ls, _ := valueobject.NewFusionSide(lead, "", nil)
	ss, _ := valueobject.NewFusionSide(side, "", nil)
	f := fusionWith(t, s.fusions, ls, ss)
	orphan := leadConv(t, f)
	delete(s.fusions.m, f.ID())
	if got, err := s.d.SideNotes(t.Context(), orphan); err != nil || got != "" {
		t.Fatalf("deleted fusion = %q, %v", got, err)
	}
}

// failInspectProvider fails every Inspect with err; the rest of the port
// delegates to the embedded repository.
type failInspectProvider struct {
	drepo.Provider
	err error
}

func (p failInspectProvider) Inspect(context.Context, string) (drepo.ProviderSnapshot, error) {
	return drepo.ProviderSnapshot{}, p.err
}

// A provider whose record cannot be read does not fail the note: the line
// falls through to the model database like an undeclared model.
func TestSideNotesProviderInspectError(t *testing.T) {
	s := newSideDeps(t)
	s.saveProvider(t, "gw1",
		modelWith(t, "m-lead", nil, 0),
		modelWith(t, "m-side", nil, 0),
	)
	s.d.Providers = failInspectProvider{Provider: s.providers, err: apperror.NewInternalError("corrupt record", nil)}
	s.d.ModelInputs = func(_ context.Context, id string) (string, []enum.Modality) {
		if id == "m-side" {
			return "m-side", []enum.Modality{enum.ModalityText, enum.ModalityImage}
		}
		return "", nil
	}
	lead, _ := valueobject.NewHarnessBinding("gw1", "m-lead")
	side, _ := valueobject.NewHarnessBinding("gw1", "m-side")
	ls, _ := valueobject.NewFusionSide(lead, "", nil)
	ss, _ := valueobject.NewFusionSide(side, "", nil)
	f := fusionWith(t, s.fusions, ls, ss)
	got, err := s.d.SideNotes(t.Context(), leadConv(t, f))
	if err != nil {
		t.Fatalf("unreadable provider failed the note: %v", err)
	}
	if !strings.Contains(got, "- Sidekick, `m-side`: reads text and images.") {
		t.Fatalf("model database fallback missing:\n%s", got)
	}
}

// failCatalog fails every Catalog read; the rest delegates.
type failCatalog struct {
	drepo.AgentCatalogStore
	err error
}

func (c failCatalog) Catalog(context.Context, string) (drepo.AgentCatalog, error) {
	return drepo.AgentCatalog{}, c.err
}

// An agent catalog that cannot be read does not fail the note: the model
// database still answers.
func TestSideNotesAgentCatalogError(t *testing.T) {
	s := newSideDeps(t)
	a, err := aggregate.NewAgent("agent1", "Fake", "/bin/true", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.agents.Save(t.Context(), &a); err != nil {
		t.Fatal(err)
	}
	s.d.AgentCatalog = failCatalog{AgentCatalogStore: s.catalog, err: apperror.NewInternalError("corrupt catalog", nil)}
	s.d.ModelInputs = func(_ context.Context, id string) (string, []enum.Modality) {
		if id == "m1" {
			return "m1", []enum.Modality{enum.ModalityText}
		}
		return "", nil
	}
	lead, _ := valueobject.NewHarnessBinding("gw1", "m-lead")
	binding, err := valueobject.NewAgentBinding("agent1", "m1")
	if err != nil {
		t.Fatal(err)
	}
	ls, _ := valueobject.NewFusionSide(lead, "", nil)
	ss, err := valueobject.NewFusionSide(binding, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	f := fusionWith(t, s.fusions, ls, ss)
	got, err := s.d.SideNotes(t.Context(), leadConv(t, f))
	if err != nil {
		t.Fatalf("unreadable catalog failed the note: %v", err)
	}
	if !strings.Contains(got, "- Sidekick, `m1`: reads text only. It cannot see images.") {
		t.Fatalf("model database fallback missing:\n%s", got)
	}
}

// loadFailsAgent fails Load — the env:-reference resolution a side note
// must never run — while Inspect still answers.
type loadFailsAgent struct {
	drepo.Agent
}

func (a loadFailsAgent) Load(context.Context, string) (*aggregate.Agent, error) {
	return nil, errors.New("env:FAKEAGENTS_TOKEN is not set")
}

// A side with no bound model takes the pick from the agent's options even
// when Load would fail: SideNotes reads through Inspect.
func TestSideNotesAgentLoadFailsInspectAnswers(t *testing.T) {
	s := newSideDeps(t)
	a, err := aggregate.NewAgent("agent1", "Fake", "/bin/true", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetDefaults(valueobject.ConfigSelections{{ID: "model", Value: "picked-model"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.agents.Save(t.Context(), &a); err != nil {
		t.Fatal(err)
	}
	s.d.Agents = loadFailsAgent{Agent: s.agents}
	s.d.ModelInputs = func(_ context.Context, id string) (string, []enum.Modality) {
		if id == "picked-model" {
			return "picked-model", []enum.Modality{enum.ModalityText, enum.ModalityImage}
		}
		return "", nil
	}
	lead, _ := valueobject.NewHarnessBinding("gw1", "m-lead")
	binding, _ := valueobject.NewAgentBinding("agent1", "")
	ls, _ := valueobject.NewFusionSide(lead, "", nil)
	ss, _ := valueobject.NewFusionSide(binding, "", nil)
	f := fusionWith(t, s.fusions, ls, ss)
	got, err := s.d.SideNotes(t.Context(), leadConv(t, f))
	if err != nil {
		t.Fatalf("failed Load failed the note: %v", err)
	}
	if !strings.Contains(got, "- Sidekick, `picked-model`: reads text and images.") {
		t.Fatalf("option-picked model line missing:\n%s", got)
	}
}

// The committed head of an API fusion lead carries the sides section as
// bare text after the persona; a changed fact announces the change once
// without re-announcing anything else, and clearing the fusion announces
// the removal.
func TestFusionLeadHeadCarriesSideNotes(t *testing.T) {
	svc := &headRecordingSvc{}
	d := hydrationDeps(t, svc)
	d.Fusions = &memFusions{m: map[string]*aggregate.Fusion{}}
	// m1 is the room's model and both sides': image-capable, 128k window.
	prov, err := d.Providers.Load(t.Context(), "gw1")
	if err != nil {
		t.Fatal(err)
	}
	prov.SetModels([]entity.Model{modelWith(t, "m1", []enum.Modality{enum.ModalityText, enum.ModalityImage}, 128_000)})
	if err := d.Providers.Save(t.Context(), prov); err != nil {
		t.Fatal(err)
	}
	leadSide, _ := valueobject.NewHarnessBinding("gw1", "m1")
	sidekickSide, _ := valueobject.NewHarnessBinding("gw1", "m1")
	ls, _ := valueobject.NewFusionSide(leadSide, "", nil)
	ss, _ := valueobject.NewFusionSide(sidekickSide, "", nil)
	f := fusionWith(t, d.Fusions.(*memFusions), ls, ss)
	conv := seedRoom(t, d.Convs, "lead", "hi")
	if err := conv.SetFusion(f.ID()); err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	driver := d.Environments[enum.EnvironmentLocal]

	// Turn 1: the committed head carries the section as bare text.
	sendOn(t, t.Context(), d, "lead", "go", driver, svc)
	prompt := svc.calls[0].prompt
	if !strings.Contains(prompt, "- Sidekick, `m1`: reads text and images. Context window: 128000 tokens.") {
		t.Fatalf("head lacks the sides section:\n%s", prompt)
	}
	if strings.Contains(prompt, "# Context: sides") {
		t.Fatal("the sides section must render bare, not as a named context block")
	}

	// Turn 2, unchanged: no sides announcement.
	sendOn(t, t.Context(), d, "lead", "again", driver, svc)
	for _, r := range headSectionReminders(mustLoad(t, d.Convs, "lead")) {
		if strings.Contains(r, `"sides"`) {
			t.Fatalf("unchanged sides announced: %s", r)
		}
	}

	// Turn 3, the fact changed (m1 now text-only): exactly one changed
	// announcement, and nothing else re-announced.
	prov, err = d.Providers.Load(t.Context(), "gw1")
	if err != nil {
		t.Fatal(err)
	}
	prov.SetModels([]entity.Model{modelWith(t, "m1", []enum.Modality{enum.ModalityText}, 0)})
	if err := d.Providers.Save(t.Context(), prov); err != nil {
		t.Fatal(err)
	}
	sendOn(t, t.Context(), d, "lead", "third", driver, svc)
	var sidesReminders []string
	for _, r := range headSectionReminders(mustLoad(t, d.Convs, "lead")) {
		if strings.Contains(r, `Head section "sides" changed:`) {
			sidesReminders = append(sidesReminders, r)
		}
	}
	if len(sidesReminders) != 1 {
		t.Fatalf("sides change announcements = %d, want 1", len(sidesReminders))
	}

	// Turn 4, fusion cleared: the removal is announced.
	conv = mustLoad(t, d.Convs, "lead")
	if err := conv.SetFusion(""); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	sendOn(t, t.Context(), d, "lead", "fourth", driver, svc)
	found := false
	for _, r := range headSectionReminders(mustLoad(t, d.Convs, "lead")) {
		if strings.Contains(r, `Head section "sides" was removed.`) {
			found = true
		}
	}
	if !found {
		t.Fatal("clearing the fusion did not announce the sides removal")
	}
}

func mustLoad(t *testing.T, convs drepo.Conversation, id string) *aggregate.Conversation {
	t.Helper()
	conv, err := convs.Load(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return conv
}
