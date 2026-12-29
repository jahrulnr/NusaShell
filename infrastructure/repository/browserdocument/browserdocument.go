// Package repobrowserdocument stores the document capabilities a
// thread's browser tabs hold: one JSON document
// <dir>/browser-documents.json, written atomically, the newest 200
// records kept. The file is new — there is no released shape to
// migrate.
package repobrowserdocument

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// keep is the record cap: the list is rewritten whole on every change,
// so only the newest tail survives.
const keep = 200

type Store struct{ path string }

// New returns the store rooted at dir; the document file is created on
// the first save.
func New(dir string) (drepo.BrowserDocuments, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	return &Store{path: filepath.Join(abs, "browser-documents.json")}, nil
}

func (s *Store) Load(ctx context.Context) ([]drepo.BrowserDocument, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var docs []drepo.BrowserDocument
	if err := json.Unmarshal(raw, &docs); err != nil {
		return nil, err
	}
	return docs, nil
}

func (s *Store) Save(ctx context.Context, docs []drepo.BrowserDocument) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(docs) > keep {
		docs = docs[len(docs)-keep:]
	}
	if docs == nil {
		docs = []drepo.BrowserDocument{}
	}
	raw, err := json.Marshal(docs)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".browser-documents-*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(raw)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), s.path)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return werr
	}
	return nil
}
