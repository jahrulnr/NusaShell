package enum

// TurnOriginKind is the closed set of places a turn can start from: the
// web UI, a linked chat channel, a scheduled automation, or another
// NusaShell thread.
type TurnOriginKind string

const (
	TurnOriginWeb          TurnOriginKind = "web"
	TurnOriginChannel      TurnOriginKind = "channel"
	TurnOriginAutomation   TurnOriginKind = "automation"
	TurnOriginConversation TurnOriginKind = "conversation"
	TurnOriginBoard        TurnOriginKind = "board"
	// TurnOriginCompletion is a turn the server started so a room reads a
	// background completion. It carries no owner message behind it.
	TurnOriginCompletion TurnOriginKind = "completion"
	// TurnOriginEvent is a turn the harness started for the resident
	// assistant: a heartbeat tick or an operational event. Name carries the
	// event source.
	TurnOriginEvent TurnOriginKind = "event"
	// TurnOriginContinue is a turn the harness started to continue an
	// interrupted turn by itself. It carries no owner message behind it.
	TurnOriginContinue TurnOriginKind = "continue"
	// TurnOriginAgent is a run the room's agent started on its own — a
	// background task it launched finished and it woke itself. It carries
	// no owner message behind it.
	TurnOriginAgent TurnOriginKind = "agent"
)

func (k TurnOriginKind) String() string { return string(k) }

// Machine reports whether the harness or the room's own agent started the
// turn, with no message from outside behind it. Such a turn never refills
// the room's wake budget, and its text is not input waiting in the owner's
// queue. A new kind is classified here.
func (k TurnOriginKind) Machine() bool {
	switch k {
	case TurnOriginCompletion, TurnOriginEvent, TurnOriginContinue, TurnOriginAgent:
		return true
	}
	return false
}

func ParseTurnOriginKind(v string) (TurnOriginKind, bool) {
	switch k := TurnOriginKind(v); k {
	case TurnOriginWeb, TurnOriginChannel, TurnOriginAutomation, TurnOriginConversation, TurnOriginBoard, TurnOriginCompletion, TurnOriginEvent, TurnOriginContinue, TurnOriginAgent:
		return k, true
	}
	return "", false
}
