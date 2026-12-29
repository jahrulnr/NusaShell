package repository

import "context"

// BrowserDocument is one file a thread's browser tab serves through its
// capability host. Key is the sha256 hex of the host label — the label
// itself is never stored. Machine is the environment target the file
// lives on; "" is this computer. Dirty marks a document with unsaved
// edits the owner must not lose.
type BrowserDocument struct {
	Key            string `json:"key"`
	ConversationID string `json:"conversationId"`
	Path           string `json:"path"`
	Machine        string `json:"machine,omitempty"`
	Dirty          bool   `json:"dirty,omitempty"`
}

// BrowserDocuments is the registry of document capabilities: the whole
// list is small and rewritten on every change.
type BrowserDocuments interface {
	Load(ctx context.Context) ([]BrowserDocument, error)
	Save(ctx context.Context, docs []BrowserDocument) error
}
