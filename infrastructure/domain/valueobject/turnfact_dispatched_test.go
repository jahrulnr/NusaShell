package valueobject

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// DispatchedBinding answers the route a turn actually ran — resolved or
// fallback, facts intact, a named model — and nothing else: intended,
// lost, and pre-dispatch facts report false, a fallback names the route
// that covered rather than the binding it replaced, a studio room's
// media model rides the harness kind, an agent binding names the model
// the agent reported serving with over the intended pick, and an agent
// that named neither has no dispatched route to name.
func TestTurnFactDispatchedBinding(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fact     TurnFact
		wantOK   bool
		wantKind enum.Runtime
		provider string
		agent    string
		model    string
	}{
		{
			name:     "resolved harness",
			fact:     TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeHarness, ProviderID: "p1", ModelID: "m1"},
			wantOK:   true,
			wantKind: enum.RuntimeHarness,
			provider: "p1",
			model:    "m1",
		},
		{
			name:     "resolved studio rides the harness kind",
			fact:     TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeStudio, ProviderID: "p1", ModelID: "img-1"},
			wantOK:   true,
			wantKind: enum.RuntimeHarness,
			provider: "p1",
			model:    "img-1",
		},
		{
			name:     "resolved agent with its reported model",
			fact:     TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeAgent, AgentID: "claude", ServedModelID: "sonnet-4"},
			wantOK:   true,
			wantKind: enum.RuntimeAgent,
			agent:    "claude",
			model:    "sonnet-4",
		},
		{
			name:     "resolved agent prefers the served model over the pick",
			fact:     TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeAgent, AgentID: "claude", ModelID: "picked", ServedModelID: "served"},
			wantOK:   true,
			wantKind: enum.RuntimeAgent,
			agent:    "claude",
			model:    "served",
		},
		{
			name:     "resolved agent falls back to the intended pick",
			fact:     TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeAgent, AgentID: "claude", ModelID: "picked"},
			wantOK:   true,
			wantKind: enum.RuntimeAgent,
			agent:    "claude",
			model:    "picked",
		},
		{
			name: "fallback names the route that covered",
			fact: TurnFact{Resolution: enum.TurnFactFallback, Runtime: enum.RuntimeHarness,
				ProviderID: "p-intended", ModelID: "m-intended",
				FallbackProviderID: "p-fallback", FallbackModelID: "m-fallback"},
			wantOK:   true,
			wantKind: enum.RuntimeHarness,
			provider: "p-fallback",
			model:    "m-fallback",
		},
		{
			name:     "resolved harness ignores a served model",
			fact:     TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeHarness, ProviderID: "p1", ModelID: "m1", ServedModelID: "served"},
			wantOK:   true,
			wantKind: enum.RuntimeHarness,
			provider: "p1",
			model:    "m1",
		},
		{
			name: "fallback ignores a served model",
			fact: TurnFact{Resolution: enum.TurnFactFallback, Runtime: enum.RuntimeAgent, AgentID: "claude",
				ModelID: "picked", ServedModelID: "served",
				FallbackProviderID: "p-fallback", FallbackModelID: "m-fallback"},
			wantOK:   true,
			wantKind: enum.RuntimeHarness,
			provider: "p-fallback",
			model:    "m-fallback",
		},
		{name: "intended never dispatched", fact: TurnFact{Resolution: enum.TurnFactIntended, Runtime: enum.RuntimeHarness, ProviderID: "p1", ModelID: "m1"}},
		{name: "none before load", fact: TurnFact{Resolution: enum.TurnFactNoneBeforeLoad}},
		{name: "lost facts", fact: TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeHarness, ProviderID: "p1", ModelID: "m1", FactsLost: true}},
		{name: "resolved without a model", fact: TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeHarness, ProviderID: "p1"}},
		{name: "resolved agent without a model", fact: TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeAgent, AgentID: "claude"}},
		{name: "resolved agent served model missing id", fact: TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeAgent, ServedModelID: "served"}},
		{name: "resolved harness missing provider", fact: TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeHarness, ModelID: "m1"}},
		{name: "resolved agent missing id", fact: TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeAgent, ModelID: "m1"}},
		{name: "unknown runtime", fact: TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.Runtime("other"), ProviderID: "p1", ModelID: "m1"}},
		{name: "fallback missing its route", fact: TurnFact{Resolution: enum.TurnFactFallback, Runtime: enum.RuntimeHarness, ProviderID: "p1", ModelID: "m1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, ok := tc.fact.DispatchedBinding()
			if ok != tc.wantOK {
				t.Fatalf("DispatchedBinding() ok = %v, want %v", ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if b.Kind() != tc.wantKind {
				t.Fatalf("kind = %q, want %q", b.Kind(), tc.wantKind)
			}
			if b.ProviderID() != tc.provider {
				t.Fatalf("providerId = %q, want %q", b.ProviderID(), tc.provider)
			}
			if b.AgentID() != tc.agent {
				t.Fatalf("agentId = %q, want %q", b.AgentID(), tc.agent)
			}
			gotModel := b.ModelID()
			if tc.wantKind == enum.RuntimeAgent {
				gotModel = b.AgentModel()
			}
			if gotModel != tc.model {
				t.Fatalf("model = %q, want %q", gotModel, tc.model)
			}
		})
	}
}

