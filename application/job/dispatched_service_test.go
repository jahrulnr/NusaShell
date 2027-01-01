package job

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// serviceProvider saves one more provider beside hydrationDeps' gw1, with
// the endpoint whose billing service the test names.
func serviceProvider(t *testing.T, d Deps, id, endpoint string) {
	t.Helper()
	prov, err := aggregate.NewProvider(id, "stub", endpoint, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	m, err := entity.NewModel("m-" + id)
	if err != nil {
		t.Fatal(err)
	}
	prov.SetModels([]entity.Model{m})
	if err := d.Providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
}

// serviceSend runs one Send turn on room and returns the fact the surface
// journaled plus the turn's error.
func serviceSend(t *testing.T, d Deps) (valueobject.TurnFact, error) {
	t.Helper()
	surface := &factSurface{turnID: "t_1"}
	d.TurnSurface = surface
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), Message: "hi"}
	j.Result = make(chan error, 1)
	j.Bind("room", nil)
	_ = j.Execute(t.Context())
	return surface.last(t), <-j.Result
}

// The fact captures the resolved provider's billing service at dispatch —
// the endpoint's own classification, never a guess from name or model —
// and the dispatched binding carries it to the terminal.
func TestSendFactCapturesDispatchedService(t *testing.T) {
	for _, tc := range []struct {
		name     string
		endpoint string
		want     enum.ProviderService
	}{
		{"openai api endpoint", "https://api.openai.com/v1", enum.ServiceOpenAIAPI},
		{"chatgpt plan endpoint", "https://chatgpt.com/backend-api/codex", enum.ServiceChatGPTPlan},
		{"any other endpoint", "http://unused", enum.ServiceOther},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := hydrationDeps(t, &selectionSpy{})
			serviceProvider(t, d, "svc", tc.endpoint)
			boundRoom(t, d.Convs, "room", "svc", "m-svc")

			fact, err := serviceSend(t, d)
			if err != nil {
				t.Fatal(err)
			}
			if fact.DispatchedService != tc.want {
				t.Fatalf("DispatchedService = %q, want %q", fact.DispatchedService, tc.want)
			}
			b, ok := fact.DispatchedBinding()
			if !ok || b.Service() != tc.want {
				t.Fatalf("binding service = %q ok %v, want %q", b.Service(), ok, tc.want)
			}
		})
	}
}

// A fallback turn captures the covering provider's service — the route
// that actually answered — not the missing binding it replaced.
func TestSendFactFallbackCapturesCoveringService(t *testing.T) {
	d := hydrationDeps(t, &selectionSpy{})
	serviceProvider(t, d, "cg", "https://chatgpt.com/backend-api/codex")
	boundRoom(t, d.Convs, "room", "ghost", "m-gone")
	d.Models.Threads = config.ModelRole{Provider: "cg", Model: "m-cg"}

	fact, err := serviceSend(t, d)
	if err != nil {
		t.Fatal(err)
	}
	if fact.Resolution != enum.TurnFactFallback {
		t.Fatalf("resolution = %q, want fallback", fact.Resolution)
	}
	if fact.DispatchedService != enum.ServiceChatGPTPlan {
		t.Fatalf("DispatchedService = %q, want the cover's chatgpt_plan", fact.DispatchedService)
	}
	b, ok := fact.DispatchedBinding()
	if !ok || b.ProviderID() != "cg" || b.Service() != enum.ServiceChatGPTPlan {
		t.Fatalf("binding = %+v ok %v, want cg/chatgpt_plan", b, ok)
	}
}

// The fact carries the durable acceptance's id only from dispatch on: a
// send that ran names the input the queue recorded — the room-activity
// terminal matches the drained turn back to it — while a send refused
// before dispatch leaves it empty, so nothing names a turn that never
// ran.
func TestSendFactCarriesInputIDOnlyAfterDispatch(t *testing.T) {
	d := hydrationDeps(t, &selectionSpy{})
	serviceProvider(t, d, "svc", "http://unused")
	boundRoom(t, d.Convs, "room", "svc", "m-svc")
	surface := &factSurface{turnID: "t_1"}
	d.TurnSurface = surface
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), Message: "hi", InputID: "in_q1"}
	j.Result = make(chan error, 1)
	j.Bind("room", nil)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := surface.last(t).InputID; got != "in_q1" {
		t.Fatalf("fact.InputID = %q, want the durable acceptance in_q1", got)
	}
	<-j.Result

	// A send refused before dispatch keeps the fact's input id empty.
	d2 := hydrationDeps(t, &selectionSpy{})
	boundRoom(t, d2.Convs, "room", "ghost", "m-gone")
	surface2 := &factSurface{turnID: "t_1"}
	d2.TurnSurface = surface2
	j2 := &Send{Deps: d2, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), Message: "hi", InputID: "in_q2"}
	j2.Result = make(chan error, 1)
	j2.Bind("room", nil)
	_ = j2.Execute(t.Context())
	<-j2.Result
	if got := surface2.last(t).InputID; got != "" {
		t.Fatalf("pre-dispatch fact.InputID = %q, want empty", got)
	}
}

// An agent route has no provider endpoint to classify: the fact's service
// stays unknown and the binding reads unknown even though the field was
// never populated.
func TestAgentSendFactServiceIsUnknown(t *testing.T) {
	stub := &promptStub{}
	stub.fn = agentReply("served-model")
	d := honestDeps(t, stub)

	fact, err := agentSend(t, d, "picked-model")
	if err != nil {
		t.Fatal(err)
	}
	if fact.DispatchedService != enum.ServiceUnknown {
		t.Fatalf("DispatchedService = %q, want unknown for an agent route", fact.DispatchedService)
	}
	b, ok := fact.DispatchedBinding()
	if !ok || b.Service() != enum.ServiceUnknown {
		t.Fatalf("binding service = %q ok %v, want unknown", b.Service(), ok)
	}
}
