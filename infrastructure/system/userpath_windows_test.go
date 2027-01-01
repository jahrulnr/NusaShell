//go:build windows

package system

import (
	"fmt"
	"os"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// TestEditUserPathKeepsTheRest works on a key of its own, never on the real
// user environment.
func TestEditUserPathKeepsTheRest(t *testing.T) {
	keyPath := fmt.Sprintf(`Software\NusaShellTest-%d`, os.Getpid())
	key, _, err := registry.CreateKey(registry.CURRENT_USER, keyPath, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		key.Close()
		_ = registry.DeleteKey(registry.CURRENT_USER, keyPath)
	}()
	dir := `C:\Users\Ana Putri\AppData\Local\NusaShell\bin`
	add := func(list string, vars map[string]string) string {
		if windowsPathHas(list, dir, vars) {
			return list
		}
		return windowsPathWith(list, dir)
	}
	remove := func(list string, vars map[string]string) string { return windowsPathWithout(list, dir, vars) }

	const own = `%USERPROFILE%\go\bin;C:\Tools`
	if err := key.SetExpandStringValue("Path", own); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := editUserPath(keyPath, add); err != nil {
			t.Fatal(err)
		}
		got, kind, err := key.GetStringValue("Path")
		if err != nil || got != own+";"+dir || kind != registry.EXPAND_SZ {
			t.Fatalf("Path = %q, type %d, %v", got, kind, err)
		}
	}
	if _, err := editUserPath(keyPath, remove); err != nil {
		t.Fatal(err)
	}
	if got, kind, err := key.GetStringValue("Path"); err != nil || got != own || kind != registry.EXPAND_SZ {
		t.Fatalf("Path = %q, type %d, %v after removal", got, kind, err)
	}

	if err := key.SetDWordValue("Path", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := editUserPath(keyPath, add); err == nil {
		t.Fatal("a Path that is not text was overwritten")
	}
	if err := key.DeleteValue("Path"); err != nil {
		t.Fatal(err)
	}
	if _, err := editUserPath(keyPath, add); err != nil {
		t.Fatal(err)
	}
	if got, _, err := key.GetStringValue("Path"); err != nil || got != dir {
		t.Fatalf("Path = %q, %v from nothing", got, err)
	}
}
