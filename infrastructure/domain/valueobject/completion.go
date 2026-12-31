package valueobject

import (
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// Completion is one asynchronous finish a room has not read yet — an exit a
// producer reported outside any turn. It is data: a status line and a bounded
// detail, never words an owner wrote.
type Completion struct {
	// Source names the producer kind: "session" for a terminal session, or
	// the side room's role ("sidekick", "critic") for a fusion finish.
	Source string `json:"source"`
	// ID is the producer's handle inside that source — a session id.
	ID string `json:"id"`
	// Status says how it ended in one word a model can read ("exited", "failed").
	Status string `json:"status"`
	// Detail is the bounded human part: the exit code and the tail of output.
	Detail string `json:"detail,omitempty"`
	// At is when the producer reported it. The sidecar keeps arrival order, so a
	// process that restarts reads what waited in the order it happened.
	At time.Time `json:"at"`
	// Occurrence tells apart finishes that share one producer handle — a
	// sidekick's successive turns and parked requests all report under its
	// room id. Empty keeps the released key bytes: source and id alone.
	Occurrence string `json:"occurrence,omitempty"`
	// Quiet leaves the record for the room's next turn without spending a turn
	// on it: the owner caused this finish by stopping the room itself.
	Quiet bool `json:"quiet,omitempty"`
}

// Side reports whether a fusion side room produced the finish: Source
// carries the room's role for those ("sidekick", "critic"), so the role
// itself answers. A session's Source names no role and is never a side.
func (c Completion) Side() bool {
	return enum.RoomRole(c.Source).WorksForLead()
}

// Key is the value that identifies one finish: a producer reporting the same
// exit twice is one record, not two.
func (c Completion) Key() string {
	if c.Occurrence == "" {
		return c.Source + "\x00" + c.ID
	}
	return c.Source + "\x00" + c.ID + "\x00" + c.Occurrence
}

// CompletionReceipt is the durable evidence that one completion occurrence
// was committed to a room's history inside a reminder line. It carries
// identity only — the rendered reminder text is never parsed back.
type CompletionReceipt struct {
	Source     string `json:"source"`
	ID         string `json:"id"`
	Occurrence string `json:"occurrence,omitempty"`
}

// Key is the completion identity this receipt commits, in the same form
// Completion.Key produces.
func (r CompletionReceipt) Key() string {
	return Completion{Source: r.Source, ID: r.ID, Occurrence: r.Occurrence}.Key()
}
