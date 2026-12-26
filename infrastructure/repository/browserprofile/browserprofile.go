// Package repobrowserprofile stores the browser profile folders: each
// profile's settings, the browser data a folder holds, and the profiles of
// browsers installed on this host that can be imported from.
package repobrowserprofile

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// File is the settings file inside a profile folder.
const File = "nusashell-profile.json"

const (
	defaultProfile  = "default"
	chromiumDefault = "Default"
)

// Repository is the store of profile folders under the browser profile root.
type Repository struct {
	dir      string
	onChange func(name string, deleted bool)
}

// New returns the store for the profile root dir.
func New(dir string) *Repository { return &Repository{dir: dir} }

// OnChange registers the listener a committed write announces to; the id
// is the profile's name.
func (r *Repository) OnChange(fn func(string, bool)) { r.onChange = fn }

func (r *Repository) changed(name string, deleted bool) {
	if r.onChange != nil {
		r.onChange(name, deleted)
	}
}

// Get returns a profile's settings; a profile without a settings file has
// zero settings and ok=false.
func (r *Repository) Get(name string) (valueobject.BrowserProfileSettings, bool, error) {
	var s valueobject.BrowserProfileSettings
	raw, err := os.ReadFile(r.settingsPath(name))
	if errors.Is(err, fs.ErrNotExist) {
		return s, false, nil
	}
	if err != nil {
		return s, false, err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, false, err
	}
	return s, true, nil
}

// Put replaces a profile's settings file atomically: a crash mid-write leaves
// the previous file.
func (r *Repository) Put(name string, s valueobject.BrowserProfileSettings) error {
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	dir := r.folder(name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, File+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), r.settingsPath(name)); err != nil {
		return err
	}
	r.changed(name, false)
	return nil
}

// Names lists the profile folders holding browser data or settings, default
// excluded, in directory order.
func (r *Repository) Names() ([]string, error) {
	entries, err := os.ReadDir(r.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || e.Name() == defaultProfile || !valueobject.ValidBrowserProfileName(e.Name()) {
			continue
		}
		ok, err := r.Exists(e.Name())
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// Exists reports whether name holds browser data ("Local State") or settings.
func (r *Repository) Exists(name string) (bool, error) {
	if !valueobject.ValidBrowserProfileName(name) {
		return false, nil
	}
	if _, err := os.Stat(filepath.Join(r.folder(name), "Local State")); err == nil {
		return true, nil
	}
	_, ok, err := r.Get(name)
	return ok, err
}

// Clear empties a profile folder but keeps its settings file. A folder that
// does not exist is already empty — and announces nothing, since nothing
// was written.
func (r *Repository) Clear(name string) error {
	entries, err := os.ReadDir(r.folder(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() == File {
			continue
		}
		if err := os.RemoveAll(filepath.Join(r.folder(name), e.Name())); err != nil {
			return err
		}
	}
	r.changed(name, false)
	return nil
}

// Delete removes a profile folder with everything in it.
func (r *Repository) Delete(name string) error {
	if !valueobject.ValidBrowserProfileName(name) {
		return apperror.New(400, "a profile name is 1-32 lowercase letters, digits, - or _", nil)
	}
	dir := r.folder(name)
	if _, err := os.Stat(dir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return apperror.NewNotFoundError("browser profile "+name, err)
		}
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	r.changed(name, true)
	return nil
}

// folder is a profile's folder under the root.
func (r *Repository) folder(name string) string { return filepath.Join(r.dir, name) }

func (r *Repository) settingsPath(name string) string {
	return filepath.Join(r.folder(name), File)
}

// root is the profile root, absolute; ok is false when it cannot be resolved.
func (r *Repository) root() (string, bool) {
	abs, err := filepath.Abs(r.dir)
	return abs, err == nil
}

// sourceName is a Chromium profile folder name as the import reads it.
func sourceName(profile string) (string, error) {
	if profile == "" {
		return chromiumDefault, nil
	}
	if filepath.Base(profile) != profile || profile == "." || profile == ".." {
		return "", apperror.New(400, "profile must be a folder name in the browser's User Data", nil)
	}
	return profile, nil
}
