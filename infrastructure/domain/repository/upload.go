package repository

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// StoredRef is the client-facing ref of one live upload — the shape a
// message chip and a restored queue entry carry (ADR-0006).
type StoredRef struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	Size      int64  `json:"size"`
}

// Uploads keeps files the owner attaches to a message before it is sent.
// Each upload is one file under its own id; the attachment it yields
// points at the stored bytes and pins their sha256.
type Uploads interface {
	Save(ctx context.Context, name, mediaType string, data []byte) (id string, a valueobject.Attachment, err error)
	// Get is not found, with a stable error identity, for an id that was never saved.
	Get(ctx context.Context, id string) (valueobject.Attachment, error)
	// StoredRef resolves a stored attachment URI — the file:// form this
	// store writes — back to the live upload it names. ok is false for a
	// URI outside this store or an upload that no longer exists; it is
	// the read a queue entry's draft restore needs.
	StoredRef(ctx context.Context, uri string) (ref StoredRef, ok bool, err error)
	// Read returns the stored bytes and media type; not found, with a stable
	// error identity, for an id that was never saved.
	Read(ctx context.Context, id string) (data []byte, mediaType string, err error)
	// Delete removes one stored upload — a copy a refused send made and never
	// handed over. It is idempotent: an id that no longer exists is already the
	// requested state and answers nil, which is what a cleanup path needs (a
	// retried refusal must not fail on its own earlier cleanup). An id that is
	// not an upload id at all is not found — that caller asked for the wrong thing.
	// Purging instead would take every room's files with it.
	Delete(ctx context.Context, id string) error
	// Purge removes every stored upload — called only once the rooms that
	// referenced them are gone.
	Purge(ctx context.Context) error
}

// ImportUploadResolver resolves one imported upload reference — the
// (id, file) pair an export's file:// URI named — against this store's
// own root. The source path is never dereferenced: the adapter owns the
// metadata read and the canonical local URI it answers. ok is false when
// the store does not hold that exact file under that id; a genuine
// repository failure is an error, not ok=false.
type ImportUploadResolver interface {
	ResolveImportUpload(ctx context.Context, id, file string) (a valueobject.Attachment, ok bool, err error)
}

// PinnedUploadReader reads back the stored bytes one attachment pins by
// sha256. The caller has already established that the attachment belongs
// to the current room; the implementation establishes only the validity
// and identity of the stored upload bytes — the canonical file:// URI,
// the stored metadata pin, and the digest of the bytes returned.
type PinnedUploadReader interface {
	ReadPinnedUpload(ctx context.Context, attachment valueobject.Attachment) (data []byte, err error)
}

// UploadPreviewReader reads one stored upload's verified bytes and its
// recorded name and media type by id — the owner-facing preview read. It
// establishes the same confined, pin-verified identity the pinned read
// does, never a caller-supplied path; a store that cannot serve it simply
// does not implement the port.
type UploadPreviewReader interface {
	ReadPreviewUpload(ctx context.Context, id string) (data []byte, name string, mediaType string, err error)
}
