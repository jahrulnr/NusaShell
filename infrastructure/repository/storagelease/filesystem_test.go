package storagelease

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNearestExistingReturnsExistingPath(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "child")
	if err := os.Mkdir(existing, 0o700); err != nil {
		t.Fatal(err)
	}
	got, err := nearestExisting(existing + string(filepath.Separator) + ".")
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Clean(existing) {
		t.Fatalf("nearestExisting(existing) = %q, want %q", got, filepath.Clean(existing))
	}
}

func TestNearestExistingClimbsMissingDirectories(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing", "deeper", "storage")
	got, err := nearestExisting(missing)
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Clean(dir) {
		t.Fatalf("nearestExisting(missing) = %q, want existing parent %q", got, dir)
	}
}

func TestNearestExistingReportsUnstatablePath(t *testing.T) {
	invalid := "bad\x00path"
	_, err := nearestExisting(invalid)
	if err == nil {
		t.Fatal("nearestExisting accepted a path that cannot be statted")
	}
	if !strings.Contains(err.Error(), "stat nearest existing component") {
		t.Fatalf("nearestExisting error = %q, want stat context", err)
	}
}
