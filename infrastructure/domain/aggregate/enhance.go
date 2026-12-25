package aggregate

import (
	"fmt"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// InstructionLimit is the most text one instruction field holds, counted
// the way the field's own setter counts it.
type InstructionLimit struct {
	Max int
	// Runes counts characters; false counts bytes.
	Runes bool
}

// Fits reports whether text is within the limit.
func (l InstructionLimit) Fits(text string) bool {
	if l.Runes {
		return utf8.RuneCountInString(text) <= l.Max
	}
	return len(text) <= l.Max
}

// String names the limit for a person or a model: "4000 characters",
// "16 KB", "100000 bytes".
func (l InstructionLimit) String() string {
	if l.Runes {
		return fmt.Sprintf("%d characters", l.Max)
	}
	if l.Max%1024 == 0 {
		return fmt.Sprintf("%d KB", l.Max/1024)
	}
	return fmt.Sprintf("%d bytes", l.Max)
}

// InstructionLimitOf answers the limit of the field kind rewrites.
func InstructionLimitOf(kind enum.EnhanceKind) InstructionLimit {
	switch kind {
	case enum.EnhanceKindPersona:
		return InstructionLimit{Max: PersonaInstructionsMax}
	case enum.EnhanceKindProject:
		return InstructionLimit{Max: ProjectInstructionsMax}
	case enum.EnhanceKindGuard:
		return InstructionLimit{Max: valueobject.GuardPromptRunes, Runes: true}
	case enum.EnhanceKindContactBrief:
		return InstructionLimit{Max: contactBriefRunes, Runes: true}
	case enum.EnhanceKindAutomation:
		return InstructionLimit{Max: MaxAutomationPrompt}
	}
	return InstructionLimit{}
}
