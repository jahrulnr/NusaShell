package system

import (
	"path/filepath"
	"strings"
)

// RealPath resolves path to its real location — every link followed —
// and answers the cleaned result. A path that cannot be resolved keeps
// its cleaned spelling: a folder that does not exist yet still names
// where it will be.
func RealPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(path)
}

// PathWithin reports whether child is inside parent, the folder itself
// included.
func PathWithin(parent, child string) bool {
	rel, err := filepath.Rel(filepath.Clean(parent), filepath.Clean(child))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// OutermostFolders resolves every folder with RealPath and keeps only
// the outermost ones, in input order. A folder is dropped when another
// folder of the set covers it — whether the nesting shows in the
// spelling or only after links resolve — because a run that swaps a
// nested folder for a link to elsewhere must not widen the grant to the
// link's target: the spelling's own parent chain counts too, each
// step resolved, so /p/sub beside /p is dropped even when /p/sub now
// points outside.
func OutermostFolders(folders []string) []string {
	type folder struct {
		orig string
		real string
	}
	resolved := make([]folder, 0, len(folders))
	seen := make(map[string]bool, len(folders))
	for _, f := range folders {
		orig := filepath.Clean(f)
		real := RealPath(f)
		if seen[real] {
			continue
		}
		seen[real] = true
		resolved = append(resolved, folder{orig: orig, real: real})
	}
	kept := make([]string, 0, len(resolved))
	for i, f := range resolved {
		covered := false
		for j, other := range resolved {
			if i == j {
				continue
			}
			if PathWithin(other.real, f.real) {
				covered = true
				break
			}
			for ancestor := filepath.Dir(f.orig); ; ancestor = filepath.Dir(ancestor) {
				if PathWithin(other.real, RealPath(ancestor)) {
					covered = true
					break
				}
				if ancestor == filepath.Dir(ancestor) {
					break
				}
			}
			if covered {
				break
			}
		}
		if !covered {
			kept = append(kept, f.real)
		}
	}
	return kept
}
