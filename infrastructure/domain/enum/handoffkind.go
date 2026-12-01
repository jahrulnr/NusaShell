package enum

// HandoffKind says which brief of a fusion lead a sidekick line carries: the
// first one opens the sidekick's work, a next one continues it after a report,
// and an update is folded into work still running.
type HandoffKind string

const (
	HandoffFirst  HandoffKind = "first"
	HandoffNext   HandoffKind = "next"
	HandoffUpdate HandoffKind = "update"
)

func (k HandoffKind) String() string { return string(k) }

// ParseHandoffKind reads a stored kind; anything else is not a handoff.
func ParseHandoffKind(v string) (HandoffKind, bool) {
	switch k := HandoffKind(v); k {
	case HandoffFirst, HandoffNext, HandoffUpdate:
		return k, true
	}
	return "", false
}
