package appcontrol

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakePersonas holds the personas a test names, in order.
type fakePersonas []*aggregate.Persona

func (f fakePersonas) List(context.Context) ([]*aggregate.Persona, error) { return f, nil }
func (f fakePersonas) Get(_ context.Context, id string) (*aggregate.Persona, error) {
	for _, p := range f {
		if p.ID() == id {
			return p, nil
		}
	}
	return nil, apperror.NewNotFoundError("persona "+id, nil)
}
func (f fakePersonas) Save(context.Context, *aggregate.Persona, time.Time) error { return nil }
func (f fakePersonas) Delete(context.Context, string) error                      { return nil }

func personaFixture(t *testing.T) fakePersonas {
	t.Helper()
	def, _ := aggregate.NewPersona(aggregate.DefaultPersonaID, "Default", time.Time{})
	plain, _ := aggregate.NewPersona("writer", "Writer", time.Now())
	_ = plain.SetDescription("Drafts and edits prose")
	planner, _ := aggregate.NewPersona("persona_plan", "Planner", time.Now())
	b, _ := valueobject.NewAgentBinding("claude", "opus")
	if err := planner.SetDefaults(b, "", "", valueobject.ConfigSelections{{ID: "mode", Value: "plan"}}); err != nil {
		t.Fatal(err)
	}
	fast, _ := aggregate.NewPersona("persona_fast", "Fast", time.Now())
	h, _ := valueobject.NewHarnessBinding("router", "m2")
	if err := fast.SetDefaults(h, enum.EffortLow, "groq", nil); err != nil {
		t.Fatal(err)
	}
	return fakePersonas{def, plain, planner, fast}
}

// A spawn names a persona by id or name. With no runtime of its own it runs on
// the model the persona brings, with the picks riding it; a persona that
// brings none falls to the owner's thread default; a named runtime wins over it.
func TestSpawnRunsThePersona(t *testing.T) {
	app, _, turns := setup(t)
	app.personas = personaFixture(t)
	app.models = negotiatedCatalog{models: map[string][]dservice.AgentModel{"claude": {{ID: "opus", Current: true}}}}
	ctx := context.Background()

	if _, err := app.Spawn(ctx, "c_self", SpawnInput{Prompt: "plan it", Persona: "planner"}); err != nil {
		t.Fatal(err)
	}
	r := <-turns.runs
	if r.opts.Persona != "persona_plan" || r.agent != "claude" || r.model != "opus" || r.provider != "" {
		t.Fatalf("persona run = %+v", r)
	}
	if mode, _ := r.opts.AgentOptions.Value("mode"); mode != "plan" {
		t.Fatalf("agent options = %v, want the persona's mode", r.opts.AgentOptions)
	}

	if _, err := app.Spawn(ctx, "c_self", SpawnInput{Prompt: "quick", Persona: "persona_fast"}); err != nil {
		t.Fatal(err)
	}
	r = <-turns.runs
	if r.provider != "router" || r.model != "m2" || r.opts.Effort != enum.EffortLow || r.opts.Upstream != "groq" || r.agent != "" {
		t.Fatalf("provider persona run = %+v", r)
	}

	// A persona that brings no binding falls through to the owner's thread
	// default — here a provider pair distinct from the caller's own runtime.
	app.UseThreadDefault(func() (ThreadDefault, error) {
		return ThreadDefault{Provider: "defp", Model: "defm"}, nil
	})
	if _, err := app.Spawn(ctx, "c_self", SpawnInput{Prompt: "write", Persona: "writer"}); err != nil {
		t.Fatal(err)
	}
	r = <-turns.runs
	if r.opts.Persona != "writer" || r.provider != "defp" || r.model != "defm" {
		t.Fatalf("a persona without a model kept the caller's runtime? %+v", r)
	}

	if _, err := app.Spawn(ctx, "c_self", SpawnInput{Prompt: "plan on codex", Persona: "persona_plan", Agent: "codex"}); err != nil {
		t.Fatal(err)
	}
	r = <-turns.runs
	if r.agent != "codex" || r.model != "" || len(r.opts.AgentOptions) != 0 || r.opts.Persona != "persona_plan" {
		t.Fatalf("a named runtime must win over the persona's: %+v", r)
	}
}

func TestSpawnRefusesAnUnknownPersonaNamingTheRest(t *testing.T) {
	app, _, turns := setup(t)
	app.personas = personaFixture(t)
	_, err := app.Spawn(context.Background(), "c_self", SpawnInput{Prompt: "go", Persona: "nobody"})
	if apperror.As(err).StatusCode() != 400 || !strings.Contains(err.Error(), "persona_plan (Planner)") {
		t.Fatalf("unknown persona = %v, want 400 naming the personas", err)
	}
	select {
	case r := <-turns.runs:
		t.Fatalf("a refused persona started a turn: %+v", r)
	default:
	}
}

func TestPersonasListsWhatEachBrings(t *testing.T) {
	app, _, _ := setup(t)
	app.personas = personaFixture(t)
	rows, err := app.Personas(context.Background(), "c_self", "")
	if err != nil || len(rows) != 4 {
		t.Fatalf("personas = %v, %v", rows, err)
	}
	if _, ok := rows[1]["brings"]; ok {
		t.Fatalf("a persona without a model brings nothing: %v", rows[1])
	}
	brings := rows[2]["brings"].(map[string]any)
	if brings["agent"] != "claude" || brings["model"] != "opus" {
		t.Fatalf("planner brings %v", brings)
	}
	brings = rows[3]["brings"].(map[string]any)
	if brings["provider"] != "router" || brings["effort"] != enum.EffortLow || brings["upstream"] != "groq" {
		t.Fatalf("fast brings %v", brings)
	}
	if rows, _ := app.Personas(context.Background(), "c_self", "prose"); len(rows) != 1 || rows[0]["id"] != "writer" {
		t.Fatalf("query by description = %v", rows)
	}
}
