// Package repoprofile keeps the owner's profile as two Markdown files —
// user.md and soul.md — beside the config file, where the owner may also edit
// them by hand. Each is replaced atomically; an empty one is removed.
package repoprofile

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Store keeps the files in one folder. Each write is a rename of a whole
// file, so a reader sees one file's old text or its new one, and writes of
// different files never meet. The mutex serializes this process's writes so
// a compare-and-write cannot interleave with another write it observed.
type Store struct {
	dir      string
	mu       sync.Mutex
	onChange func(id string, deleted bool)
}

// New keeps the files in dir; the folder is made on the first write.
func New(dir string) *Store { return &Store{dir: dir} }

// OnChange registers the write notice; a nil fn leaves writes silent.
func (s *Store) OnChange(fn func(string, bool)) { s.onChange = fn }

func (s *Store) changed(id string, deleted bool) {
	if s.onChange != nil {
		s.onChange(id, deleted)
	}
}

var _ drepo.OwnerProfile = (*Store)(nil)

// Dir is the folder the files live in.
func (s *Store) Dir() string { return s.dir }

// Read answers both files as they are; a missing one is empty.
func (s *Store) Read(context.Context) (user, soul string, err error) {
	if user, err = s.read(valueobject.OwnerUserFile); err != nil {
		return "", "", err
	}
	if soul, err = s.read(valueobject.OwnerSoulFile); err != nil {
		return "", "", err
	}
	return user, soul, nil
}

func (s *Store) read(name string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(s.dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(raw), err
}

// Write replaces one profile file.
func (s *Store) Write(_ context.Context, name, text string) error {
	if name != valueobject.OwnerUserFile && name != valueobject.OwnerSoulFile {
		return fmt.Errorf("%q is not a profile file", name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.write(name, text); err != nil {
		return err
	}
	s.changed("", false)
	return nil
}

// WriteIfUnchanged replaces one profile file only while it still holds
// expected — the raw content a Read answered. A file that moved reports
// false and is left alone.
func (s *Store) WriteIfUnchanged(_ context.Context, name, expected, text string) (bool, error) {
	if name != valueobject.OwnerUserFile && name != valueobject.OwnerSoulFile {
		return false, fmt.Errorf("%q is not a profile file", name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.read(name)
	if err != nil {
		return false, err
	}
	if current != expected {
		return false, nil
	}
	if err := s.write(name, text); err != nil {
		return false, err
	}
	s.changed("", false)
	return true, nil
}

func (s *Store) write(name, text string) error {
	path := filepath.Join(s.dir, name)
	if text == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, name+".tmp-*")
	if err != nil {
		return err
	}
	_, err = tmp.WriteString(text + "\n")
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o600)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}
