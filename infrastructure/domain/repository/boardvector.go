package repository

import (
	"context"
	"time"
)

// BoardTicketVector is one indexed board ticket: the embedding of the
// ticket's "title\nbody" text. The row's Model decides validity — a row for
// another model is re-embedded.
type BoardTicketVector struct {
	TicketID  string
	Model     string
	Vector    []float32
	UpdatedAt time.Time
}

// BoardTicketRef is the live-ticket text the indexer embeds and the sweep
// walks: identity, owning project, and the indexed fields.
type BoardTicketRef struct {
	ID        string
	ProjectID string
	Title     string
	Body      string
}

// BoardVectorStore persists ticket embeddings for board meaning search.
// Ticket reads join board_tickets so archived and deleted tickets never
// surface: BoardTicket and LiveBoardTickets answer live rows only, and
// BoardTicketVectors scans vectors of live tickets only.
type BoardVectorStore interface {
	// PutBoardTicketVectors upserts rows by ticket_id.
	PutBoardTicketVectors(ctx context.Context, rows []BoardTicketVector) error
	// BoardTicketVector returns one ticket's stored vector, if any.
	BoardTicketVector(ctx context.Context, ticketID string) (BoardTicketVector, bool, error)
	// BoardTicketVectors returns the vectors for model over live tickets;
	// projectID scopes to one project, "" scans every project.
	BoardTicketVectors(ctx context.Context, model, projectID string) ([]BoardTicketVector, error)
	// UnindexedBoardTicketCount returns how many live tickets have no
	// vector row for model — the periodic sweep's cheap gate.
	UnindexedBoardTicketCount(ctx context.Context, model string) (int, error)
	// DeleteBoardTicketVector drops one ticket's row.
	DeleteBoardTicketVector(ctx context.Context, ticketID string) error
	// DeleteStaleBoardTicketVectors drops rows whose model differs from the
	// current one.
	DeleteStaleBoardTicketVectors(ctx context.Context, model string) error
	// BoardTicket returns one live ticket's index text; ok is false when the
	// ticket is missing or archived.
	BoardTicket(ctx context.Context, ticketID string) (BoardTicketRef, bool, error)
	// LiveBoardTickets lists every live ticket's index text, all projects.
	LiveBoardTickets(ctx context.Context) ([]BoardTicketRef, error)
}
