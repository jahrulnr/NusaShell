package valueobject

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestParseAggregatorVariant(t *testing.T) {
	cases := []struct {
		id        string
		route     string
		canonical string
		effort    enum.Effort
		fast      bool
		ok        bool
	}{
		{"cu/claude-opus-5-5", "cu", "claude-opus-5-5", "", false, true},
		{"cu/claude-opus-5-5-high", "cu", "claude-opus-5-5", enum.EffortHigh, false, true},
		{"cursor/claude-opus-5-5-high-fast", "cursor", "claude-opus-5-5", enum.EffortHigh, true, true},
		{"cu/claude-opus-5-5-fast", "cu", "claude-opus-5-5", "", true, true},
		{"cu/claude-opus-5-5-none-fast", "cu", "claude-opus-5-5", enum.EffortNone, true, true},
		{"claude-opus-5-5-high", "", "claude-opus-5-5", enum.EffortHigh, false, true},
		{"gpt-4o-mini", "", "gpt-4o-mini", "", false, true},
		{"cu/claude-opus-5-5-max-low", "", "", "", false, false},
		{"cu/claude-opus-5-5-high-fast-low", "", "", "", false, false},
		{"openrouter/anthropic/claude-x-high", "", "", "", false, false},
		{"cu/fast", "", "", "", false, false},
		{"-high", "", "", "", false, false},
		{"", "", "", "", false, false},
		{"cu/", "", "", "", false, false},
	}
	for _, tc := range cases {
		got, ok := ParseAggregatorVariant(tc.id)
		if ok != tc.ok {
			t.Errorf("%q: ok = %v, want %v (got %+v)", tc.id, ok, tc.ok, got)
			continue
		}
		if !ok {
			continue
		}
		if got.Route != tc.route || got.Canonical != tc.canonical ||
			got.Effort != tc.effort || got.Fast != tc.fast {
			t.Errorf("%q: got %+v, want route=%q canonical=%q effort=%q fast=%v",
				tc.id, got, tc.route, tc.canonical, tc.effort, tc.fast)
		}
	}
}
