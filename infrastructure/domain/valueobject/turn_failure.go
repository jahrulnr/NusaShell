package valueobject

import "time"

// TurnFailure is the stored outcome of a turn the harness could not finish:
// the public status and message the failure carried, and when it happened.
// It is room state beside the terminal word, not an assistant reply — a
// failed turn has no answer to replay to the model. Code is the stable
// machine code when the failure named one; empty lets delivery derive it.
type TurnFailure struct {
	Status  int
	Code    string
	Message string
	At      time.Time
}
