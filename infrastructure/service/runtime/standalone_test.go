package runtime

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Every platform a pinned CPython or office2pdf exists for maps to its asset;
// Windows and macOS are decided by the platform alone.
func TestReleaseTarget(t *testing.T) {
	for _, tc := range []struct{ goos, goarch, libc, want string }{
		{"linux", "amd64", "gnu", "x86_64-unknown-linux-gnu"},
		{"linux", "arm64", "musl", "aarch64-unknown-linux-musl"},
		{"darwin", "amd64", "", "x86_64-apple-darwin"},
		{"darwin", "arm64", "", "aarch64-apple-darwin"},
		{"windows", "amd64", "", "x86_64-pc-windows-msvc"},
		{"windows", "arm64", "", "aarch64-pc-windows-msvc"},
	} {
		got := releaseTarget(tc.goos, tc.goarch, tc.libc)
		if got != tc.want || standaloneDigests[got] == "" {
			t.Errorf("%s/%s %s = %q (pinned %v), want %q", tc.goos, tc.goarch, tc.libc, got, standaloneDigests[got] != "", tc.want)
		}
	}
	for _, platform := range []string{"darwin/amd64", "darwin/arm64", "windows/amd64", "windows/arm64"} {
		goos, goarch, _ := strings.Cut(platform, "/")
		if office2PDFAssets[releaseTarget(goos, goarch, "")].file == "" {
			t.Errorf("no office2pdf for %s", platform)
		}
	}
	if got := releaseTarget("freebsd", "amd64", ""); got != "" {
		t.Errorf("freebsd = %q", got)
	}
}

// The wrong C library's Python does not start, so the choice rests on
// evidence: what ldd says, else the one loader that is installed. Without
// either there is no download at all.
func TestLinuxLibc(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the C library is a question on Linux only")
	}
	const (
		debian = "echo 'ldd (Debian GLIBC 2.41-12) 2.41'"
		gentoo = "echo 'ldd (Gentoo 2.41-r9 (patchset 11)) 2.41'; echo 'Written by Roland McGrath and Ulrich Drepper.'"
		musl   = "printf 'musl libc (x86_64)\\nVersion 1.2.5\\n' >&2; exit 1"
	)
	for name, tc := range map[string]struct {
		ldd       string // "" = not installed
		gnu, musl bool   // loaders on disk
		want      string // "" = no answer
	}{
		"glibc":                           {ldd: debian, want: "gnu"},
		"glibc with a distribution's own": {ldd: gentoo, want: "gnu"},
		"musl, which exits 1":             {ldd: musl, want: "musl"},
		"ldd outranks the loaders":        {ldd: musl, gnu: true, want: "musl"},
		"no ldd, glibc's loader":          {gnu: true, want: "gnu"},
		"no ldd, musl's loader":           {musl: true, want: "musl"},
		"no ldd, no loader":               {},
		"no ldd, both loaders":            {gnu: true, musl: true},
		"ldd fails silently":              {ldd: "exit 1"},
		"ldd says something else":         {ldd: "echo 'ldd: unknown option --version'"},
		"something else, musl's loader":   {ldd: "echo busybox", musl: true, want: "musl"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			if tc.ldd != "" {
				if err := os.WriteFile(filepath.Join(dir, "ldd"), []byte("#!/bin/sh\n"+tc.ldd+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			loader := func(name string, there bool) []string {
				path := filepath.Join(dir, name)
				if there {
					if err := os.WriteFile(path, nil, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				return []string{path}
			}
			oldGNU, oldMusl := glibcLoaders, muslLoaders
			glibcLoaders, muslLoaders = loader("ld-linux", tc.gnu), loader("ld-musl", tc.musl)
			t.Cleanup(func() { glibcLoaders, muslLoaders = oldGNU, oldMusl })

			got, err := linuxLibc(t.Context())
			if got != tc.want || (err == nil) != (tc.want != "") {
				t.Fatalf("libc = %q, %v; want %q", got, err, tc.want)
			}
			asset, err := standaloneArtifact(t.Context())
			if tc.want == "" {
				if err == nil || asset.url != "" || !strings.Contains(err.Error(), "install Python >=3.11 on PATH") {
					t.Fatalf("an unknown C library chose %q, %v", asset.url, err)
				}
				return
			}
			if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
				return
			}
			if err != nil || !strings.Contains(asset.url, "-unknown-linux-"+tc.want+"-") {
				t.Fatalf("asset = %q, %v", asset.url, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := linuxLibc(ctx); err != context.Canceled {
		t.Fatalf("cancelled = %v", err)
	}
}
