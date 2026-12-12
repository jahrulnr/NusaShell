package config

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// A role names fields only; Kind is what they mean. An incomplete provider
// model names nothing, so a caller falls back instead of starting a
// runtime that cannot run.
func TestModelRoleKind(t *testing.T) {
	for name, tc := range map[string]struct {
		role ModelRole
		want enum.Runtime
	}{
		"agent":          {ModelRole{Agent: "cursor", Provider: "opencode", Model: "m"}, enum.RuntimeAgent},
		"provider model": {ModelRole{Provider: "opencode", Model: "deepseek-v4.1-flash"}, enum.RuntimeHarness},
		"provider only":  {ModelRole{Provider: "opencode"}, ""},
		"model only":     {ModelRole{Model: "deepseek-v4.1-flash"}, ""},
		"fusion only":    {ModelRole{Fusion: "pair"}, ""},
		"none":           {ModelRole{Effort: enum.EffortMax}, ""},
	} {
		if got := tc.role.Kind(); got != tc.want {
			t.Errorf("%s: Kind() = %q, want %q", name, got, tc.want)
		}
	}
}
