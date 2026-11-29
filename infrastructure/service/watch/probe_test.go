package watch

import (
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestProbePackageCannotImportAProcessExecutor(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the watcher probe package")
	}
	entries, err := os.ReadDir(filepath.Dir(file))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		path := filepath.Join(filepath.Dir(file), entry.Name())
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if path == "os/exec" {
				t.Fatalf("watcher probe package imports os/exec through %s", entry.Name())
			}
		}
	}
}

func TestCommandCheckNeverExecutes(t *testing.T) {
	proof := filepath.Join(t.TempDir(), "shell-proof.txt")
	r := New().Probe(context.Background(), enum.WatchCommand, fmt.Sprintf("touch %q", proof))
	if r.Err == "" || r.Passed {
		t.Fatalf("command probe = %+v, want an unsupported failure", r)
	}
	if _, err := os.Stat(proof); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("command target created %s (stat error %v)", proof, err)
	}
}

func TestTCPCheckConnectsAndCloses(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	r := New().Probe(context.Background(), enum.WatchTCP, ln.Addr().String())
	if !r.Passed || r.Err != "" || r.Output != "connected" {
		t.Fatalf("TCP connect = %+v", r)
	}
	if err := ln.(*net.TCPListener).SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var b [1]byte
	n, err := conn.Read(b[:])
	if n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("successful TCP connection read %d bytes, %v; want immediate EOF", n, err)
	}
}

func TestTCPRefusalIsAKnownFailure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	target := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	r := New().Probe(context.Background(), enum.WatchTCP, target)
	if r.Passed || r.Err != "" || r.Output != "connection refused" {
		t.Fatalf("TCP refusal = %+v, want a known failure", r)
	}
}

func TestTCPInvalidTargetIsBroken(t *testing.T) {
	if r := New().Probe(context.Background(), enum.WatchTCP, "not-a-host-port"); r.Err == "" || r.Passed || r.Output != "" {
		t.Fatalf("invalid TCP target = %+v, want broken", r)
	}
}

func TestURLChecks(t *testing.T) {
	var redirected atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/down":
			w.WriteHeader(503)
		case "/redirect":
			w.Header().Set("Location", "/up")
			w.WriteHeader(http.StatusFound)
		case "/up":
			redirected.Add(1)
		}
		w.Write([]byte("body"))
	}))
	defer srv.Close()
	p := New()
	if r := p.Probe(context.Background(), enum.WatchURL, srv.URL+"/up"); !r.Passed || !strings.HasPrefix(r.Output, "HTTP 200\nbody") {
		t.Fatalf("up = %+v", r)
	}
	if r := p.Probe(context.Background(), enum.WatchURL, srv.URL+"/down"); r.Passed || r.Err != "" || !strings.HasPrefix(r.Output, "HTTP 503") {
		t.Fatalf("down = %+v", r)
	}
	redirected.Store(0)
	if r := p.Probe(context.Background(), enum.WatchURL, srv.URL+"/redirect"); !r.Passed || r.Err != "" || !strings.HasPrefix(r.Output, "HTTP 302") {
		t.Fatalf("redirect = %+v", r)
	}
	if redirected.Load() != 0 {
		t.Fatal("URL probe followed a redirect")
	}
	srv.Close()
	if r := p.Probe(context.Background(), enum.WatchURL, srv.URL); r.Err == "" || r.Passed {
		t.Fatalf("closed server = %+v, want a broken check", r)
	}
}

func TestURLOutputIsCapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", maxOutput*2)))
	}))
	defer srv.Close()
	r := New().Probe(context.Background(), enum.WatchURL, srv.URL)
	if r.Err != "" || len(r.Output) > maxOutput || !strings.HasSuffix(r.Output, "(output cut)") {
		t.Fatalf("large URL output kept %d bytes, suffix %q, err %q", len(r.Output), r.Output[max(0, len(r.Output)-20):], r.Err)
	}
}

func TestURLTimeoutIsBroken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	r := New().Probe(ctx, enum.WatchURL, srv.URL)
	if r.Err == "" || r.Passed || r.Output != "" {
		t.Fatalf("timed out URL = %+v, want broken", r)
	}
}
