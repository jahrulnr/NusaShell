package install

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// tarball builds a .tgz holding the given name→content files at the
// archive root, like the real Optimus release layout.
func tarball(t *testing.T, files map[string]string, modes map[string]int64) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		mode := int64(0o644)
		if modes != nil {
			if m, ok := modes[name]; ok {
				mode = m
			}
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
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

func sha256hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// fakeRelease serves one archive at /<name> and returns an installer
// pinned to it for this platform.
func fakeRelease(t *testing.T, archive []byte, name string) (*Installer, func()) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/"+name, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(archive)))
		w.Write(archive)
	})
	srv := httptest.NewServer(mux)
	in := New(t.TempDir(), srv.URL)
	in.assetFor = func(goos, goarch string) (dservice.ComputerAsset, bool) {
		return dservice.ComputerAsset{Name: name, SHA256: sha256hex(archive), Command: "bin/mercury-optimus"}, true
	}
	return in, srv.Close
}

func goodArchive(t *testing.T) []byte {
	t.Helper()
	return tarball(t, map[string]string{
		"bin/mercury-optimus":     "#!/bin/sh\nexec \"$0-bin\" \"$@\"\n",
		"bin/mercury-optimus-bin": "ELF",
		"lib/libXau.so.6":         "lib",
		"mercury-plugin.json":     "{}",
		"README.md":               "readme",
	}, map[string]int64{"bin/mercury-optimus": 0o755})
}

func TestInstallSuccess(t *testing.T) {
	archive := goodArchive(t)
	in, closeSrv := fakeRelease(t, archive, "optimus.tgz")
	defer closeSrv()

	var phases []string
	err := in.Install(context.Background(), func(p dservice.ComputerInstallProgress) {
		phases = append(phases, p.Phase)
	})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if got := in.InstalledVersion(); got != "0.5.2" {
		t.Fatalf("InstalledVersion = %q, want 0.5.2", got)
	}
	cmd := in.CommandPath()
	if cmd == "" {
		t.Fatal("CommandPath empty after install")
	}
	st, err := os.Stat(cmd)
	if err != nil {
		t.Fatalf("command stat: %v", err)
	}
	if st.Mode().Perm()&0o111 == 0 {
		t.Fatal("command is not executable")
	}
	for _, rel := range []string{"bin/mercury-optimus-bin", "lib/libXau.so.6", "mercury-plugin.json", "README.md"} {
		if _, err := os.Stat(filepath.Join(filepath.Dir(filepath.Dir(cmd)), rel)); err != nil {
			t.Fatalf("installed file %s missing: %v", rel, err)
		}
	}
	if len(phases) == 0 || phases[len(phases)-1] != dservice.ComputerPhaseExtract {
		t.Fatalf("phases = %v, want extract last", phases)
	}
}

func TestInstallChecksumMismatch(t *testing.T) {
	archive := goodArchive(t)
	in, closeSrv := fakeRelease(t, archive, "optimus.tgz")
	defer closeSrv()
	in.assetFor = func(goos, goarch string) (dservice.ComputerAsset, bool) {
		return dservice.ComputerAsset{Name: "optimus.tgz", SHA256: sha256hex([]byte("different")), Command: "bin/mercury-optimus"}, true
	}
	err := in.Install(context.Background(), nil)
	if err == nil || err.Error() != "computer install: checksum mismatch" {
		t.Fatalf("Install error = %v, want checksum mismatch", err)
	}
	if got := in.InstalledVersion(); got != "" {
		t.Fatalf("InstalledVersion = %q after mismatch, want empty", got)
	}
}

func TestInstallRejectsEscapingEntry(t *testing.T) {
	archive := tarball(t, map[string]string{
		"bin/mercury-optimus": "x",
		"../evil":             "pwned",
	}, nil)
	in, closeSrv := fakeRelease(t, archive, "optimus.tgz")
	defer closeSrv()
	err := in.Install(context.Background(), nil)
	if err == nil {
		t.Fatal("Install accepted an archive with ../evil")
	}
	if got := in.InstalledVersion(); got != "" {
		t.Fatalf("InstalledVersion = %q after refused archive", got)
	}
}

func TestInstallRemovesOtherVersions(t *testing.T) {
	archive := goodArchive(t)
	in, closeSrv := fakeRelease(t, archive, "optimus.tgz")
	defer closeSrv()
	old := filepath.Join(in.dataDir, "computer", "optimus", "0.4.0")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := in.Install(context.Background(), nil); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old version directory survived install")
	}
}

func TestRemove(t *testing.T) {
	archive := goodArchive(t)
	in, closeSrv := fakeRelease(t, archive, "optimus.tgz")
	defer closeSrv()
	if err := in.Install(context.Background(), nil); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if err := in.Remove(context.Background()); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if got := in.InstalledVersion(); got != "" {
		t.Fatalf("InstalledVersion = %q after Remove", got)
	}
	if _, err := os.Stat(filepath.Join(in.dataDir, "computer")); !os.IsNotExist(err) {
		t.Fatal("computer directory survived Remove")
	}
}

func TestUnsupportedPlatform(t *testing.T) {
	in := New(t.TempDir(), "http://unused")
	in.assetFor = func(goos, goarch string) (dservice.ComputerAsset, bool) { return dservice.ComputerAsset{}, false }
	if in.Supported() {
		t.Fatal("Supported true on a platform with no asset")
	}
	if err := in.Install(context.Background(), nil); err == nil {
		t.Fatal("Install succeeded on an unsupported platform")
	}
}

var _ = runtime.GOOS // keep runtime import if unused on some path
