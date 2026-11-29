package storagelease

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// nearestExisting returns the closest path component that exists on disk.
// The input is already platform-normalized by callers; this helper only cleans
// it and climbs parents without resolving symlinks or altering Linux path
// semantics.
func nearestExisting(path string) (string, error) {
	cur := filepath.Clean(path)
	for {
		if _, err := os.Lstat(cur); err == nil {
			return cur, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("stat nearest existing component of %q: %w", path, err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", fmt.Errorf("no existing filesystem ancestor for %q", path)
		}
		cur = parent
	}
}
