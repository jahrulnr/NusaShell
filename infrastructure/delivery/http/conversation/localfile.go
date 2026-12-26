package conversation

import (
	"errors"
	"strings"
)

// localPath reads what a thread links to as a path on the machine the
// thread works on. The application expands it there (a file: URL, a
// leading ~).
func localPath(raw string) (string, error) {
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "", errors.New("a file path is required")
	}
	isURL := strings.HasPrefix(strings.ToLower(raw), "file:")
	if !isURL && strings.Contains(raw, "://") {
		return "", errors.New("expected a local file path")
	}
	if isURL {
		// A "#" is a filename character in what agents hand over, not a
		// fragment marker; encode it so the URL step keeps it.
		raw = strings.ReplaceAll(raw, "#", "%23")
	}
	return raw, nil
}
