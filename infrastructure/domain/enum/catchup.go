package enum

// CatchUp is what the agent's own history said after a turn the server lost
// sight of: whether the agent did more there than the thread holds.
type CatchUp string

const (
	// CatchUpNone means that nothing has been checked.
	CatchUpNone CatchUp = ""
	// CatchUpAdded marks work that was missing and is now in the thread.
	CatchUpAdded CatchUp = "added"
	// CatchUpCurrent marks a thread that already held everything.
	CatchUpCurrent CatchUp = "current"
	// CatchUpUnmatched marks a history that could not be lined up with the
	// thread, so nothing was added from it.
	CatchUpUnmatched CatchUp = "unmatched"
	// CatchUpUnsupported marks an agent that cannot hand its history over.
	CatchUpUnsupported CatchUp = "unsupported"
)

func (c CatchUp) String() string { return string(c) }

// ParseCatchUp reads a stored outcome. One this build does not know reads as
// not checked, which costs one more look.
func ParseCatchUp(v string) CatchUp {
	switch c := CatchUp(v); c {
	case CatchUpAdded, CatchUpCurrent, CatchUpUnmatched, CatchUpUnsupported:
		return c
	}
	return CatchUpNone
}
