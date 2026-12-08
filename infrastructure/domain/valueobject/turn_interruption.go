package valueobject

import (
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// TurnInterruption is the stored outcome of a turn the harness cut: why
// it was interrupted and when. It is room state beside the terminal word,
// like TurnFailure — and for the same reason a per-room record exists at
// all: a turn cut before its reply has no assistant line to carry the
// cause. Attempted marks that an automatic resume was already tried, so
// a later reader does not start the same recovery twice.
type TurnInterruption struct {
	Cause     enum.InterruptCause
	At        time.Time
	Attempted bool
}
