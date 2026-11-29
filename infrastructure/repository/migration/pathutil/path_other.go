//go:build !windows

package pathutil

import (
	"path/filepath"
	"strings"
)

func PathsEqual(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b)
}

// CompareTargetPaths is case-sensitive on case-sensitive hosts. Callers that
// need to prove Windows planning can supply CompareStringOrdinal semantics.
func CompareTargetPaths(a, b string) int {
	return strings.Compare(filepath.Clean(a), filepath.Clean(b))
}
