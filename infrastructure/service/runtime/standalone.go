package runtime

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

const standaloneVersion = "3.13.17"

// Pinned CPython 3.13.17 / python-build-standalone 20261021. Digests are
// the published SHA-256 values of the install_only_stripped release assets:
// https://github.com/astral-sh/python-build-standalone/releases/tag/20261021
var standaloneDigests = map[string]string{
	"x86_64-unknown-linux-gnu":   "f829adc9d888e76c8801b4799ed444188d35239fcae3a9808a99ec5cb0d8d92c",
	"aarch64-unknown-linux-gnu":  "c6857c65b996701a5da104cbb49b35249c0c026dc0664239b04f7156aa88326a",
	"x86_64-unknown-linux-musl":  "089e64ce3a7969382e4782e2051c12d6de143e9f7d102c89a8c8d54e7c554b90",
	"aarch64-unknown-linux-musl": "5af630e7e458af4675ea9a39b220b80baed17bc7a3e22b0fc97115a54fa0e96e",
	"x86_64-apple-darwin":        "ce9c748c8f7525c0052247edb2435fdb1cac89c77e687e0e199eaf2b827668c2",
	"aarch64-apple-darwin":       "8dc60610a82f1e73be7faf964383e02520f95f6e39592a5c37c3809f5a7b798e",
	"x86_64-pc-windows-msvc":     "56cde3b1a1dcc36576753cb408ee0c3568d211baafa0eee40423adc147c480f2",
	"aarch64-pc-windows-msvc":    "9287d32654828930872c8225f53618dac9b06dd3af5d4c3e9ab1c576e0741c96",
}

// releaseTarget names a platform the way release assets do. libc matters on
// Linux only: Windows and macOS have one C library each.
func releaseTarget(goos, goarch, libc string) string {
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[goarch]
	switch goos {
	case "linux":
		return arch + "-unknown-linux-" + libc
	case "darwin":
		return arch + "-apple-darwin"
	case "windows":
		return arch + "-pc-windows-msvc"
	}
	return ""
}

// hostTarget is this machine's releaseTarget.
func hostTarget(ctx context.Context) (string, error) {
	libc := ""
	if runtime.GOOS == "linux" {
		var err error
		if libc, err = linuxLibc(ctx); err != nil {
			return "", err
		}
	}
	return releaseTarget(runtime.GOOS, runtime.GOARCH, libc), nil
}

// The dynamic loaders each C library installs at a fixed path, for the
// architectures the pinned assets cover. A test replaces them.
var (
	glibcLoaders = []string{"/lib64/ld-linux-x86-64.so.2", "/lib/ld-linux-aarch64.so.1"}
	muslLoaders  = []string{"/lib/ld-musl-x86_64.so.1", "/lib/ld-musl-aarch64.so.1"}
)

// linuxLibc answers "gnu" or "musl", or an error when neither can be told: a
// build for the wrong one does not start, so it is never guessed.
//
// ldd belongs to the C library and names it. Only its text counts, because
// musl's exits non-zero. Where ldd is missing or says something else, the
// loader that is installed answers, unless both or neither are.
func linuxLibc(ctx context.Context) (string, error) {
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(check, "ldd", "--version").CombinedOutput()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	text := strings.ToLower(string(out))
	switch {
	case strings.Contains(text, "musl"):
		return "musl", nil
	// Distributions replace the version string, as Gentoo does; the authors
	// line is glibc's own.
	case strings.Contains(text, "glibc"), strings.Contains(text, "gnu libc"), strings.Contains(text, "ulrich drepper"):
		return "gnu", nil
	}
	installed := func(loaders []string) bool {
		return slices.ContainsFunc(loaders, func(path string) bool {
			_, err := os.Stat(path)
			return err == nil
		})
	}
	gnu, musl := installed(glibcLoaders), installed(muslLoaders)
	switch {
	case gnu && !musl:
		return "gnu", nil
	case musl && !gnu:
		return "musl", nil
	}
	why := "ldd answered " + strconv.Quote(system.OneLine(string(out)))
	if err != nil && len(out) == 0 {
		why = system.OneLine(err.Error())
	}
	return "", fmt.Errorf("cannot tell whether this Linux system uses glibc or musl (%s)", why)
}

func standaloneArtifact(ctx context.Context) (artifact, error) {
	target, err := hostTarget(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return artifact{}, err
		}
		return artifact{}, fmt.Errorf("no Python was downloaded: %w; install Python >=3.11 on PATH", err)
	}
	digest, ok := standaloneDigests[target]
	if !ok {
		return artifact{}, fmt.Errorf("automatic Python download is unavailable for %s/%s; install Python >=3.11 on PATH", runtime.GOOS, runtime.GOARCH)
	}
	return artifact{url: "https://github.com/astral-sh/python-build-standalone/releases/download/20261021/cpython-" + standaloneVersion + "%2B20261021-" + target + "-install_only_stripped.tar.gz", sha256: digest, version: standaloneVersion}, nil
}
