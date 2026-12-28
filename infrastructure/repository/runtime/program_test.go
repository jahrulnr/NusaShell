package reporuntime

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The Windows release is a .zip, the others are .tar.gz.
func TestStageProgramFromZip(t *testing.T) {
	var buffer bytes.Buffer
	files := zip.NewWriter(&buffer)
	for name, body := range map[string]string{"release/README.md": "read me", "release/tool" + executableSuffix(): "program"} {
		file, err := files.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := files.Close(); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	store := NewLocal(root)
	staged, err := store.StageProgram("tool", "1.0", buffer.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.CachedProgram("tool", "1.0"); err != nil || got != "" {
		t.Fatalf("a staged program is already served: %q %v", got, err)
	}
	if err := staged.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := staged.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := store.CachedProgram("tool", "1.0")
	if err != nil || filepath.Dir(got) != root {
		t.Fatalf("cached=%q %v", got, err)
	}
	if raw, err := os.ReadFile(got); err != nil || string(raw) != "program" {
		t.Fatalf("program=%q %v", raw, err)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 1 {
		t.Fatalf("the stage was left behind: %v", entries)
	}
}
