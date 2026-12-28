// Package repoterminalhistory keeps the owner terminals' command history on
// disk: one folder per project (or per folder outside a project) that the
// shells write, plus the startup files that point a known shell at its own
// file. The store prepares folders and integration files only — the history
// files themselves belong to the shells.
package repoterminalhistory

import (
	"bytes"
	"embed"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

//go:embed shell/bashrc shell/zshenv
var scripts embed.FS

// Store keeps histories under one root — <storage.dir>/terminal.
type Store struct {
	root string
}

var _ drepo.TerminalHistory = (*Store)(nil)

// New keeps histories under root; the folders are made on first Open.
func New(root string) *Store { return &Store{root: root} }

// A history key names one folder under history/, so it must stay a single
// safe path segment.
var keyPattern = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// integrationFiles maps each embedded startup file to the name it is
// written under: go:embed skips dot files in directory patterns, so the
// zsh one is stored as shell/zshenv and lands as .zshenv.
var integrationFiles = []struct{ src, name string }{
	{"shell/bashrc", "bashrc"},
	{"shell/zshenv", ".zshenv"},
}

// Open readies the history named key and says where a shell finds it.
func (s *Store) Open(key string) (valueobject.TerminalHistory, error) {
	if !keyPattern.MatchString(key) {
		return valueobject.TerminalHistory{}, errors.New("invalid terminal history key")
	}
	// The shell starts in the project's folder, so a relative storage folder
	// has to be resolved here.
	root, err := filepath.Abs(s.root)
	if err != nil {
		return valueobject.TerminalHistory{}, err
	}
	dir := filepath.Join(root, "history", key)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return valueobject.TerminalHistory{}, err
	}
	integration := filepath.Join(root, "shell")
	if err := os.MkdirAll(integration, 0o700); err != nil {
		return valueobject.TerminalHistory{}, err
	}
	for _, f := range integrationFiles {
		data, err := scripts.ReadFile(f.src)
		if err != nil {
			return valueobject.TerminalHistory{}, err
		}
		if err := writeIfChanged(filepath.Join(integration, f.name), data); err != nil {
			return valueobject.TerminalHistory{}, err
		}
	}
	return valueobject.TerminalHistory{Key: key, Dir: dir, Integration: integration}, nil
}

// PruneProjects deletes the histories of projects that are not in keep.
// Histories that belong to a folder stay.
func (s *Store) PruneProjects(keep map[string]bool) error {
	entries, err := os.ReadDir(filepath.Join(s.root, "history"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "p_") || keep[e.Name()] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(s.root, "history", e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// writeIfChanged replaces path only when its bytes differ, through a temp
// file and rename so a reader never sees half a file.
func writeIfChanged(path string, data []byte) error {
	current, err := os.ReadFile(path)
	if err == nil && bytes.Equal(current, data) {
		return nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmpName, 0o600)
	}
	if err == nil {
		err = os.Rename(tmpName, path)
	}
	if err != nil {
		_ = os.Remove(tmpName)
	}
	return err
}
