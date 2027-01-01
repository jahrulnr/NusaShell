package download

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func quick(c *http.Client) Resumable {
	return Resumable{Client: c, Stall: 300 * time.Millisecond, Tries: 3, Wait: time.Millisecond}
}

// A link that drops every few bytes still ends with the whole file, and each
// connection asks only for what is missing.
func TestFetchContinuesAfterEveryDrop(t *testing.T) {
	content := bytes.Repeat([]byte("nusa"), 5000)
	var starts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		from := 0
		if rng := r.Header.Get("Range"); rng != "" {
			fmt.Sscanf(rng, "bytes=%d-", &from)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, len(content)-1, len(content)))
		}
		starts = append(starts, r.Header.Get("Range"))
		w.Header().Set("Content-Length", fmt.Sprint(len(content)-from))
		if from > 0 {
			w.WriteHeader(http.StatusPartialContent)
		}
		_, _ = w.Write(content[from:min(from+6000, len(content))])
	}))
	defer srv.Close()
	dst := filepath.Join(t.TempDir(), "m.part")
	if err := quick(srv.Client()).Fetch(context.Background(), srv.URL, dst, int64(len(content)), nil); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, content) {
		t.Fatalf("got %d bytes, want %d", len(got), len(content))
	}
	if len(starts) != 4 || starts[0] != "" || starts[1] != "bytes=6000-" {
		t.Fatalf("requests = %v", starts)
	}
}

func TestFetchStartsOverWhenTheServerCannotResume(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("fresh")) }))
	defer srv.Close()
	dst := filepath.Join(t.TempDir(), "m.part")
	if err := os.WriteFile(dst, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := quick(srv.Client()).Fetch(context.Background(), srv.URL, dst, 5, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "fresh" {
		t.Fatalf("got %q", got)
	}
}

func TestFetchGivesUp(t *testing.T) {
	calls := 0
	code := http.StatusNotFound
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(code) }))
	defer srv.Close()
	dst := filepath.Join(t.TempDir(), "m.part")
	err := quick(srv.Client()).Fetch(context.Background(), srv.URL, dst, 5, nil)
	if status, ok := errors.AsType[*StatusError](err); !ok || status.Code != 404 || calls != 1 {
		t.Fatalf("404: %v after %d calls", err, calls)
	}
	calls, code = 0, http.StatusBadGateway
	if err := quick(srv.Client()).Fetch(context.Background(), srv.URL, dst, 5, nil); err == nil || calls != 3 {
		t.Fatalf("502: %v after %d calls", err, calls)
	}
}

// A connection that goes silent is dropped instead of hanging for good.
func TestFetchLeavesASilentConnection(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			w.Header().Set("Content-Range", "bytes 2-4/5")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("llo"))
			return
		}
		w.Header().Set("Content-Length", "5")
		_, _ = w.Write([]byte("he"))
		w.(http.Flusher).Flush()
		<-release
	}))
	defer srv.Close()
	defer close(release)
	dst := filepath.Join(t.TempDir(), "m.part")
	if err := quick(srv.Client()).Fetch(context.Background(), srv.URL, dst, 5, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "hello" {
		t.Fatalf("got %q", got)
	}
}

func TestFetchRefusesALargerFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("much too long")) }))
	defer srv.Close()
	err := quick(srv.Client()).Fetch(context.Background(), srv.URL, filepath.Join(t.TempDir(), "m.part"), 5, nil)
	if err == nil || !strings.Contains(err.Error(), "larger") {
		t.Fatalf("err = %v", err)
	}
}
