package program

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func testTgz(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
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

func testAppFor(base string, archive []byte) *valueobject.PluginApp {
	sum := sha256.Sum256(archive)
	return &valueobject.PluginApp{
		Program: &valueobject.PluginProgram{
			Name: "mailprog", Version: "1.0.0", Base: base,
			Builds: map[string]valueobject.PluginProgramBuild{
				"linux/amd64": {File: "mail.tgz", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(archive)), Command: "bin/mailprog"},
			},
		},
	}
}

func testID(t *testing.T) valueobject.PluginID {
	id, err := valueobject.NewPluginID("mailtest", "nusashell-recommended")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestInstallDownloadVerifyExtract(t *testing.T) {
	archive := testTgz(t, map[string]string{"bin/mailprog": "#!/bin/sh\n"})
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Write(archive)
	}))
	defer srv.Close()

	dir := t.TempDir()
	in := New(filepath.Join(dir, "programs"))
	app := testAppFor(srv.URL+"/", archive)
	id := testID(t)
	if err := in.Install(context.Background(), id, app, nil); err != nil {
		t.Fatal(err)
	}
	if hits != 1 {
		t.Fatalf("hits = %d", hits)
	}
	version := in.FoundVersion(id, app)
	command := in.CommandPath(id, app)
	if version != "1.0.0" || !strings.HasSuffix(command, "bin/mailprog") {
		t.Fatalf("installed = %q %q", version, command)
	}
	if st, err := os.Stat(command); err != nil || st.IsDir() {
		t.Fatalf("command missing: %v", err)
	}
	// Leftovers: only the version dir, no staging or archive files.
	entries, _ := os.ReadDir(filepath.Join(dir, "programs", "mailtest"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Fatalf("staging leftover %q", e.Name())
		}
	}
}

func TestInstallRefusalsLeaveNothing(t *testing.T) {
	good := testTgz(t, map[string]string{"bin/mailprog": "x"})
	escape := testTgz(t, map[string]string{"../evil": "x", "bin/mailprog": "x"})
	goodSum := sha256.Sum256(good)
	escapeSum := sha256.Sum256(escape)

	cases := map[string]func(*valueobject.PluginApp, *httptest.Server){
		"wrong checksum": func(a *valueobject.PluginApp, s *httptest.Server) {
			a.Program.Base = s.URL + "/"
			b := a.Program.Builds["linux/amd64"]
			b.SHA256 = strings.Repeat("0", 64)
			a.Program.Builds["linux/amd64"] = b
		},
		"escape entry": func(a *valueobject.PluginApp, s *httptest.Server) {
			a.Program.Base = s.URL + "/"
			a.Program.Builds["linux/amd64"] = valueobject.PluginProgramBuild{
				File: "mail.tgz", SHA256: hex.EncodeToString(escapeSum[:]), Size: int64(len(escape)), Command: "bin/mailprog"}
			s.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(escape) })
		},
		"oversize": func(a *valueobject.PluginApp, s *httptest.Server) {
			a.Program.Base = s.URL + "/"
			a.Program.Builds["linux/amd64"] = valueobject.PluginProgramBuild{
				File: "mail.tgz", SHA256: hex.EncodeToString(goodSum[:]), Size: int64(len(good)) - 1, Command: "bin/mailprog"}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			var body []byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
			defer srv.Close()
			app := testAppFor("BASE", good)
			body = good
			setup(app, srv)
			dir := t.TempDir()
			in := New(filepath.Join(dir, "programs"))
			if err := in.Install(context.Background(), testID(t), app, nil); err == nil {
				t.Fatal("install succeeded")
			}
			// Nothing usable on disk: no version dir, no staging, no archive.
			if version := in.FoundVersion(testID(t), app); version != "" {
				t.Fatalf("installed version %q after failure", version)
			}
			matches, _ := filepath.Glob(filepath.Join(dir, "programs", "*"))
			for _, m := range matches {
				ents, _ := os.ReadDir(m)
				for _, e := range ents {
					if !strings.HasPrefix(e.Name(), ".") {
						t.Fatalf("leftover %s/%s", m, e.Name())
					}
				}
			}
		})
	}
}

func TestInstallCancelLeavesNothing(t *testing.T) {
	// A server that never finishes; cancellation must abort mid-download.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	archive := testTgz(t, map[string]string{"bin/mailprog": "x"})
	app := testAppFor(srv.URL+"/", archive)
	dir := t.TempDir()
	in := New(filepath.Join(dir, "programs"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := in.Install(ctx, testID(t), app, nil); err == nil {
		t.Fatal("cancelled install succeeded")
	}
	if version := in.FoundVersion(testID(t), app); version != "" {
		t.Fatalf("installed after cancel: %q", version)
	}
}

func TestRedirectPolicy(t *testing.T) {
	// https redirect allowed; http non-loopback refused.
	req, _ := http.NewRequest("GET", "https://example.test/x", nil)
	if err := redirectPolicy(req, nil); err != nil {
		t.Fatalf("https refused: %v", err)
	}
	bad, _ := http.NewRequest("GET", "http://169.254.1.1/x", nil)
	if err := redirectPolicy(bad, nil); err == nil {
		t.Fatal("non-loopback http redirect allowed")
	}
	loop, _ := http.NewRequest("GET", "http://127.0.0.1:9/x", nil)
	if err := redirectPolicy(loop, nil); err != nil {
		t.Fatalf("loopback http refused: %v", err)
	}
}
