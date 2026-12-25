package valueobject

import (
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// UserInput is one user submission — send, queue, or in-flight steer —
// as a single unit: text plus the selections, uploads, and live-page marks.
// The three commands differ only in when the input runs; the payload is the same.
type UserInput struct {
	Text        string
	References  []Reference
	Attachments []Attachment
	Annotations []Annotation
	// Relay is the provenance of a prompt another thread sent into this room:
	// the sender's record, never text inside the body. A steered relay carries
	// it so the line the turn folds is born with its provenance, and a reader
	// renders the head from data.
	Relay *Relay
	// Event is the provenance of a system event the harness delivered to the
	// resident assistant. Like a relay, it is accepted with a stored line
	// before delivery, so steer, queue, and follow-up carry one record.
	Event *SystemEvent
	// Handoff is the provenance of a brief a fusion lead handed its sidekick:
	// another thread's words, accepted with a stored line before delivery like
	// a relay, so the room draws the lead's handoff and never an owner line.
	Handoff *Handoff
	// Chat is the provenance of a message a linked chat delivered — channel,
	// group sender, owner recognition, reply quote. It is not accepted ahead
	// of delivery: the line it rides is the owner's ordinary input, written
	// wherever the input runs.
	Chat *ChatSource
	// InputID is the submitting request's id when the transport issued one —
	// a steer's requestId, or the durable acceptance id an accepted input
	// carries. It rides into the stored line as provenance; the join key a
	// folded steer is found by is the steer part's SteerInput, the folded
	// record's message id.
	InputID string
	// Origin is where these words came from — web, channel, automation,
	// conversation, board, or event — when it differs from the turn's own.
	// "" = unknown, and an unknown origin is never counted as the owner's
	// own chat.
	Origin enum.TurnOriginKind
}

// Recorded reports whether the input carries provenance its accepting room
// must write as one line before delivery — a relay, a system event, or a
// lead's handoff. Such an input is never folded as a fresh owner line.
func (u UserInput) Recorded() bool { return u.Relay != nil || u.Event != nil || u.Handoff != nil }

// Empty reports whether the input carries nothing — no text, uploads,
// or marks. An empty submission would mint an empty room and
// burn a turn on nothing, so transports reject it.
func (u UserInput) Empty() bool {
	return strings.TrimSpace(u.Text) == "" && len(u.Attachments) == 0 && len(u.Annotations) == 0
}
