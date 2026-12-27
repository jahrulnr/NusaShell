package repository

import (
	"context"
	"io"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ToolOutput stores conversation-owned tool output. Reserve checks the
// owner and allocates a reference for a text stream; Open creates the
// file only if output actually exceeds the in-memory budget. Keep stores
// media a tool produced (a screenshot, a generated image) and answers a
// sha256-pinned file:// attachment to it, named for its media type, so
// the model can be shown it at send time and the thread can display it.
// KeepRead stores the copy of a file the model was shown, named after the
// path it was read from: a request replays that copy for as long as the
// history holds it, so the original may change or go without moving a byte
// of what was already sent. The same bytes from the same path are one copy,
// and a file already in this conversation's store is referenced as it is.
// Transcript answers the one file a conversation's written history lives
// in: each Open replaces it whole when the writer closes, so a thread
// keeps a single current snapshot however often one is written.
type ToolOutput interface {
	Reserve(ctx context.Context, conversationID, callID string) (ToolOutputSpill, error)
	Keep(ctx context.Context, conversationID, callID, mediaType string, data []byte) (valueobject.Attachment, error)
	KeepRead(ctx context.Context, conversationID, sourcePath, mediaType string, data []byte) (valueobject.Attachment, error)
	Transcript(ctx context.Context, conversationID string) (ToolOutputSpill, error)
}

type ToolOutputSpill interface {
	Reference() string
	Open() (io.WriteCloser, error)
}