// The dispatched binding carries the billing service the fact captured
// at dispatch: a provider or studio route answers its own, a fallback
// answers the covering route's, an agent route has no endpoint to
// classify and reads unknown, and a fact that never recorded one reads
// unknown rather than guessing.
func TestTurnFactDispatchedBindingService(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fact    TurnFact
		wantOK  bool
		wantSvc enum.ProviderService
	}{
		{
			name:    "resolved harness keeps the dispatched service",
			fact:    TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeHarness, ProviderID: "p1", ModelID: "m1", DispatchedService: enum.ServiceChatGPTPlan},
			wantOK:  true,
			wantSvc: enum.ServiceChatGPTPlan,
		},
		{
			name:    "resolved studio keeps the dispatched service",
			fact:    TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeStudio, ProviderID: "p1", ModelID: "img-1", DispatchedService: enum.ServiceOpenAIAPI},
			wantOK:  true,
			wantSvc: enum.ServiceOpenAIAPI,
		},
		{
			name: "fallback answers the covering route's service",
			fact: TurnFact{Resolution: enum.TurnFactFallback, Runtime: enum.RuntimeHarness,
				ProviderID: "p-intended", ModelID: "m-intended",
				FallbackProviderID: "p-fallback", FallbackModelID: "m-fallback",
				DispatchedService: enum.ServiceOther},
			wantOK:  true,
			wantSvc: enum.ServiceOther,
		},
		{
			name:    "agent route has no endpoint to classify",
			fact:    TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeAgent, AgentID: "claude", ModelID: "picked", DispatchedService: enum.ServiceChatGPTPlan},
			wantOK:  true,
			wantSvc: enum.ServiceUnknown,
		},
		{
			name:    "an unrecorded service reads unknown",
			fact:    TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeHarness, ProviderID: "p1", ModelID: "m1"},
			wantOK:  true,
			wantSvc: enum.ServiceUnknown,
		},
		{
			name:   "no binding, no service",
			fact:   TurnFact{Resolution: enum.TurnFactIntended, Runtime: enum.RuntimeHarness, ProviderID: "p1", ModelID: "m1", DispatchedService: enum.ServiceOpenAIAPI},
			wantOK: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, ok := tc.fact.DispatchedBinding()
			if ok != tc.wantOK {
				t.Fatalf("DispatchedBinding() ok = %v, want %v", ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if b.Service() != tc.wantSvc {
				t.Fatalf("service = %q, want %q", b.Service(), tc.wantSvc)
			}
		})
	}
}
