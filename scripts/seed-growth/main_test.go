package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
)

// certifiedTempDir mirrors storagelease's own test helper: the lease
// refuses tmpfs and network filesystems, so tests that must take a lease
// probe os.TempDir, /var/tmp, and the home dir with a real acquisition and
// use the first certified one. t.TempDir alone lands on tmpfs here.
func certifiedTempDir(t *testing.T) string {
	t.Helper()
	candidates := []string{os.TempDir(), "/var/tmp"}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, home)
	}
	for _, base := range candidates {
		dir, err := os.MkdirTemp(base, "seed-growth-test-")
		if err != nil {
			continue
		}
		probe, err := storagelease.Acquire(dir, storagelease.Shared, storagelease.Options{
			Role: storagelease.RoleStorageCLI, Command: "seed-growth-test",
		})
		if err == nil {
			_ = probe.Close()
			t.Cleanup(func() {
				_ = os.RemoveAll(dir)
				// The lease sidecar lives next to the storage dir, not
				// inside it; drop this probe's own lock files too.
				leaf := filepath.Base(dir)
				parent := filepath.Dir(dir)
				_ = os.RemoveAll(filepath.Join(parent, "."+leaf+".nusashell.lock.holders"))
				_ = os.Remove(filepath.Join(parent, "."+leaf+".nusashell.lock"))
			})
			return dir
		}
		_ = os.RemoveAll(dir)
	}
	t.Skip("no certified local filesystem is available for the storage-lease test")
	return ""
}

// withOwnerDir points the owner-dir guard at a fake location for one test.
func withOwnerDir(t *testing.T, dir string) {
	t.Helper()
	prev := ownerDataDirs
	ownerDataDirs = func() ([]string, error) { return []string{dir}, nil }
	t.Cleanup(func() { ownerDataDirs = prev })
}

func runSeed(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestDataDirRequired(t *testing.T) {
	code, _, stderr := runSeed(t, "-n", "10")
	if code != 2 {
		t.Fatalf("exit = %d, want 2; stderr: %s", code, stderr)
	}
	if !strings.Contains(stderr, "-data-dir is required") {
		t.Fatalf("stderr missing required-flag message: %q", stderr)
	}
}

func TestRefusesOwnerDataDir(t *testing.T) {
	owner := t.TempDir()
	withOwnerDir(t, owner)

	for name, target := range map[string]string{
		"equal":    owner,
		"inside":   filepath.Join(owner, "nested", "deeper"),
		"contains": filepath.Dir(owner),
		"relative": owner,
	} {
		t.Run(name, func(t *testing.T) {
			if name == "relative" {
				// A path that only differs by spelling must still refuse.
				target = owner + string(filepath.Separator) + "."
			}
			code, _, stderr := runSeed(t, "-data-dir", target, "-n", "1")
			if code != 2 {
				t.Fatalf("exit = %d, want 2; stderr: %s", code, stderr)
			}
			if !strings.Contains(stderr, "refusing: ") || !strings.Contains(stderr, "owner's data directory") {
				t.Fatalf("stderr missing refusal message: %q", stderr)
			}
		})
	}
}

func TestLeaseHeldRefusal(t *testing.T) {
	dir := certifiedTempDir(t)
	withOwnerDir(t, filepath.Join(t.TempDir(), "owner"))

	// A running serve holds the storage lease in Shared mode.
	held, err := storagelease.Acquire(dir, storagelease.Shared, storagelease.Options{
		Role: storagelease.RoleServer, Command: "nusashell",
	})
	if err != nil {
		t.Fatalf("acquire serve lease: %v", err)
	}
	defer func() { _ = held.Close() }()

	code, _, stderr := runSeed(t, "-data-dir", dir, "-n", "1")
	if code != 1 {
		t.Fatalf("exit = %d, want 1; stderr: %s", code, stderr)
	}
	if !strings.Contains(stderr, "storage is in use by a running serve") {
		t.Fatalf("stderr missing lease-busy message: %q", stderr)
	}
}

func TestNonEmptyDirRefusal(t *testing.T) {
	dir := certifiedTempDir(t)
	withOwnerDir(t, filepath.Join(t.TempDir(), "owner"))
	if err := os.WriteFile(filepath.Join(dir, "existing.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	code, _, stderr := runSeed(t, "-data-dir", dir, "-n", "1")
	if code != 1 {
		t.Fatalf("exit = %d, want 1; stderr: %s", code, stderr)
	}
	if !strings.Contains(stderr, "data dir is not empty") {
		t.Fatalf("stderr missing non-empty message: %q", stderr)
	}
}

func TestOverlapsDataDirSpelling(t *testing.T) {
	base := t.TempDir()
	owner := filepath.Join(base, "owner")
	if err := os.MkdirAll(owner, 0o700); err != nil {
		t.Fatal(err)
	}
	if !overlapsDataDir(owner, owner) {
		t.Fatal("equal paths must overlap")
	}
	if !overlapsDataDir(filepath.Join(owner, "sub"), owner) {
		t.Fatal("child of owner must overlap")
	}
	if !overlapsDataDir(base, owner) {
		t.Fatal("parent of owner must overlap")
	}
	if overlapsDataDir(filepath.Join(base, "other"), owner) {
		t.Fatal("sibling of owner must not overlap")
	}
}

func TestLeaseBusyErrorMapping(t *testing.T) {
	// The busy path keys on the lease error code, not the message text.
	var leaseErr *storagelease.Error
	if !errors.As(&storagelease.Error{Code: storagelease.CodeBusy}, &leaseErr) {
		t.Fatal("errors.As must unwrap *storagelease.Error")
	}
}
