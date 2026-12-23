package aggregate

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestInstructionLimitOf(t *testing.T) {
	cases := []struct {
		kind  enum.EnhanceKind
		limit InstructionLimit
		name  string
	}{
		{enum.EnhanceKindPersona, InstructionLimit{Max: PersonaInstructionsMax}, "16 KB"},
		{enum.EnhanceKindProject, InstructionLimit{Max: ProjectInstructionsMax}, "16 KB"},
		{enum.EnhanceKindGuard, InstructionLimit{Max: valueobject.GuardPromptRunes, Runes: true}, "4000 characters"},
		{enum.EnhanceKindContactBrief, InstructionLimit{Max: contactBriefRunes, Runes: true}, "2000 characters"},
		{enum.EnhanceKindAutomation, InstructionLimit{Max: MaxAutomationPrompt}, "100000 bytes"},
	}
	for _, c := range cases {
		limit := InstructionLimitOf(c.kind)
		if limit != c.limit {
			t.Errorf("InstructionLimitOf(%q) = %+v, want %+v", c.kind, limit, c.limit)
		}
		if got := limit.String(); got != c.name {
			t.Errorf("InstructionLimitOf(%q).String() = %q, want %q", c.kind, got, c.name)
		}
	}
}

func TestInstructionLimitFits(t *testing.T) {
	for _, kind := range []enum.EnhanceKind{
		enum.EnhanceKindPersona, enum.EnhanceKindProject, enum.EnhanceKindGuard,
		enum.EnhanceKindContactBrief, enum.EnhanceKindAutomation,
	} {
		limit := InstructionLimitOf(kind)
		unit := "x"
		if limit.Runes {
			// A multi-byte character: rune count and byte count differ.
			unit = "é"
		}
		at := strings.Repeat(unit, limit.Max)
		over := at + unit
		if !limit.Fits(at) {
			t.Errorf("%s: text at the limit does not fit", kind)
		}
		if limit.Fits(over) {
			t.Errorf("%s: text one unit over the limit fits", kind)
		}
	}
}

func TestInstructionLimitOfUnknownIsZero(t *testing.T) {
	limit := InstructionLimitOf(enum.EnhanceKind("bogus"))
	if limit.Fits("x") {
		t.Fatal("an unknown kind's zero limit fit non-empty text")
	}
}
