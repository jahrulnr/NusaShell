package repobinary

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func asideFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.Contains(e.Name(), ".old-") {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestReplaceAsideReplacesAndMovesAside(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.exe")
	staged := filepath.Join(dir, "staged")
	writeFile(t, path, "old")
	writeFile(t, staged, "new")
	if err := replaceAside(staged, path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "new" {
		t.Fatalf("path content = %q, err %v", data, err)
	}
	if len(asideFiles(t, dir)) != 1 {
		t.Fatalf("expected one moved-aside image, got %v", asideFiles(t, dir))
	}
}

func TestReplaceAsideRemovesEarlierAsides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.exe")
	staged := filepath.Join(dir, "staged")
	writeFile(t, path, "old")
	writeFile(t, staged, "new")
	writeFile(t, filepath.Join(dir, "app.exe.old-111"), "ancient")
	writeFile(t, filepath.Join(dir, "app.exe.old-222"), "ancient")
	writeFile(t, filepath.Join(dir, "unrelated.txt"), "keep")
	writeFile(t, filepath.Join(dir, "other.exe.old-333"), "keep")
	if err := replaceAside(staged, path); err != nil {
		t.Fatal(err)
	}
	for _, f := range asideFiles(t, dir) {
		if !strings.HasPrefix(f, "app.exe.old-") {
			continue
		}
		data, _ := os.ReadFile(filepath.Join(dir, f))
		if string(data) == "ancient" {
			t.Fatalf("earlier aside %s was not removed", f)
		}
	}
	for _, keep := range []string{"unrelated.txt", "other.exe.old-333"} {
		if _, err := os.Stat(filepath.Join(dir, keep)); err != nil {
			t.Fatalf("%s should have survived: %v", keep, err)
		}
	}
}

func TestReplaceAsideNothingInstalled(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.exe")
	staged := filepath.Join(dir, "staged")
	writeFile(t, staged, "new")
	if err := replaceAside(staged, path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "new" {
		t.Fatalf("path content = %q, err %v", data, err)
	}
	if len(asideFiles(t, dir)) != 0 {
		t.Fatalf("no aside should exist, got %v", asideFiles(t, dir))
	}
}

func TestReplaceAsideRollback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.exe")
	writeFile(t, path, "old")
	// The staged file is missing: the second rename must fail and the old
	// image must move back.
	missing := filepath.Join(dir, "does-not-exist")
	err := replaceAside(missing, path)
	if err == nil {
		t.Fatal("expected an error for a missing staged file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("path should hold the old content after rollback: %v", err)
	}
	if string(data) != "old" {
		t.Fatalf("rollback content = %q, want old", data)
	}
	if got := asideFiles(t, dir); len(got) != 0 {
		t.Fatalf("no .old-* should remain after rollback, got %v", got)
	}
}
