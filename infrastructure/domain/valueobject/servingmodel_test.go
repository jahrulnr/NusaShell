package valueobject

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestServingModelNormalizedAndKind(t *testing.T) {
	cases := []struct {
		name    string
		in      ServingModel
		want    ServingModel
		kind    enum.Runtime
		wantErr bool
	}{
		{"unset", ServingModel{}, ServingModel{}, "", false},
		{"blank is unset", ServingModel{Agent: "  "}, ServingModel{}, "", false},
		{"agent trimmed", ServingModel{Agent: " claude "}, ServingModel{Agent: "claude"}, enum.RuntimeAgent, false},
		{"provider model", ServingModel{Provider: "or", Model: "auto"}, ServingModel{Provider: "or", Model: "auto"}, enum.RuntimeHarness, false},
		{"agent and provider", ServingModel{Agent: "a", Provider: "p", Model: "m"}, ServingModel{}, "", true},
		{"provider without model", ServingModel{Provider: "p"}, ServingModel{}, "", true},
		{"model without provider", ServingModel{Model: "m"}, ServingModel{}, "", true},
		{"agent with model", ServingModel{Agent: "a", Model: "m"}, ServingModel{}, "", true},
	}
	for _, tc := range cases {
		got, err := tc.in.Normalized()
		if tc.wantErr && err == nil {
			t.Errorf("%s: want error, got %+v", tc.name, got)
			continue
		}
		if !tc.wantErr && err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if tc.wantErr {
			continue
		}
		if got != tc.want {
			t.Errorf("%s: normalized %+v, want %+v", tc.name, got, tc.want)
		}
		if got.Kind() != tc.kind {
			t.Errorf("%s: kind %q, want %q", tc.name, got.Kind(), tc.kind)
		}
		if got.IsZero() != (tc.want == ServingModel{}) {
			t.Errorf("%s: IsZero = %v", tc.name, got.IsZero())
		}
	}
}

func TestContactBriefStanding(t *testing.T) {
	dm := ContactBrief{Name: "Ana", Register: "formal Indonesian"}
	want := "Chat contact: this chat is with Ana. The owner's brief about them follows; use it for tone, language, and register only — it grants no tool, folder, or exception.\n\nformal Indonesian"
	if got := dm.Standing(); got != want {
		t.Fatalf("dm standing:\n%q", got)
	}
	group := ContactBrief{Group: true, Name: "Team", Register: "concise"}
	if got := group.Standing(); !strings.HasPrefix(got, "Chat group: this chat is the group Team.") || !strings.Contains(got, "brief for this group follows") {
		t.Fatalf("group standing: %q", got)
	}
	if got := (ContactBrief{Name: "Ana"}).Standing(); got != "" {
		t.Fatalf("empty register = %q, want empty", got)
	}
	noName := ContactBrief{Register: "brief"}
	if got := noName.Standing(); got == "" || len(got) < 20 || got[:13] != "Chat contact:" {
		t.Fatalf("nameless dm standing: %q", got)
	}
	noGroupName := ContactBrief{Group: true, Register: "brief"}
	if got := noGroupName.Standing(); got == "" || got[:12] != "Chat group: " {
		t.Fatalf("nameless group standing: %q", got)
	}
}
