package repobinary

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// replaceAside puts staged at path while the image at path may still be
// running. Windows locks a running executable against replacement and
// deletion but not against a rename, so the old image moves aside to
// <path>.old-<n> and the new file takes the path at once; if that second
// rename fails, the old image moves back. Images an earlier update moved
// aside are removed first, best effort: one still running stays until a
// later update removes it.
func replaceAside(staged, path string) error {
	base := filepath.Base(path) + ".old-"
	if entries, err := os.ReadDir(filepath.Dir(path)); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), base) {
				_ = os.Remove(filepath.Join(filepath.Dir(path), e.Name()))
			}
		}
	}
	aside := fmt.Sprintf("%s.old-%d", path, time.Now().UnixNano())
	if err := os.Rename(path, aside); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return os.Rename(staged, path)
		}
		return err
	}
	if err := os.Rename(staged, path); err != nil {
		_ = os.Rename(aside, path)
		return err
	}
	return nil
}
