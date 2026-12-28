package reporuntime

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func archive(t *testing.T, name, body string) []byte {
	t.Helper()
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	tarw := tar.NewWriter(gz)
	if err := tarw.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tarw.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := tarw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestStagedPythonOnlyPublishedOnCommit(t *testing.T) {
	store := NewLocal(t.TempDir())
	if current, err := store.Cached(); err != nil || current != "" {
		t.Fatalf("empty cache=%q %v", current, err)
	}
	install, err := store.Stage(t.Context(), bytes.NewReader(archive(t, filepath.ToSlash(pythonExecutable("")), "interpreter")))
	if err != nil {
		t.Fatal(err)
	}
	defer install.Close()
	if current, _ := store.Cached(); current != "" {
		t.Fatal("staging exposed unvalidated interpreter")
	}
	if err := install.Commit(); err != nil {
		t.Fatal(err)
	}
	current, err := store.Cached()
	if err != nil || current != install.Executable() {
		t.Fatalf("cache=%q %v", current, err)
	}
	if err := install.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(current); err != nil {
		t.Fatal("committed installation was discarded")
	}
}

func TestDiscardMalformedAndCanceledInstallations(t *testing.T) {
	root := t.TempDir()
	store := NewLocal(root)
	install, err := store.Stage(t.Context(), bytes.NewReader(archive(t, filepath.ToSlash(pythonExecutable("")), "interpreter")))
	if err != nil {
		t.Fatal(err)
	}
	if err := install.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(install.Executable()); !os.IsNotExist(err) {
		t.Fatalf("staging leaked: %v", err)
	}
	if _, err := store.Stage(t.Context(), bytes.NewReader([]byte("not gzip"))); err == nil {
		t.Fatal("malformed archive accepted")
	}
	if _, err := store.Stage(t.Context(), bytes.NewReader(archive(t, "../outside", "bad"))); err == nil {
		t.Fatal("archive escaped installation root")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := store.Stage(ctx, bytes.NewReader(archive(t, "python/bin/python3", "unused"))); err != context.Canceled {
		t.Fatalf("cancel=%v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed staging left files: %v %v", entries, err)
	}
}

func TestSkillsEnvironmentServedOnlyForItsKeyAndPrunedOnceReplaced(t *testing.T) {
	root := t.TempDir()
	store := NewLocal(root)
	build := func(key string) string {
		t.Helper()
		env, err := store.StageEnvironment(key, []byte("lock"))
		if err != nil {
			t.Fatal(err)
		}
		defer env.Close()
		if raw, err := os.ReadFile(env.Lock()); err != nil || string(raw) != "lock" {
			t.Fatalf("lock=%q %v", raw, err)
		}
		if err := os.MkdirAll(filepath.Dir(env.Executable()), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(env.Executable(), nil, 0755); err != nil {
			t.Fatal(err)
		}
		if got, err := store.CachedEnvironment(key); err != nil || got != "" {
			t.Fatalf("unfinished environment served: %q %v", got, err)
		}
		if err := env.Commit(); err != nil {
			t.Fatal(err)
		}
		if got, err := store.CachedEnvironment(key); err != nil || got != env.Executable() {
			t.Fatalf("cached=%q %v", got, err)
		}
		return env.Root()
	}
	old, current := build("one"), build("two")
	if got, err := store.CachedEnvironment("one"); err != nil || got != "" {
		t.Fatalf("replaced environment served: %q %v", got, err)
	}
	recent, installed := filepath.Join(root, "skills-env-building"), filepath.Join(root, "python-registered")
	for _, dir := range []string{recent, installed} {
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-48 * time.Hour)
	for _, dir := range []string{old, current, installed} {
		if err := os.Chtimes(dir, past, past); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Prune(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("replaced environment kept: %v", err)
	}
	for _, dir := range []string{current, recent, installed} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("pruned something in use: %v", err)
		}
	}
	if err := os.Remove(filepath.Join(root, "skills-python")); err != nil {
		t.Fatal(err)
	}
	if got, err := store.CachedEnvironment("two"); err != nil || got != "" {
		t.Fatalf("no pointer=%q %v", got, err)
	}
}

func TestPrepareLaunchers(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(t.TempDir(), "application with ' quote")
	if err := os.WriteFile(executable, []byte("program"), 0755); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := PrepareLaunchers(root, executable); err != nil {
			t.Fatal(err)
		}
	}
	for name, command := range Launchers {
		raw, err := os.ReadFile(launcherPath(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS == "windows" {
			if string(raw) != "program" {
				t.Fatalf("%s is not the program: %q", name, raw)
			}
			continue
		}
		if !bytes.Contains(raw, []byte(" "+command+` "$@"`)) || !bytes.Contains(raw, []byte(root)) {
			t.Fatalf("%s=%q", name, raw)
		}
	}
}

func TestLinkProgramFollowsAnUpdate(t *testing.T) {
	dir := t.TempDir()
	source, target := filepath.Join(dir, "app"), filepath.Join(dir, "bin", "python")
	for i, body := range []string{"one", "second"} {
		// An update replaces the file rather than writing into it.
		next := filepath.Join(dir, "next")
		if err := os.WriteFile(next, []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(next, source); err != nil {
			t.Fatal(err)
		}
		if err := linkProgram(source, target); err != nil {
			t.Fatal(err)
		}
		if raw, err := os.ReadFile(target); err != nil || string(raw) != body {
			t.Fatalf("pass %d: %q %v", i, raw, err)
		}
	}
	if entries, _ := os.ReadDir(filepath.Dir(target)); len(entries) != 1 {
		t.Fatalf("the old program was left: %v", entries)
	}
	modified := time.Now().Add(-time.Hour).Truncate(time.Second)
	copied := filepath.Join(dir, "bin", "copied")
	if err := copyProgram(source, copied, modified); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(copied); err != nil || !info.ModTime().Equal(modified) || info.Mode().Perm()&0100 == 0 && runtime.GOOS != "windows" {
		t.Fatalf("copy=%v %v", info, err)
	}
}
