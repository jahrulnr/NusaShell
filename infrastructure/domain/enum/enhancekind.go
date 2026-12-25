package enum

// EnhanceKind is which of the owner's instruction fields a rewrite is for.
// Each kind has its own system prompt (enhance-<kind>) and its own length
// limit (aggregate.InstructionLimitOf).
type EnhanceKind string

const (
	// EnhanceKindPersona is a persona's instructions.
	EnhanceKindPersona EnhanceKind = "persona"
	// EnhanceKindProject is a project's instructions.
	EnhanceKindProject EnhanceKind = "project"
	// EnhanceKindGuard is the owner's instructions to the guard.
	EnhanceKindGuard EnhanceKind = "guard"
	// EnhanceKindContactBrief is a contact's or a group's persona brief.
	EnhanceKindContactBrief EnhanceKind = "contact-brief"
	// EnhanceKindAutomation is an automation's prompt.
	EnhanceKindAutomation EnhanceKind = "automation"
)

func (k EnhanceKind) String() string { return string(k) }

func ParseEnhanceKind(v string) (EnhanceKind, bool) {
	switch k := EnhanceKind(v); k {
	case EnhanceKindPersona, EnhanceKindProject, EnhanceKindGuard, EnhanceKindContactBrief, EnhanceKindAutomation:
		return k, true
	}
	return "", false
}
