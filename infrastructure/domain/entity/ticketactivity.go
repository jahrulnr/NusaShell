package entity

import (
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// TicketActivity is one visible change on a ticket. Field names the field
// for field edits; From and To carry its previous and new value when that
// value is short enough to show.
type TicketActivity struct {
	TicketID string
	Actor    valueobject.BoardActor
	Kind     enum.TicketActivityKind
	Field    string
	From     string
	To       string
	At       time.Time
	// Seq is the storage row's sequence — the paging cursor activity pages
	// hand back. Repository hydration only; zero on activity the domain made.
	Seq int64
}
