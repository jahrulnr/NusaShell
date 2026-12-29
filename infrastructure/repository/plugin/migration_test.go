package repoplugin

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestPluginScriptModesStepShape(t *testing.T) {
	steps := FileMigrationSteps()
	if len(steps) != 1 {
		t.Fatalf("steps = %d, want 1", len(steps))
	}
	if steps[0].Version != 9 || steps[0].Name != "plugin_script_modes" || steps[0].Apply == nil {
		t.Fatalf("step = %+v", steps[0])
	}
}

// TestPluginScriptModesStepGivesShebangsTheExecBit pins ADR-0023 §9: a
// one-time step gives the owner's execute bit back to the installed files
// that start with "#!" — nothing else — never follows a symlink, touches no
// content, records the changed files as its backup, and is a no-op the second
// time.
func TestPluginScriptModesStepGivesShebangsTheExecBit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not POSIX on Windows")
	}
	ctx := context.Background()
	storage := t.TempDir()
	cache := filepath.Join(storage, "plugins", "cache", "direct", "demo", "1.0.0")
	script := writeTreeFile(t, cache, "hooks/check.sh", "#!/bin/sh\necho hi\n")
	plain := writeTreeFile(t, cache, "hooks/notes.txt", "no shebang\n")
	hashOnly := writeTreeFile(t, cache, "hooks/hash.sh", "# not a shebang\n")
	outside := t.TempDir()
	outsideScript := writeTreeFile(t, outside, "target.sh", "#!/bin/sh\n")
	if err := os.Symlink(outsideScript, filepath.Join(cache, "hooks", "link.sh")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	applied := FileMigrationSteps()[0]
	backup := t.TempDir()
	if err := applied.Apply(ctx, storage, backup); err != nil {
		t.Fatal(err)
	}
	if mode := modeOf(t, script); mode != 0o700 {
		t.Fatalf("shebang script mode = %v, want 0700", mode)
	}
	if mode := modeOf(t, plain); mode != 0o600 {
		t.Fatalf("plain file mode = %v, want 0600", mode)
	}
	if mode := modeOf(t, hashOnly); mode != 0o600 {
		t.Fatalf("'# ' file mode = %v, want 0600", mode)
	}
	if mode := modeOf(t, outsideScript); mode != 0o600 {
		t.Fatalf("the symlink was followed: target mode = %v, want 0600", mode)
	}
	if got, err := os.ReadFile(script); err != nil || string(got) != "#!/bin/sh\necho hi\n" {
		t.Fatalf("content changed: %q (%v)", got, err)
	}
	raw, err := os.ReadFile(filepath.Join(backup, "plugin-script-modes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := "plugins/cache/direct/demo/1.0.0/hooks/check.sh\n"
	if string(raw) != want {
		t.Fatalf("backup list = %q, want %q", raw, want)
	}
	// A second run finds nothing left to change and rewrites nothing.
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(backup, "plugin-script-modes.txt"), past, past); err != nil {
		t.Fatal(err)
	}
	if err := applied.Apply(ctx, storage, backup); err != nil {
		t.Fatal(err)
	}
	again, err := os.Stat(filepath.Join(backup, "plugin-script-modes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !again.ModTime().Equal(past) {
		t.Fatal("a second run rewrote the backup list")
	}
	if mode := modeOf(t, script); mode != 0o700 {
		t.Fatalf("second run changed the mode: %v", mode)
	}
}

func TestPluginScriptModesStepWithoutACacheFolder(t *testing.T) {
	ctx := context.Background()
	storage := t.TempDir()
	backup := filepath.Join(t.TempDir(), "backup")
	if err := FileMigrationSteps()[0].Apply(ctx, storage, backup); err != nil {
		t.Fatalf("a missing cache folder must be nothing to do: %v", err)
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Fatalf("a no-op step wrote a backup: %v", err)
	}
}

// TestPluginScriptModesStepSkipsWhatItCannotRead pins the rule that an
// unreadable file never stops the step: the script beside it still gets the
// bit.
func TestPluginScriptModesStepSkipsWhatItCannotRead(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("an unreadable file needs POSIX modes and a non-root user")
	}
	ctx := context.Background()
	storage := t.TempDir()
	cache := filepath.Join(storage, "plugins", "cache", "direct", "demo", "1.0.0")
	locked := writeTreeFile(t, cache, "hooks/locked.sh", "#!/bin/sh\n")
	script := writeTreeFile(t, cache, "hooks/check.sh", "#!/bin/sh\necho hi\n")
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o600) })
	if err := FileMigrationSteps()[0].Apply(ctx, storage, t.TempDir()); err != nil {
		t.Fatalf("an unreadable file stopped the step: %v", err)
	}
	if mode := modeOf(t, script); mode != 0o700 {
		t.Fatalf("readable script mode = %v, want 0700", mode)
	}
	if mode := modeOf(t, locked); mode == 0o100 {
		t.Fatalf("unreadable file was chmodded: %v", mode)
	}
}

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}
