package enum

// TurnFactResolution is how far a finished turn got toward running its
// binding: it says what the listener may conclude from the fact.
type TurnFactResolution string

const (
	// TurnFactNoneBeforeLoad means the turn ended before its room was read —
	// a canceled context before load, a load error. It is the only silent
	// case: there is no binding to count.
	TurnFactNoneBeforeLoad TurnFactResolution = "none-before-load"
	// TurnFactIntended means the room was read and the turn ended before a
	// runtime ran — a stored agent deleted, a preflight refusal, an
	// unresolved binding. The intended binding is broken or unreachable.
	TurnFactIntended TurnFactResolution = "intended"
	// TurnFactResolved means a runtime was resolved and the turn ran.
	TurnFactResolved TurnFactResolution = "resolved"
	// TurnFactFallback means a fallback model answered instead of the room's
	// binding (BL-35). The fact still names the intended binding; the
	// fallback ids say what actually answered.
	TurnFactFallback TurnFactResolution = "fallback"
)

func (r TurnFactResolution) String() string { return string(r) }

func ParseTurnFactResolution(v string) (TurnFactResolution, bool) {
	switch r := TurnFactResolution(v); r {
	case TurnFactNoneBeforeLoad, TurnFactIntended, TurnFactResolved, TurnFactFallback:
		return r, true
	}
	return "", false
}

// TurnBindingSource says where a turn's effective binding came from: the
// room's stored binding, or a pick this turn carried.
type TurnBindingSource string

const (
	TurnBindingStored   TurnBindingSource = "stored"
	TurnBindingOverride TurnBindingSource = "override"
)

func (s TurnBindingSource) String() string { return string(s) }

func ParseTurnBindingSource(v string) (TurnBindingSource, bool) {
	switch s := TurnBindingSource(v); s {
	case TurnBindingStored, TurnBindingOverride:
		return s, true
	}
	return "", false
}
