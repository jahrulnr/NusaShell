//go:build linux

package admin

import (
	"os"
	"path/filepath"
	"testing"
)

// userDesktop puts the AppImage unpack's executable under home's data dir:
// where install.sh places it for the user.
func userDesktop(t *testing.T, home, version string) string {
	t.Helper()
	path := filepath.Join(home, ".local", "share", "nusashell-desktop", "nusashell-desktop")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(version), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// noSystemDesktop points the system launcher at a path that does not exist,
// so these tests never see a real /usr/bin/nusashell-desktop.
func noSystemDesktop(t *testing.T) {
	t.Helper()
	old := systemDesktopPath
	systemDesktopPath = filepath.Join(t.TempDir(), "nusashell-desktop")
	t.Cleanup(func() { systemDesktopPath = old })
}

func TestInstalledDesktopPathSystem(t *testing.T) {
	home := isolateInstallHome(t)
	noSystemDesktop(t)
	system := filepath.Join(t.TempDir(), "nusashell-desktop")
	if err := os.WriteFile(system, []byte("deb"), 0o755); err != nil {
		t.Fatal(err)
	}
	systemDesktopPath = system
	if got := InstalledDesktopPath(); got != system {
		t.Fatalf("InstalledDesktopPath = %q, want %q", got, system)
	}
	// The system package wins when the user's unpack is there too.
	userDesktop(t, home, "0.2.1")
	if got := InstalledDesktopPath(); got != system {
		t.Fatalf("InstalledDesktopPath = %q with both installed, want %q", got, system)
	}
}

func TestInstalledDesktopPathUserShare(t *testing.T) {
	home := isolateInstallHome(t)
	noSystemDesktop(t)
	if got := InstalledDesktopPath(); got != "" {
		t.Fatalf("InstalledDesktopPath = %q with no install, want empty", got)
	}
	want := userDesktop(t, home, "0.2.1")
	if got := InstalledDesktopPath(); got != want {
		t.Fatalf("InstalledDesktopPath = %q, want %q", got, want)
	}
}

func TestSyncShortcutRemovesWebUIEntryForUserDesktop(t *testing.T) {
	home := isolateInstallHome(t)
	noSystemDesktop(t)
	userDesktop(t, home, "0.2.1")
	share := filepath.Join(home, ".local", "share")
	webui := []string{
		filepath.Join(share, "applications", "nusashell.desktop"),
		filepath.Join(share, "icons", "hicolor", "256x256", "apps", "nusashell.png"),
	}
	desktop := []string{
		filepath.Join(share, "applications", "nusashell-desktop.desktop"),
		filepath.Join(share, "icons", "hicolor", "256x256", "apps", "nusashell-desktop.png"),
	}
	for _, path := range append(append([]string{}, webui...), desktop...) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := syncShortcut("http://127.0.0.1:10994/"); err != nil {
		t.Fatal(err)
	}
	for _, path := range webui {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s still present with Desktop installed: %v", path, err)
		}
	}
	for _, path := range desktop {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("%s removed with the WebUI entry: %v", path, err)
		}
	}
}
