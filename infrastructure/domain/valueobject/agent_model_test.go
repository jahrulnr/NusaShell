package valueobject

import (
	"slices"
	"testing"
)

func TestParseAgentModelIDSplitsCompositeWireForm(t *testing.T) {
	base, picks := ParseAgentModelID("gpt-6-luna[context=256k,reasoning_effort=high,fast=true]")
	if base != "gpt-6-luna" || len(picks) != 3 {
		t.Fatalf("base/picks = %q %#v", base, picks)
	}
	if picks[0].ID != "context" || picks[0].Value != "256k" || picks[1].ID != "reasoning_effort" || picks[1].Value != "high" || picks[2].ID != "fast" || picks[2].Value != "true" {
		t.Fatalf("picks = %#v", picks)
	}
	base, picks = ParseAgentModelID("gpt-6-luna[max]")
	if base != "gpt-6-luna" || len(picks) != 1 || picks[0].ID != "reasoning_effort" || picks[0].Value != "max" {
		t.Fatalf("bare effort = %q %#v", base, picks)
	}
	base, picks = ParseAgentModelID("gpt-6-luna")
	if base != "gpt-6-luna" || len(picks) != 0 {
		t.Fatalf("plain = %q %#v", base, picks)
	}
}

func TestSplitAgentModelID(t *testing.T) {
	declaredAll := map[string]bool{"context": true, "effort": true, "fast": true}
	cases := []struct {
		name     string
		raw      string
		declared map[string]bool
		base     string
		picks    ConfigSelections
		member   bool
	}{
		{"undeclared bracket keys make the id a member", "claude-opus-5-5[context=300k,effort=medium,fast=false]", map[string]bool{}, "claude-opus-5-5", nil, true},
		{"all keys declared splits like ParseAgentModelID", "claude-opus-5-5[context=300k,effort=medium,fast=false]", declaredAll, "claude-opus-5-5", ConfigSelections{{ID: "context", Value: "300k"}, {ID: "effort", Value: "medium"}, {ID: "fast", Value: "false"}}, false},
		{"bare token is reasoning_effort", "gpt-6.2-sol[high]", map[string]bool{"reasoning_effort": true}, "gpt-6.2-sol", ConfigSelections{{ID: "reasoning_effort", Value: "high"}}, false},
		{"undeclared bare token is a member", "gpt-6.2-sol[high]", map[string]bool{}, "gpt-6.2-sol", nil, true},
		{"1m is not an effort declaration", "opus[1m]", map[string]bool{"effort": true}, "opus", nil, true},
		{"plain id is its own group", "claude-opus-5-5", map[string]bool{}, "claude-opus-5-5", nil, false},
		{"empty brackets are no usable bracket", "default[]", map[string]bool{}, "default[]", nil, false},
		{"duplicate keys are no usable bracket", "a[context=1,context=2]", map[string]bool{}, "a[context=1,context=2]", nil, false},
		{"bare fast is the fast pick", "fast-model[fast]", map[string]bool{"fast": true}, "fast-model", ConfigSelections{{ID: "fast", Value: "true"}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base, picks, member := SplitAgentModelID(tc.raw, tc.declared)
			if base != tc.base || member != tc.member {
				t.Fatalf("base/member = %q/%v, want %q/%v", base, member, tc.base, tc.member)
			}
			if (picks == nil) != (tc.picks == nil) || !slices.Equal(picks, tc.picks) {
				t.Fatalf("picks = %#v, want %#v", picks, tc.picks)
			}
		})
	}
}

func TestDefaultAgentMember(t *testing.T) {
	members := []string{
		"claude-opus-5-5[context=300k,effort=max,fast=true]",
		"claude-opus-5-5[context=300k,effort=medium,fast=false]",
	}
	cases := []struct {
		name    string
		base    string
		current string
		members []string
		want    string
		ok      bool
	}{
		{"current member of the base wins", "claude-opus-5-5", "claude-opus-5-5[context=300k,effort=medium,fast=false]", members, "claude-opus-5-5[context=300k,effort=medium,fast=false]", true},
		{"first member when current is another group", "claude-opus-5-5", "gpt-6.2-sol[high]", members, "claude-opus-5-5[context=300k,effort=max,fast=true]", true},
		{"no members and no current", "claude-opus-5-5", "", nil, "", false},
		{"no advertised member of the base", "gpt-6.2-sol", "", []string{"claude-opus-5-5[context=300k,effort=medium,fast=false]"}, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := DefaultAgentMember(tc.base, tc.current, tc.members)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("DefaultAgentMember = %q/%v, want %q/%v", got, ok, tc.want, tc.ok)
			}
		})
	}
}
