package repository

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// TicketFilter narrows one project's ticket list. Filters combine with AND.
type TicketFilter struct {
	ProjectID string // required
	Query     string // full text over title, body and comment bodies; "#12" or "12" also matches number 12
	Status    []enum.TicketStatus
	Kind      []enum.TicketKind
	Priority  []enum.TicketPriority
	Label     string
	Assignee  string // "owner", a conversation id, or "none"
	Archived  bool   // false = live only, true = archived only
	Unread    bool   // only ownerUnread
	Sort      string // "updated" (default, desc), "created" (desc), "priority" (urgent first, then updated desc), "number" (asc)
	Limit     int    // 0 = 50, max 200
	Offset    int
}

// TicketCounts summarizes one project's board. ByStatus and Unread count
// live tickets only.
type TicketCounts struct {
	Live     int                       `json:"live"`
	Archived int                       `json:"archived"`
	Unread   int                       `json:"unread"`
	ByStatus map[enum.TicketStatus]int `json:"byStatus"`
}

// TicketLocation locates one ticket by durable id inside its project.
type TicketLocation struct {
	ProjectID string
	TicketID  string
}

// Board keeps project tickets, their comments, activity, watches, and
// per-project number counters.
type Board interface {
	// CreateTicket assigns the next number of the project (numbers never reused, even after delete) and stores the ticket with its activity.
	CreateTicket(ctx context.Context, t *aggregate.Ticket, acts []entity.TicketActivity) error
	// SaveTicket replaces the stored ticket fields and appends acts, in one transaction.
	SaveTicket(ctx context.Context, t *aggregate.Ticket, acts []entity.TicketActivity) error
	GetTicket(ctx context.Context, id string) (*aggregate.Ticket, error) // aggregate.ErrTicketNotFound
	TicketByNumber(ctx context.Context, projectID string, number int) (*aggregate.Ticket, error)
	ListTickets(ctx context.Context, f TicketFilter) (tickets []aggregate.Ticket, total int, err error)
	Counts(ctx context.Context, projectID string) (TicketCounts, error)
	// AddComment stores the comment and saves the ticket (touched by NoteComment) plus its activity, in one transaction.
	AddComment(ctx context.Context, t *aggregate.Ticket, c *entity.TicketComment, act entity.TicketActivity) error
	Comments(ctx context.Context, ticketID string) ([]entity.TicketComment, error)             // oldest first
	Activity(ctx context.Context, ticketID string, limit int) ([]entity.TicketActivity, error) // newest first
	// DeleteTicket removes the ticket, comments, activity and watches; returns the file ids its comments referenced.
	DeleteTicket(ctx context.Context, id string) (fileIDs []string, err error)
	// MarkProjectDeleted records a recoverable project deletion; the counter row is created when no ticket ever existed.
	MarkProjectDeleted(ctx context.Context, projectID string, at time.Time) error
	// RestoreProject clears a project's deletion marker.
	RestoreProject(ctx context.Context, projectID string) error
	// ProjectDeletedAt answers a project's deletion time; false means live or never seen.
	ProjectDeletedAt(ctx context.Context, projectID string) (time.Time, bool, error)
	// PurgeDeletedProjects removes the whole board of projects deleted before the cutoff; returns all file ids.
	PurgeDeletedProjects(ctx context.Context, before time.Time) (fileIDs []string, err error)
	Watch(ctx context.Context, ticketID, convID string, now time.Time) error // idempotent
	Unwatch(ctx context.Context, ticketID, convID string) error              // idempotent
	Watchers(ctx context.Context, ticketID string) ([]string, error)
	// Watching lists ticket ids a conversation watches (for a thread's own view).
	Watching(ctx context.Context, convID string) ([]string, error)
	// ForgetConversation drops every watch of a deleted thread and clears its
	// assignee fields on tickets in unassignStatuses, atomically. It returns the
	// tickets whose assignee was cleared.
	ForgetConversation(ctx context.Context, convID string, unassignStatuses []enum.TicketStatus) ([]TicketLocation, error)
}
