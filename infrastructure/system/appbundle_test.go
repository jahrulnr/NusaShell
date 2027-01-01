package system

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// appPathFor returns an app path under a fresh temp dir and the directory
// the update stages beside it.
func appPathFor(t *testing.T) (appPath, parent string) {
	t.Helper()
	appPath = filepath.Join(t.TempDir(), "Applications", "NusaShell.app")
	return appPath, filepath.Dir(appPath)
}

func writeMarker(t *testing.T, appPath, value string) {
	t.Helper()
	marker := filepath.Join(appPath, "Contents", "marker")
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte(value), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readMarker(t *testing.T, appPath string) string {
	t.Helper()
	out, err := os.ReadFile(filepath.Join(appPath, "Contents", "marker"))
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// leftovers lists the update temp dirs and .old bundles a replace must not
// leave in the app bundle's parent.
func leftovers(t *testing.T, parent string) []string {
	t.Helper()
	var found []string
	for _, pattern := range []string{".nusashell-desktop-update-*", "*.old"} {
		matches, err := filepath.Glob(filepath.Join(parent, pattern))
		if err != nil {
			t.Fatal(err)
		}
		found = append(found, matches...)
	}
	return found
}

// unpackBundle is the fake unpack: it writes <dir>/NusaShell.app with marker
// "new".
func unpackBundle(t *testing.T) func(zipPath, dir string) error {
	return func(_, dir string) error {
		writeMarker(t, filepath.Join(dir, "NusaShell.app"), "new")
		return nil
	}
}

type swapCalls struct {
	quit, kill, open int
}

func fastSwap() bundleSwap {
	return bundleSwap{poll: time.Millisecond, quitWait: 5 * time.Millisecond, killWait: 50 * time.Millisecond}
}

func TestReplaceNotRunning(t *testing.T) {
	appPath, parent := appPathFor(t)
	writeMarker(t, appPath, "old")
	calls := &swapCalls{}
	s := fastSwap()
	s.unpack = unpackBundle(t)
	s.running = func() (bool, error) { return false, nil }
	s.quit = func() { calls.quit++ }
	s.kill = func() { calls.kill++ }
	s.open = func() error { calls.open++; return nil }

	if err := s.replace("archive.zip", appPath); err != nil {
		t.Fatal(err)
	}
	if got := readMarker(t, appPath); got != "new" {
		t.Fatalf("marker = %q, want new", got)
	}
	if calls.quit != 0 || calls.kill != 0 || calls.open != 0 {
		t.Fatalf("quit/kill/open = %d/%d/%d, want 0/0/0", calls.quit, calls.kill, calls.open)
	}
	if left := leftovers(t, parent); len(left) != 0 {
		t.Fatalf("leftovers: %v", left)
	}
}

func TestReplaceQuitsAfterQuit(t *testing.T) {
	appPath, _ := appPathFor(t)
	writeMarker(t, appPath, "old")
	calls := &swapCalls{}
	running := true
	s := fastSwap()
	s.unpack = unpackBundle(t)
	s.running = func() (bool, error) { return running, nil }
	s.quit = func() { calls.quit++; running = false }
	s.kill = func() { calls.kill++ }
	s.open = func() error { calls.open++; return nil }

	if err := s.replace("archive.zip", appPath); err != nil {
		t.Fatal(err)
	}
	if got := readMarker(t, appPath); got != "new" {
		t.Fatalf("marker = %q, want new", got)
	}
	if calls.quit != 1 || calls.kill != 0 || calls.open != 1 {
		t.Fatalf("quit/kill/open = %d/%d/%d, want 1/0/1", calls.quit, calls.kill, calls.open)
	}
}

func TestReplaceDiesOnKill(t *testing.T) {
	appPath, _ := appPathFor(t)
	writeMarker(t, appPath, "old")
	calls := &swapCalls{}
	running := true
	s := fastSwap()
	s.unpack = unpackBundle(t)
	s.running = func() (bool, error) { return running, nil }
	s.quit = func() { calls.quit++ } // ignored: app does not quit
	s.kill = func() { calls.kill++; running = false }
	s.open = func() error { calls.open++; return nil }

	if err := s.replace("archive.zip", appPath); err != nil {
		t.Fatal(err)
	}
	if got := readMarker(t, appPath); got != "new" {
		t.Fatalf("marker = %q, want new", got)
	}
	if calls.quit != 1 || calls.kill != 1 || calls.open != 1 {
		t.Fatalf("quit/kill/open = %d/%d/%d, want 1/1/1", calls.quit, calls.kill, calls.open)
	}
}

func TestReplaceNeverExits(t *testing.T) {
	appPath, parent := appPathFor(t)
	writeMarker(t, appPath, "old")
	calls := &swapCalls{}
	s := fastSwap()
	s.unpack = unpackBundle(t)
	s.running = func() (bool, error) { return true, nil }
	s.quit = func() { calls.quit++ }
	s.kill = func() { calls.kill++ }
	s.open = func() error { calls.open++; return nil }

	err := s.replace("archive.zip", appPath)
	if err == nil || err.Error() != "NusaShell Desktop did not quit, so it was not replaced" {
		t.Fatalf("error = %v", err)
	}
	if got := readMarker(t, appPath); got != "old" {
		t.Fatalf("marker = %q, want old", got)
	}
	if calls.open != 0 {
		t.Fatalf("open called %d times, want 0", calls.open)
	}
	if left := leftovers(t, parent); len(left) != 0 {
		t.Fatalf("leftovers: %v", left)
	}
}

func TestReplaceArchiveLacksBundle(t *testing.T) {
	appPath, _ := appPathFor(t)
	writeMarker(t, appPath, "old")
	runningCalls := 0
	s := fastSwap()
	s.unpack = func(_, _ string) error { return nil } // writes nothing
	s.running = func() (bool, error) { runningCalls++; return false, nil }

	err := s.replace("archive.zip", appPath)
	if err == nil || err.Error() != "the Desktop archive has no NusaShell.app" {
		t.Fatalf("error = %v", err)
	}
	if got := readMarker(t, appPath); got != "old" {
		t.Fatalf("marker = %q, want old", got)
	}
	if runningCalls != 0 {
		t.Fatalf("running called %d times, want 0", runningCalls)
	}
}

func TestReplaceUnpackFails(t *testing.T) {
	appPath, _ := appPathFor(t)
	writeMarker(t, appPath, "old")
	s := fastSwap()
	s.unpack = func(_, _ string) error { return errors.New("ditto exploded") }

	err := s.replace("archive.zip", appPath)
	if err == nil || !strings.HasPrefix(err.Error(), "unpack the Desktop archive:") {
		t.Fatalf("error = %v", err)
	}
	if got := readMarker(t, appPath); got != "old" {
		t.Fatalf("marker = %q, want old", got)
	}
}

func TestReplaceFreshInstall(t *testing.T) {
	appPath, _ := appPathFor(t)
	s := fastSwap()
	s.unpack = unpackBundle(t)
	s.running = func() (bool, error) { return false, nil }
	s.quit = func() {}
	s.kill = func() {}
	s.open = func() error { return nil }

	if err := s.replace("archive.zip", appPath); err != nil {
		t.Fatal(err)
	}
	if got := readMarker(t, appPath); got != "new" {
		t.Fatalf("marker = %q, want new", got)
	}
}

// Not being able to tell is not "not running": the app stays as it was.
func TestReplaceRefusesWhenItCannotTellWhetherTheAppRuns(t *testing.T) {
	for name, failAt := range map[string]int{"before the quit": 1, "while it quits": 2} {
		t.Run(name, func(t *testing.T) {
			appPath, parent := appPathFor(t)
			writeMarker(t, appPath, "old")
			asked := 0
			s := bundleSwap{
				unpack: unpackBundle(t),
				running: func() (bool, error) {
					if asked++; asked >= failAt {
						return false, errors.New("pgrep: not found")
					}
					return true, nil
				},
				quit: func() {}, kill: func() { t.Error("killed on a guess") }, open: func() error { return nil },
				poll: time.Millisecond, quitWait: 20 * time.Millisecond, killWait: 20 * time.Millisecond,
			}
			if err := s.replace("z.zip", appPath); err == nil || !strings.Contains(err.Error(), "pgrep: not found") {
				t.Fatalf("err = %v", err)
			}
			if got := readMarker(t, appPath); got != "old" {
				t.Fatalf("the app was replaced: %q", got)
			}
			if left := leftovers(t, parent); len(left) != 0 {
				t.Fatalf("left behind: %v", left)
			}
		})
	}
}
