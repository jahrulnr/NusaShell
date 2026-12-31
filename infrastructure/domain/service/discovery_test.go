package service

import (
	"slices"
	"testing"
)

func TestDiscoverySkipDir(t *testing.T) {
	for _, name := range []string{
		"node_modules", "__pycache__", ".venv", "venv", ".tox",
		".mypy_cache", ".pytest_cache", ".ruff_cache", ".next", ".nuxt",
		".gradle", ".cache",
	} {
		if !DiscoverySkipDir(name) {
			t.Errorf("DiscoverySkipDir(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"src", "workspace", "go", "Templates", "Library", "AppData", "OneDrive"} {
		if DiscoverySkipDir(name) {
			t.Errorf("DiscoverySkipDir(%q) = true, want false", name)
		}
	}
}

func TestDiscoverySkipDirNames(t *testing.T) {
	names := DiscoverySkipDirNames()
	if !slices.IsSorted(names) {
		t.Fatalf("names not sorted: %v", names)
	}
	want := []string{
		"node_modules", "__pycache__", ".venv", "venv", ".tox",
		".mypy_cache", ".pytest_cache", ".ruff_cache", ".next", ".nuxt",
		".gradle", ".cache",
	}
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
}
