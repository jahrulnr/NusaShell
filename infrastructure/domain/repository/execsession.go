package repository

import (
	"context"
	"time"
)

// ExecSession is what the next server needs to know about an exec session this
// one is running: the room that must hear how it ended, and enough to find a
// process that outlived its server.
type ExecSession struct {
	ConversationID string
	SessionID      int
	// Label is what the session was for: its description, or its command.
	Label string
	// Wake is the session's opt-in to waking the room when it ends.
	Wake bool
	// Remote marks a process on an SSH machine; PID and ProcessStart are then
	// unset, because nothing here can reach it.
	Remote bool
	PID    int
	// ProcessStart tells the recorded process from a later one that reuses
	// its PID. Empty when the host cannot say.
	ProcessStart string
	StartedAt    time.Time
}

// ExecSessions records the exec sessions that are running. A session that ends
// while its server runs leaves no record, so what a starting server finds is
// exactly what the previous one cut off.
type ExecSessions interface {
	Put(ctx context.Context, rec ExecSession) error
	// Delete forgets one session; a missing one is not an error.
	Delete(ctx context.Context, convID string, sessionID int) error
	// List answers every record, oldest first.
	List(ctx context.Context) ([]ExecSession, error)
}
