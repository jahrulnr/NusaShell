//go:build !windows

package runtime

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	reporuntime "github.com/jahrulnr/nusashell/infrastructure/repository/runtime"
)

// packProgram is a release archive holding one file.
func packProgram(t *testing.T, member, body string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	gz := gzip.NewWriter(&buffer)
	files := tar.NewWriter(gz)
	if err := files.WriteHeader(&tar.Header{Name: "release/" + member, Mode: 0755, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	_, _ = files.Write([]byte(body))
	_ = files.Close()
	_ = gz.Close()
	return buffer.Bytes()
}

// A stored converter that stopped starting is replaced, and while it cannot
// be, the error names both causes and nothing broken is answered.
func TestOffice2PDFReplacesAStoredProgramThatDoesNotRun(t *testing.T) {
	good := packProgram(t, "office2pdf", "#!/bin/sh\necho office2pdf 2.0\n")
	online := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !online {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write(good)
	}))
	defer server.Close()
	for name, damage := range map[string]struct {
		body string
		mode os.FileMode
		want string
	}{
		"truncated":       {"", 0o755, "exec format error"},
		"another version": {"#!/bin/sh\necho office2pdf 1.0\n", 0o755, "it is not version 2.0: office2pdf 1.0"},
		"garbage":         {"\x7fELF broken", 0o755, "exec format error"},
		"not executable":  {"#!/bin/sh\necho office2pdf 2.0\n", 0o644, "permission denied"},
		"missing library": {"#!/bin/sh\necho 'office2pdf: error while loading shared libraries: libm.so.6: cannot open' >&2\nexit 127\n", 0o755, "missing system libraries: libm.so.6"},
	} {
		t.Run(name, func(t *testing.T) {
			online = false
			root := t.TempDir()
			path := filepath.Join(root, "office2pdf-2.0")
			if err := os.WriteFile(path, []byte(damage.body), damage.mode); err != nil {
				t.Fatal(err)
			}
			o := NewOffice2PDF(reporuntime.NewLocal(root)).(*Office2PDF)
			o.artifact = func(context.Context) (artifact, error) {
				return artifact{url: server.URL, sha256: fmt.Sprintf("%x", sha256.Sum256(good)), version: "2.0"}, nil
			}
			got, err := o.Ensure(t.Context(), io.Discard)
			if err == nil || got != "" || !strings.Contains(err.Error(), damage.want) || !strings.Contains(err.Error(), "HTTP 503") {
				t.Fatalf("offline = %q, %v; want %q and the download's failure", got, err, damage.want)
			}
			online = true
			if got, err := o.Ensure(t.Context(), io.Discard); err != nil || got != path {
				t.Fatalf("repair = %q, %v", got, err)
			}
			if entries, _ := os.ReadDir(root); len(entries) != 1 {
				t.Fatalf("store = %v", entries)
			}
		})
	}
}

func TestOffice2PDFPublishesOnlyAVerifiedProgramThatRuns(t *testing.T) {
	good := packProgram(t, "office2pdf", "#!/bin/sh\necho office2pdf 2.0\n")
	for name, test := range map[string]struct {
		body   []byte
		status int
		digest string
		want   string
	}{
		"ready":        {body: good},
		"http":         {body: good, status: 404, want: "HTTP 404"},
		"checksum":     {body: good, digest: "other", want: "checksum mismatch"},
		"member":       {body: packProgram(t, "README.md", "x"), want: "holds no office2pdf"},
		"does not run": {body: packProgram(t, "office2pdf", "#!/bin/sh\nexit 1\n"), want: "does not run on this machine"},
	} {
		t.Run(name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests++
				if test.status != 0 {
					w.WriteHeader(test.status)
				}
				_, _ = w.Write(test.body)
			}))
			defer server.Close()
			root := t.TempDir()
			old := filepath.Join(root, "office2pdf-1.0")
			if err := os.WriteFile(old, nil, 0755); err != nil {
				t.Fatal(err)
			}
			digest := test.digest
			if digest == "" {
				digest = fmt.Sprintf("%x", sha256.Sum256(test.body))
			}
			o := NewOffice2PDF(reporuntime.NewLocal(root)).(*Office2PDF)
			o.artifact = func(context.Context) (artifact, error) {
				return artifact{url: server.URL, sha256: digest, version: "2.0"}, nil
			}
			got, err := o.Ensure(t.Context(), io.Discard)
			entries, _ := os.ReadDir(root)
			if test.want != "" {
				if err == nil || !strings.Contains(err.Error(), test.want) {
					t.Fatalf("ensure=%q %v", got, err)
				}
				if len(entries) != 1 || entries[0].Name() != "office2pdf-1.0" {
					t.Fatalf("a failure changed the store: %v", entries)
				}
				return
			}
			if err != nil || got != filepath.Join(root, "office2pdf-2.0") || len(entries) != 1 {
				t.Fatalf("ensure=%q %v, store %v", got, err, entries)
			}
			if again, err := o.Ensure(t.Context(), nil); err != nil || again != got || requests != 1 {
				t.Fatalf("reuse=%q %v after %d requests", again, err, requests)
			}
		})
	}
}
