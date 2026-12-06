package enum

import "testing"

// The matrix is exhaustive for the three kinds. A value that is none of
// them does not inherit the harness: a new kind is a change to these
// methods.
func TestRuntimeMatrix(t *testing.T) {
	type rule struct {
		name string
		fn   func(Runtime) bool
		want [3]bool // harness, agent, studio
	}
	rules := []rule{
		{"UsesProviderRoute", Runtime.UsesProviderRoute, [3]bool{true, false, false}},
		{"AcceptsProviderPicks", Runtime.AcceptsProviderPicks, [3]bool{true, false, false}},
		{"HarnessOwnsContext", Runtime.HarnessOwnsContext, [3]bool{true, false, false}},
		{"MirrorsAgentCommands", Runtime.MirrorsAgentCommands, [3]bool{false, true, false}},
		{"QueriesAgentSessionOptions", Runtime.QueriesAgentSessionOptions, [3]bool{false, true, false}},
		{"ReadsAgentLaunchEnvironment", Runtime.ReadsAgentLaunchEnvironment, [3]bool{false, true, false}},
		{"ReplaysAsAnothersWork", Runtime.ReplaysAsAnothersWork, [3]bool{false, true, false}},
		{"RequiresLocalExecution", Runtime.RequiresLocalExecution, [3]bool{false, true, true}},
		{"IsConversational", Runtime.IsConversational, [3]bool{true, true, false}},
	}
	kinds := [3]Runtime{RuntimeHarness, RuntimeAgent, RuntimeStudio}
	for _, rule := range rules {
		for i, kind := range kinds {
			if got := rule.fn(kind); got != rule.want[i] {
				t.Errorf("%s(%s) = %v, want %v", rule.name, kind, got, rule.want[i])
			}
		}
		if rule.fn(Runtime("other")) {
			t.Errorf("%s(other) = true, want false — an unknown kind inherits nothing", rule.name)
		}
	}
}

func TestRuntimeOfBinding(t *testing.T) {
	if got := RuntimeOfBinding("", ""); got != RuntimeHarness {
		t.Fatalf("empty binding = %s, want harness", got)
	}
	if got := RuntimeOfBinding("claude", ""); got != RuntimeAgent {
		t.Fatalf("agent binding = %s, want agent", got)
	}
	if got := RuntimeOfBinding("", ModelTypeImage); got != RuntimeStudio {
		t.Fatalf("studio binding = %s, want studio", got)
	}
	if got := RuntimeOfBinding("claude", ModelTypeImage); got != RuntimeStudio {
		t.Fatalf("mixed corrupt binding = %s, want studio rather than silent agent", got)
	}
}
