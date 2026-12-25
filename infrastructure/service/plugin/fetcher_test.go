package serviceplugin

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func makeGitPluginRepo(t *testing.T) (url, head, first string) {
	t.Helper()
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(filepath.Join(work, "plug"), 0o700); err != nil {
		t.Fatal(err)
	}
	git(t, "", "init", work)
	git(t, work, "config", "user.email", "qa@example.test")
	git(t, work, "config", "user.name", "QA")
	if err := os.WriteFile(filepath.Join(work, "plug", "plugin.json"), []byte(`{"name":"git-demo"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "root.txt"), []byte("root"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, work, "add", ".")
	git(t, work, "commit", "-m", "initial")
	first = git(t, work, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(work, "root.txt"), []byte("main"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, work, "add", ".")
	git(t, work, "commit", "-m", "main")
	head = git(t, work, "rev-parse", "HEAD")
	git(t, work, "branch", "feature", first)
	bare := filepath.Join(base, "repo.git")
	git(t, "", "clone", "--bare", work, bare)
	return "file://" + bare, head, first
}

func TestFetchGitDefaultRefSHAAndSubdir(t *testing.T) {
	url, head, first := makeGitPluginRepo(t)
	f := NewFetcher(nil)
	dir, revision, cleanup, err := f.Fetch(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: url})
	if err != nil {
		t.Fatal(err)
	}
	if revision != head {
		t.Fatalf("revision = %q want %q", revision, head)
	}
	if body, err := os.ReadFile(filepath.Join(dir, "root.txt")); err != nil || string(body) != "main" {
		t.Fatalf("root body %q err %v", body, err)
	}
	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("cleanup left dir or err = %v", err)
	}

	dir, revision, cleanup, err = f.Fetch(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: url, Ref: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if revision != first {
		t.Fatalf("ref revision = %q want %q", revision, first)
	}
	if body, _ := os.ReadFile(filepath.Join(dir, "root.txt")); string(body) != "root" {
		t.Fatalf("ref root = %q", body)
	}

	dir, revision, cleanup, err = f.Fetch(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: url, SHA: first})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if revision != first {
		t.Fatalf("sha revision = %q want %q", revision, first)
	}
	if body, _ := os.ReadFile(filepath.Join(dir, "root.txt")); string(body) != "root" {
		t.Fatalf("sha root = %q", body)
	}

	dir, revision, cleanup, err = f.Fetch(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: url, Subdir: "plug"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if filepath.Base(dir) != "plug" || revision == "" {
		t.Fatalf("subdir dir/revision = %q/%q", dir, revision)
	}
	if _, err := os.Stat(filepath.Join(dir, "plugin.json")); err != nil {
		t.Fatal(err)
	}
}

func TestFetchBuiltinMaterializesEmbeddedPackage(t *testing.T) {
	embedded := fstest.MapFS{
		".claude-plugin/marketplace.json": {Data: []byte(`{"name":"nusashell-recommended"}`)},
		"demo/.claude-plugin/plugin.json": {Data: []byte(`{"name":"demo","version":"1.0.0"}`)},
		"demo/skills/s/SKILL.md":          {Data: []byte("skill")},
		"demo/bin/tool":                   {Data: []byte("#!/bin/sh\n")},
	}
	f := NewFetcher(embedded)
	dir, revision, cleanup, err := f.Fetch(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourceBuiltin, Path: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if revision != "" {
		t.Fatalf("revision = %q", revision)
	}
	for _, rel := range []string{".claude-plugin/plugin.json", "skills/s/SKILL.md", "bin/tool"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("materialized %s missing: %v", rel, err)
		}
	}
	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("cleanup left dir or err = %v", err)
	}

	if _, _, _, err := f.Fetch(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourceBuiltin, Path: "missing"}); err == nil || !strings.Contains(err.Error(), "not in the embedded marketplace") {
		t.Fatalf("missing builtin err = %v", err)
	}
	if _, _, _, err := NewFetcher(nil).Fetch(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourceBuiltin, Path: "demo"}); err == nil {
		t.Fatal("nil embedded accepted a builtin fetch")
	}
}

func TestFetchPathReturnsInPlace(t *testing.T) {
	dir := t.TempDir()
	got, revision, cleanup, err := NewFetcher(nil).Fetch(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	if got != dir || revision != "" {
		t.Fatalf("got/revision = %q/%q", got, revision)
	}
	cleanup()
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("path cleanup removed source: %v", err)
	}
}

func makeNPMTarball(t *testing.T, name, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, file := range []struct{ name, body string }{
		{"package/package.json", `{"name":"` + name + `","version":"` + version + `"}`},
		{"package/.claude-plugin/plugin.json", `{"name":"demo-plugin","version":"` + version + `"}`},
	} {
		if err := tw.WriteHeader(&tar.Header{Name: file.name, Mode: 0o600, Size: int64(len(file.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(file.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func serveNPMRegistry(t *testing.T, name, version string, tgz []byte) string {
	t.Helper()
	sum := sha512.Sum512(tgz)
	integrity := "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
	tarballPath := "/" + name + "/-/" + name + "-" + version + ".tgz"
	var srvURL atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		manifest := map[string]any{"name": name, "version": version, "dist": map[string]string{"tarball": srvURL.Load().(string) + tarballPath, "integrity": integrity}}
		switch r.URL.Path {
		case "/" + name:
			_ = json.NewEncoder(w).Encode(map[string]any{"name": name, "dist-tags": map[string]string{"latest": version}, "versions": map[string]any{version: manifest}})
		case "/" + name + "/" + version:
			_ = json.NewEncoder(w).Encode(manifest)
		case tarballPath:
			_, _ = w.Write(tgz)
		default:
			http.NotFound(w, r)
		}
	}))
	srvURL.Store(srv.URL)
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestFetchNPMUnpacksPublishedPackage(t *testing.T) {
	if _, err := exec.LookPath("npm"); err != nil {
		t.Skip("npm is not installed")
	}
	const name, version = "demo-npm", "1.2.3"
	t.Setenv("npm_config_registry", serveNPMRegistry(t, name, version, makeNPMTarball(t, name, version))+"/")
	t.Setenv("npm_config_cache", t.TempDir())
	dir, revision, cleanup, err := NewFetcher(nil).Fetch(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourceNPM, Package: name, Version: version})
	if err != nil {
		t.Fatal(err)
	}
	if revision != "" || filepath.Base(dir) != name {
		t.Fatalf("revision/dir = %q/%q", revision, dir)
	}
	if _, err := os.Stat(filepath.Join(dir, ".claude-plugin", "plugin.json")); err != nil {
		t.Fatal(err)
	}
	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("cleanup left dir or err = %v", err)
	}
}
