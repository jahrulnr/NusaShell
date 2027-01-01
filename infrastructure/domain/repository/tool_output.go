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
// History answers the folder a conversation's readable past is written to,
// made when it is missing.
type ToolOutput interface {
	Reserve(ctx context.Context, conversationID, callID string) (ToolOutputSpill, error)
	Keep(ctx context.Context, conversationID, callID, mediaType string, data []byte) (valueobject.Attachment, error)
	KeepRead(ctx context.Context, conversationID, sourcePath, mediaType string, data []byte) (valueobject.Attachment, error)
	History(ctx context.Context, conversationID string) (RoomHistory, error)
}

// RoomHistory is the folder one conversation keeps its past in for agents
// that read it with their own tools. Everything in it is written from the
// stored conversation and can be written again, so the store drops it where
// keeping it would be wrong: an edit, a clear, a fork, and a backup never
// carry it on. Names are relative to the folder, with forward slashes.
type RoomHistory interface {
	Path() string
	// Names lists the files the folder holds.
	Names() ([]string, error)
	Read(name string) ([]byte, error)
	// Write replaces one file whole: a reader meets the old file or the new
	// one, never half of it.
	Write(name string, data []byte) error
	Remove(name string) error
	// Kept answers how a tool output the conversation already stores whole is
	// reached from the folder, by the name path ends in — a fork's calls still
	// name the conversation they were copied from, and the file came along.
	// "" when there is none.
	Kept(path string) string
}

type ToolOutputSpill interface {
	Reference() string
	Open() (io.WriteCloser, error)
}
