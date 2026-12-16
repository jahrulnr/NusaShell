package repository

import "context"

// FileChunkVector is one embedded chunk of one file under an index root:
// the path and line span locate the passage, file_hash and model decide
// whether the row is still valid, and Vector is the embedding.
type FileChunkVector struct {
	Root      string
	Path      string // slash-separated, relative to Root
	StartLine int
	EndLine   int
	FileHash  string
	Model     string
	Vector    []float32
}

// FileChunkMark is one stored row's change-detection fields: the file hash
// and model its chunks were embedded under.
type FileChunkMark struct {
	FileHash string
	Model    string
}

// FileVectorStore keeps the per-folder meaning-search consent and the
// chunk vectors it unlocks, in the application database.
type FileVectorStore interface {
	// FileConsent reports the folder's consent; a missing row is off.
	FileConsent(ctx context.Context, root string) (bool, error)
	SetFileConsent(ctx context.Context, root string, enabled bool) error
	// FileChunkMarks returns each stored path's distinct (file_hash,
	// model) pairs under root — one uniform pair means the file is
	// indexed for that hash and model.
	FileChunkMarks(ctx context.Context, root string) (map[string][]FileChunkMark, error)
	// PutFileChunks inserts rows; callers delete a changed file's old
	// rows first so no stale line spans survive.
	PutFileChunks(ctx context.Context, rows []FileChunkVector) error
	// DeleteFileChunks removes every row of the given paths under root.
	DeleteFileChunks(ctx context.Context, root string, paths []string) error
	// DeleteMissingFileChunks removes rows under root whose path keep
	// does not name — files gone from the walk.
	DeleteMissingFileChunks(ctx context.Context, root string, keep map[string]bool) error
	// FileChunkVectors returns up to window of root's rows for model,
	// most recently written first.
	FileChunkVectors(ctx context.Context, root, model string, window int) ([]FileChunkVector, error)
}
