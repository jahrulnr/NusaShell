package enum

// Tooltype distinguishes who a tool call belongs to: the model issued it
// (origin), or an external agent ran it inside its own process and the
// application only recorded it (delegated).
type Tooltype string

const (
	// TooltypeOrigin marks a tool call that originated from the model and
	// is executed by the application.
	TooltypeOrigin Tooltype = "origin"
	// TooltypeDelegated marks a tool call an external agent ran inside its
	// own process. The application records it but never executes it.
	TooltypeDelegated Tooltype = "delegated"
)

func (t Tooltype) String() string {
	return string(t)
}

func ParseTooltype(v string) (Tooltype, bool) {
	switch t := Tooltype(v); t {
	case TooltypeOrigin, TooltypeDelegated:
		return t, true
	}
	return "", false
}
