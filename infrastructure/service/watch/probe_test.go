//go:build !windows

package watch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestCommandChecks(t *testing.T) {
	p, dir := New(), t.TempDir()
	ctx := context.Background()
	if r := p.Probe(ctx, enum.WatchCommand, "echo up; pwd", dir); !r.Passed || r.Err != "" || !strings.Contains(r.Output, "up") || !strings.Contains(r.Output, dir) {
		t.Fatalf("passing command = %+v", r)
	}
	if r := p.Probe(ctx, enum.WatchCommand, "echo down >&2; exit 3", dir); r.Passed || r.Err != "" || !strings.Contains(r.Output, "down") || !strings.Contains(r.Output, "(exit 3)") {
		t.Fatalf("failing command = %+v", r)
	}
	if r := p.Probe(ctx, enum.WatchCommand, "no-such-command-xyz", dir); r.Err == "" {
		t.Fatalf("missing command = %+v, want a broken check", r)
	}
	if r := p.Probe(ctx, enum.WatchCommand, "head -c 100000 /dev/zero | tr '\\0' a", dir); len(r.Output) > maxOutput+32 || !strings.HasSuffix(r.Output, "(output cut)") {
		t.Fatalf("long output kept %d bytes", len(r.Output))
	}
}

func TestURLChecks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/down" {
			w.WriteHeader(503)
		}
		w.Write([]byte("body"))
	}))
	defer srv.Close()
	p := New()
	if r := p.Probe(context.Background(), enum.WatchURL, srv.URL+"/up", ""); !r.Passed || !strings.HasPrefix(r.Output, "HTTP 200\nbody") {
		t.Fatalf("up = %+v", r)
	}
	if r := p.Probe(context.Background(), enum.WatchURL, srv.URL+"/down", ""); r.Passed || r.Err != "" || !strings.HasPrefix(r.Output, "HTTP 503") {
		t.Fatalf("down = %+v", r)
	}
	srv.Close()
	if r := p.Probe(context.Background(), enum.WatchURL, srv.URL, ""); r.Err == "" {
		t.Fatalf("closed server = %+v, want a broken check", r)
	}
}
