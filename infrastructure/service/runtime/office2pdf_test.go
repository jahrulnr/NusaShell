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

func TestOffice2PDFPublishesOnlyAVerifiedProgramThatRuns(t *testing.T) {
	pack := func(member, body string) []byte {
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
	good := pack("office2pdf", "#!/bin/sh\necho office2pdf 2.0\n")
	for name, test := range map[string]struct {
		body   []byte
		status int
		digest string
		want   string
	}{
		"ready":        {body: good},
		"http":         {body: good, status: 404, want: "HTTP 404"},
		"checksum":     {body: good, digest: "other", want: "checksum mismatch"},
		"member":       {body: pack("README.md", "x"), want: "holds no office2pdf"},
		"does not run": {body: pack("office2pdf", "#!/bin/sh\nexit 1\n"), want: "does not run on this machine"},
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
