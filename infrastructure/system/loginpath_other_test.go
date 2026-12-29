//go:build !windows

package system

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLoginPathReconstructsEnvironmentDStandardNvmAndProcessEntries(t *testing.T) {
	home := t.TempDir()
	xdg := t.TempDir()
	install(t, home, "v22.4.0")
	if err := os.MkdirAll(filepath.Join(home, ".nvm", "alias"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".nvm", "alias", "default"), []byte("v22.4.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(xdg, "environment.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	conf := "CUSTOM_ROOT=/opt/custom\nPATH=${CUSTOM_ROOT}/bin:$PATH\n"
	if err := os.WriteFile(filepath.Join(xdg, "environment.d", "60-test.conf"), []byte(conf), 0o644); err != nil {
		t.Fatal(err)
	}
	environ := []string{
		"HOME=" + home,
		"PATH=/process/bin:~/tilde/bin:/process/bin:/opt/process",
	}
	got := loginPathIn(home, xdg, environ, nil)
	entries := strings.Split(got, ":")
	for _, want := range []string{
		"/opt/custom/bin",
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, "bin"),
		bin(home, "v22.4.0"),
		"/process/bin",
		filepath.Join(home, "tilde", "bin"),
		"/usr/bin",
	} {
		if !hasPathEntry(entries, want) {
			t.Fatalf("loginPath() missing %q: %q", want, got)
		}
	}
	if hasPathEntry(entries, "~/tilde/bin") {
		t.Fatalf("loginPath() kept dead tilde entry: %q", got)
	}
	if countPathEntry(entries, "/process/bin") != 1 {
		t.Fatalf("loginPath() duplicated process entry: %q", got)
	}
}

func TestLoginPathPutsUserEntriesBeforeTheProcessPath(t *testing.T) {
	home := t.TempDir()
	environ := []string{"HOME=" + home, "PATH=/process/bin"}
	entries := strings.Split(loginPathIn(home, t.TempDir(), environ, nil), ":")
	user := slices.Index(entries, filepath.Join(home, ".local", "bin"))
	process := slices.Index(entries, "/process/bin")
	if user < 0 || process < 0 || user > process {
		t.Fatalf("user entry index %d, process entry index %d in %q", user, process, entries)
	}
}

func TestLoginPathKeepsEnvironmentDPathAheadOfStandardUserEntries(t *testing.T) {
	home := t.TempDir()
	xdg := t.TempDir()
	if err := os.MkdirAll(filepath.Join(xdg, "environment.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xdg, "environment.d", "60-test.conf"), []byte("PATH=/envd/bin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	entries := strings.Split(loginPathIn(home, xdg, []string{"HOME=" + home, "PATH=/process/bin"}, nil), ":")
	envd := slices.Index(entries, "/envd/bin")
	standard := slices.Index(entries, filepath.Join(home, ".local", "bin"))
	if envd < 0 || standard < 0 || envd > standard {
		t.Fatalf("environment.d entry index %d, standard user entry index %d in %q", envd, standard, entries)
	}
}

func TestLoginPathRescansNvmAfterServiceStart(t *testing.T) {
	home := t.TempDir()
	xdg := t.TempDir()
	environ := []string{"HOME=" + home, "PATH=/process/bin"}
	before := loginPathIn(home, xdg, environ, nil)
	if strings.Contains(before, filepath.Join(home, ".nvm")) {
		t.Fatalf("nvm path present before install: %q", before)
	}
	install(t, home, "v22.4.0")
	if err := os.MkdirAll(filepath.Join(home, ".nvm", "alias"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".nvm", "alias", "default"), []byte("v22.4.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	after := loginPathIn(home, xdg, environ, nil)
	if !strings.Contains(after, bin(home, "v22.4.0")) {
		t.Fatalf("loginPath() did not rescan nvm: %q", after)
	}
}

func TestLoginPathDropsCurrentDirectoryEntries(t *testing.T) {
	home := t.TempDir()
	xdg := t.TempDir()
	cwd := t.TempDir()
	t.Chdir(cwd)
	environ := []string{
		"HOME=" + home,
		"PATH=.:./:sub/..:" + cwd + ":/process/bin",
	}
	got := loginPathIn(home, xdg, environ, nil)
	entries := strings.Split(got, ":")
	for _, forbidden := range []string{".", cwd} {
		if hasPathEntry(entries, forbidden) {
			t.Fatalf("loginPath() kept current-directory entry %q: %q", forbidden, got)
		}
	}
	if !hasPathEntry(entries, "/process/bin") {
		t.Fatalf("loginPath() lost ordinary process entry: %q", got)
	}
}

func TestUnixLookPathInSkipsCurrentDirectory(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	if err := os.WriteFile(filepath.Join(cwd, "cwd-only-agent"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	pathValue := ".:./:sub/..:" + cwd
	if found, err := UnixLookPathIn("cwd-only-agent", pathValue); err == nil {
		t.Fatalf("UnixLookPathIn() found %q through current directory PATH %q", found, pathValue)
	}
}

func TestEnvironmentDExpansionForms(t *testing.T) {
	vars := map[string]string{"HOME": "/home/test", "SET": "yes"}
	got := expandUnixEnvironmentDValue("${MISSING:-/fallback/bin}:$HOME/bin${SET:+:/opt/set/bin}", vars)
	want := "/fallback/bin:/home/test/bin:/opt/set/bin"
	if got != want {
		t.Fatalf("expandUnixEnvironmentDValue() = %q, want %q", got, want)
	}
}

func TestLoginPathCarriesToolchainDirsWithoutEnvironmentD(t *testing.T) {
	home := t.TempDir()
	environ := []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	got := loginPathIn(home, t.TempDir(), environ, nil)
	entries := strings.Split(got, ":")
	for _, want := range []string{
		filepath.Join(home, ".local", "go", "bin"),
		filepath.Join(home, ".cargo", "bin"),
		filepath.Join(home, ".bun", "bin"),
		filepath.Join(home, ".opencode", "bin"),
	} {
		if !hasPathEntry(entries, want) {
			t.Fatalf("loginPath() missing %q without environment.d: %q", want, got)
		}
	}
}

func TestPathFileListsReadsPathHelperFiles(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "paths")
	if err := os.WriteFile(file, []byte("/first/bin\n\n# comment\n/second/bin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pathsDir := filepath.Join(dir, "paths.d")
	if err := os.MkdirAll(pathsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pathsDir, "10-extra"), []byte("/extra/bin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := pathFileLists(file, pathsDir)
	want := []string{"/first/bin:/second/bin", "/extra/bin"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("pathFileLists() = %q, want %q", got, want)
	}
}

func TestPlatformPathListsAddsHomebrewOnlyOnDarwin(t *testing.T) {
	if got := platformPathLists("linux"); len(got) != 0 {
		t.Fatalf("platformPathLists(linux) = %q, want none", got)
	}
	got := platformPathLists("darwin")
	if len(got) == 0 || got[0] != "/opt/homebrew/bin:/opt/homebrew/sbin" {
		t.Fatalf("platformPathLists(darwin) = %q, want Homebrew first", got)
	}
}

func hasPathEntry(entries []string, want string) bool {
	return countPathEntry(entries, want) > 0
}

func countPathEntry(entries []string, want string) int {
	count := 0
	for _, entry := range entries {
		if entry == want {
			count++
		}
	}
	return count
}
