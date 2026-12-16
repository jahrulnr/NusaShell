package apppersona

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// memPersonas is the smallest drepo.Persona the create path touches.
type memPersonas struct{ m map[string]*aggregate.Persona }

func newMemPersonas() *memPersonas { return &memPersonas{m: map[string]*aggregate.Persona{}} }

func (s *memPersonas) List(context.Context) ([]*aggregate.Persona, error) {
	out := make([]*aggregate.Persona, 0, len(s.m))
	for _, p := range s.m {
		out = append(out, p)
	}
	return out, nil
}

func (s *memPersonas) Get(_ context.Context, id string) (*aggregate.Persona, error) {
	p, ok := s.m[id]
	if !ok {
		return nil, apperror.NewNotFoundError("persona "+id, nil)
	}
	return p, nil
}

func (s *memPersonas) Save(_ context.Context, p *aggregate.Persona, _ time.Time) error {
	s.m[p.ID()] = p
	return nil
}

func (s *memPersonas) Delete(_ context.Context, id string) error {
	delete(s.m, id)
	return nil
}

// fakeCatalogs answers every agent id with the one catalog a test names.
type fakeCatalogs struct {
	cat drepo.AgentCatalog
	err error
}

func (f fakeCatalogs) Catalog(context.Context, string) (drepo.AgentCatalog, error) {
	return f.cat, f.err
}

// offeredFixture is the negotiated catalog the control spawn-gate tests
// use: a plain row, a two-member group, and another plain row.
func offeredFixture() drepo.AgentCatalog {
	return drepo.AgentCatalog{Models: []dservice.AgentModel{
		{ID: "default[]", Name: "Default"},
		{ID: "claude-opus-5-5", Name: "claude-opus-5-5", Members: []dservice.AgentModelMember{
			{ID: "claude-opus-5-5[context=300k,effort=medium,fast=false]"},
			{ID: "claude-opus-5-5[context=300k,effort=max,fast=true]"},
		}},
		{ID: "gpt-6.2-sol", Name: "gpt-6.2-sol"},
	}}
}

func createPersonaWith(t *testing.T, app *App, model string) error {
	t.Helper()
	_, err := app.Create(context.Background(), Input{
		Name:    "Scribe",
		AgentID: "cursor",
		ModelID: model,
	})
	return err
}

// T1: a bracket id the catalog does not offer is refused at create with the
// same refusal the room spawn gate returns.
func TestPersonaCreateRefusesUnadvertisedAgentModel(t *testing.T) {
	app := New(newMemPersonas(), fakeCatalogs{cat: offeredFixture()})

	err := createPersonaWith(t, app, "claude-opus-5-5[context=999k,effort=max,fast=true]")
	if err == nil {
		t.Fatal("create with an unadvertised bracket id succeeded, want a refusal")
	}
	if got := apperror.As(err).StatusCode(); got != 400 {
		t.Fatalf("status = %d, want 400 (%v)", got, err)
	}
	if !strings.Contains(err.Error(), `the agent does not offer model "claude-opus-5-5[context=999k,effort=max,fast=true]"`) {
		t.Fatalf("refusal = %v, want the offeredModel wording naming the id", err)
	}
}

// T2: a member id of a group row is a catalog-offered id and is accepted.
func TestPersonaCreateAcceptsGroupMemberID(t *testing.T) {
	app := New(newMemPersonas(), fakeCatalogs{cat: offeredFixture()})

	member := "claude-opus-5-5[context=300k,effort=max,fast=true]"
	if err := createPersonaWith(t, app, member); err != nil {
		t.Fatalf("create with a member id = %v, want accepted", err)
	}
}

// T3: a group row id is a catalog-offered id and is accepted.
func TestPersonaCreateAcceptsGroupRowID(t *testing.T) {
	app := New(newMemPersonas(), fakeCatalogs{cat: offeredFixture()})

	if err := createPersonaWith(t, app, "claude-opus-5-5"); err != nil {
		t.Fatalf("create with a group row id = %v, want accepted", err)
	}
	if err := createPersonaWith(t, app, "gpt-6.2-sol"); err != nil {
		t.Fatalf("create with a plain row id = %v, want accepted", err)
	}
}

// T3b: a split form — base a listed row, every bracket key an option the
// agent declares — is accepted; the runtime applies the picks at send.
func TestPersonaCreateAcceptsSplitForm(t *testing.T) {
	cat := offeredFixture()
	cat.Options = []dservice.AgentOption{{ID: "effort", Category: "thought_level"}}
	app := New(newMemPersonas(), fakeCatalogs{cat: cat})

	if err := createPersonaWith(t, app, "gpt-6.2-sol[effort=high]"); err != nil {
		t.Fatalf("create with a split form = %v, want accepted", err)
	}
}

// T4: no catalog port at all is the 503 the room gate returns, not a silent
// accept.
func TestPersonaCreateRefusesWhenCatalogUnavailable(t *testing.T) {
	app := New(newMemPersonas(), nil)

	err := createPersonaWith(t, app, "gpt-6.2-sol")
	if err == nil {
		t.Fatal("create with an unavailable catalog succeeded, want a refusal")
	}
	if got := apperror.As(err).StatusCode(); got != 503 {
		t.Fatalf("status = %d, want 503 (%v)", got, err)
	}
	if !strings.Contains(err.Error(), "agent model catalog is unavailable") {
		t.Fatalf("refusal = %v, want the catalog-unavailable wording", err)
	}
}

// T5: an agent persona with no model asks for the agent's default and never
// touches the catalog.
func TestPersonaCreateWithoutModelNeedsNoCatalog(t *testing.T) {
	app := New(newMemPersonas(), nil)

	if err := createPersonaWith(t, app, ""); err != nil {
		t.Fatalf("create with no model = %v, want accepted", err)
	}
}
