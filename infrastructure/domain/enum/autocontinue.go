package enum

// AutoContinue is a room's pick for resuming a turn the harness cut:
// inherit follows the server default, on and off override it. The zero
// value is inherit — a room that never picked reads the global setting.
type AutoContinue string

const (
	// AutoContinueInherit defers to the server's autoContinue setting.
	AutoContinueInherit AutoContinue = "inherit"
	// AutoContinueOn resumes interrupted turns in this room.
	AutoContinueOn AutoContinue = "on"
	// AutoContinueOff never resumes interrupted turns in this room.
	AutoContinueOff AutoContinue = "off"
)

func (a AutoContinue) String() string {
	return string(a)
}

func ParseAutoContinue(v string) (AutoContinue, bool) {
	switch a := AutoContinue(v); a {
	case AutoContinueInherit, AutoContinueOn, AutoContinueOff:
		return a, true
	}
	return "", false
}
