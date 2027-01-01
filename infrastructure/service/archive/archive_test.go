package archive

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func strip(entry string) string { _, rest, _ := strings.Cut(entry, "/"); return rest }

func tgz(t *testing.T, headers ...tar.Header) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.tar.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, h := range headers {
		if h.Typeflag == tar.TypeReg {
			h.Size = 1
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			_, _ = tw.Write([]byte("x"))
		}
	}
	tw.Close()
	gz.Close()
	f.Close()
	return path
}

func TestUnpackTarKeepsLinksAndModes(t *testing.T) {
	dst := t.TempDir()
	src := tgz(t,
		tar.Header{Name: "top/lib.so.1", Typeflag: tar.TypeReg, Mode: 0o755},
		tar.Header{Name: "top/lib.so", Typeflag: tar.TypeSymlink, Linkname: "lib.so.1"},
	)
	if err := Unpack(src, dst, strip); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "lib.so")); err != nil || string(b) != "x" {
		t.Fatalf("through the link: %q %v", b, err)
	}
}

func TestUnpackStaysInside(t *testing.T) {
	for name, src := range map[string]string{
		"parent path":   tgz(t, tar.Header{Name: "../evil", Typeflag: tar.TypeReg, Mode: 0o644}),
		"absolute path": tgz(t, tar.Header{Name: "/evil", Typeflag: tar.TypeReg, Mode: 0o644}),
		"link out":      tgz(t, tar.Header{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "../../evil"}),
	} {
		if err := Unpack(src, t.TempDir(), nil); err == nil {
			t.Errorf("%s was unpacked", name)
		}
	}
}

func TestUnpackZip(t *testing.T) {
	src := filepath.Join(t.TempDir(), "a.zip")
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("llama-server.exe")
	_, _ = w.Write([]byte("exe"))
	zw.Close()
	f.Close()
	dst := t.TempDir()
	if err := Unpack(src, dst, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "llama-server.exe")); string(b) != "exe" {
		t.Fatalf("got %q", b)
	}
}
