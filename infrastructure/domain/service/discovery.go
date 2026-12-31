package service

import "slices"

// discoverySkipDirs are folders a workspace discovery walk never enters:
// installed dependencies and tool caches. A folder with one of these names
// is never a project or a pickable reference, and walking it is what makes
// a scan of a large root slow. One list decides for the local walk, the git
// repository scan, and the remote listing.
var discoverySkipDirs = map[string]bool{
	"node_modules": true, "__pycache__": true, ".venv": true, "venv": true, ".tox": true,
	".mypy_cache": true, ".pytest_cache": true, ".ruff_cache": true, ".next": true, ".nuxt": true,
	".gradle": true, ".cache": true,
}

// DiscoverySkipDir reports whether a directory named name is dependency or
// cache state that discovery skips.
func DiscoverySkipDir(name string) bool { return discoverySkipDirs[name] }

// DiscoverySkipDirNames lists the skipped directory names sorted, for the
// walks that build a name filter instead of asking per directory (remote
// listings).
func DiscoverySkipDirNames() []string {
	names := make([]string, 0, len(discoverySkipDirs))
	for name := range discoverySkipDirs {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
