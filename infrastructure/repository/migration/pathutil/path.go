// Package pathutil implements the migration's OS-native path confinement and
// canonicalization rules without creating files or directories.
package pathutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

func IsRoot(path string) bool {
	volume := filepath.VolumeName(path)
	rest := strings.TrimPrefix(path, volume)
	return rest == "" || rest == string(filepath.Separator)
}

// Canonical resolves an absolute path and every existing symlink/junction in
// its nearest existing ancestor. Missing leaf components are appended without
// being created.
func Canonical(path string) (string, error) {
	if path == "" {
		return "", errors.New("path is empty")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	current := abs
	var missing []string
	for {
		_, err := os.Lstat(current)
		if err == nil {
			resolved, err := filepath.EvalSymlinks(current)
			if err != nil {
				return "", err
			}
			for _, m := range slices.Backward(missing) {
				resolved = filepath.Join(resolved, m)
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", fmt.Errorf("no existing parent for %q", path)
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}

func IsWithin(root, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func PathsOverlap(a, b string) bool {
	return PathsEqual(a, b) || IsWithin(a, b) || IsWithin(b, a)
}

// SafeComponent enforces the source-directory-name rule on every host, not
// only Windows, so a plan cannot become unsafe when moved to Windows.
func SafeComponent(value string) error {
	if value == "" || value == "." || value == ".." {
		return errors.New("workspace name must be one non-empty path component")
	}
	if strings.ContainsAny(value, `/\`) || strings.ContainsRune(value, 0) {
		return errors.New("workspace name must not contain path separators or NUL")
	}
	if strings.TrimRight(value, ". ") != value {
		return errors.New("workspace name must not end in a dot or space")
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return errors.New("workspace name must not contain control characters")
		}
	}
	base := value
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	upper := strings.ToUpper(base)
	switch upper {
	case "CON", "PRN", "AUX", "NUL":
		return errors.New("workspace name is a reserved Windows device name")
	}
	if len(upper) == 4 && (strings.HasPrefix(upper, "COM") || strings.HasPrefix(upper, "LPT")) && upper[3] >= '1' && upper[3] <= '9' {
		return errors.New("workspace name is a reserved Windows device name")
	}
	return nil
}

func SafeJoin(root, relative string) (string, error) {
	if relative == "" {
		return "", errors.New("relative path is empty")
	}
	if filepath.IsAbs(relative) || filepath.VolumeName(relative) != "" || strings.ContainsRune(relative, 0) {
		return "", errors.New("relative path escapes its declared root")
	}
	clean := filepath.Clean(relative)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("relative path escapes its declared root")
	}
	joined := filepath.Join(root, clean)
	if !IsWithin(root, joined) || PathsEqual(root, joined) {
		return "", errors.New("joined path escapes its declared root")
	}
	return joined, nil
}
