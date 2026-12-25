package repository

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// TicketFilter narrows one project's ticket list. Filters combine with AND.
type TicketFilter struct {
	ProjectID string // required
	Query     string // full text over title, body and comment bodies; a query that is exactly a ref ("#12" or "12") returns that one ticket alone, whatever the other filters say
	Status    []enum.TicketStatus
	Kind      []enum.TicketKind
	Priority  []enum.TicketPriority
	Label     string
	Assignee  string // "owner", a conversation id, or "none"
	Archived  bool   // false = live only, true = archived only
	Unread    bool   // only ownerUnread
	Blocked   bool   // only effectively blocked tickets (manual flag or an active blocker)
	Sort      string // "updated" (default, desc), "created" (desc), "priority" (urgent first, then updated desc), "number" (asc)
	Limit     int    // 0 = 50, max 200
	Offset    int
}

// TicketQueryRef reports whether q is exactly one ticket ref — "#N" or "N",
// N a decimal integer ≥ 1 written without a leading zero — and answers N.
// Such a query resolves that one ticket whatever the other filters say;
// "#0", "00", and "#012" are not refs and take the words path.
func TicketQueryRef(q string) (int, bool) {
	q = strings.TrimPrefix(strings.TrimSpace(q), "#")
	if q == "" || q[0] == '0' {
		return 0, false
	}
	for i := 0; i < len(q); i++ {
		if q[i] < '0' || q[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(q)
	return n, err == nil && n > 0
}

// TicketQueryNumbers answers the ticket numbers a word query's numeric
// tokens name — each run of letters-and-digits-free digits is one token,
// so "#12" inside words counts as 12 — for ranking those tickets first.
// A query that is itself a ref never reaches the word path; callers check
// TicketQueryRef first.
func TicketQueryNumbers(q string) []int {
	words := strings.FieldsFunc(q, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	var out []int
	seen := map[int]bool{}
	for _, w := range words {
		n, err := strconv.Atoi(w)
		if err != nil || n < 1 || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

// TicketCounts summarizes one project's board. ByStatus and Unread count
// live tickets only.
type TicketCounts struct {
	Live     int                       `json:"live"`
	Archived int                       `json:"archived"`
	Unread   int                       `json:"unread"`
	ByStatus map[enum.TicketStatus]int `json:"byStatus"`
}

// BoardPage is the paging metadata of one ticket timeline page. Total counts
// every row the ticket has in that list; Remaining counts the rows beyond
// this page in the paging direction (seq greater for comments, smaller for
// activity).
type BoardPage struct {
	Total     int
	Remaining int
}

// TicketLocation locates one ticket by durable id inside its project.
type TicketLocation struct {
	ProjectID string
	TicketID  string
}

// Board keeps project tickets, their comments, activity, watches, and
// per-project number counters.
type Board interface {
	// CreateTicket assigns the next number of the project (numbers never reused, even after delete) and stores the ticket with its activity and — when blockerIDs is non-nil — its whole blocked-by set, in one transaction.
	CreateTicket(ctx context.Context, t *aggregate.Ticket, acts []entity.TicketActivity, blockerIDs []string, by valueobject.BoardActor, now time.Time) error
	// SaveTicket replaces the stored ticket fields and appends acts, in one transaction.
	SaveTicket(ctx context.Context, t *aggregate.Ticket, acts []entity.TicketActivity) error
	GetTicket(ctx context.Context, id string) (*aggregate.Ticket, error) // aggregate.ErrTicketNotFound
	TicketByNumber(ctx context.Context, projectID string, number int) (*aggregate.Ticket, error)
	ListTickets(ctx context.Context, f TicketFilter) (tickets []aggregate.Ticket, total int, err error)
	Counts(ctx context.Context, projectID string) (TicketCounts, error)
	// AddComment stores the comment and saves the ticket (touched by NoteComment) plus its activity, in one transaction.
	AddComment(ctx context.Context, t *aggregate.Ticket, c *entity.TicketComment, act entity.TicketActivity) error
	// GetComment reads one comment of the ticket; an unknown id or a comment
	// of another ticket answers entity.ErrTicketCommentNotFound.
	GetComment(ctx context.Context, ticketID, commentID string) (*entity.TicketComment, error)
	// SaveComment replaces a comment's body; seq and every other stored field
	// are preserved, and the FTS triggers reindex the new text.
	SaveComment(ctx context.Context, c *entity.TicketComment) error
	// DeleteComment removes one comment of the ticket; the FTS triggers drop
	// its index rows. A missing or wrong-ticket comment answers
	// entity.ErrTicketCommentNotFound.
	DeleteComment(ctx context.Context, ticketID, commentID string) error
	// Comments returns one page of a ticket's comments, oldest first: rows with
	// seq > after, at most limit (limit <= 0 returns every match). The page
	// carries the list's total and how many rows remain beyond it.
	Comments(ctx context.Context, ticketID string, after int64, limit int) ([]entity.TicketComment, BoardPage, error)
	// CommentsBefore returns one page of a ticket's comments, newest first in
	// the window: rows with seq < before, the newest such rows when before is
	// 0; the rows come back oldest first within the page. limit <= 0 returns
	// every match. The page carries the ticket's total comment count and how
	// many rows lie older than the page.
	CommentsBefore(ctx context.Context, ticketID string, before int64, limit int) ([]entity.TicketComment, BoardPage, error)
	// Activity returns one page of a ticket's activity, newest first: rows with
	// seq < before (0 starts at the newest), at most limit (limit <= 0 returns
	// every match). The page carries the list's total and how many rows remain
	// beyond it.
	Activity(ctx context.Context, ticketID string, before int64, limit int) ([]entity.TicketActivity, BoardPage, error)
	// Blockers returns the ticket's whole blocked-by link set resolved for
	// display — every linked ticket with its live number, title, and status,
	// including done and canceled ones (callers filter for display).
	Blockers(ctx context.Context, ticketID string) ([]aggregate.BlockerRef, error)
	// Blocking returns the tickets that name this ticket as a blocker — the
	// reverse links — resolved the same way.
	Blocking(ctx context.Context, ticketID string) ([]aggregate.BlockerRef, error)
	// TicketLinks reads every blocked-by link of the project at once,
	// resolved for display and grouped by the waiting ticket and by the
	// blocker — the batch read List needs instead of per-ticket queries.
	TicketLinks(ctx context.Context, projectID string) (waiting map[string][]aggregate.BlockerRef, blocking map[string][]aggregate.BlockerRef, err error)
	// SaveTicketBlockers stores the ticket, its activities, and its whole
	// blocked-by set in one transaction — the link write and the activity
	// that narrates it commit together. blockerIDs nil leaves links alone.
	SaveTicketBlockers(ctx context.Context, t *aggregate.Ticket, acts []entity.TicketActivity, blockerIDs []string, by valueobject.BoardActor, now time.Time) error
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
