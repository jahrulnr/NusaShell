package benchmark

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// stubRetryTiming shrinks the retry schedule for tests that must not
// sleep real seconds; restored on cleanup.
func stubRetryTiming(t *testing.T, backoff []time.Duration, timeout time.Duration) {
	t.Helper()
	oldBackoff, oldTimeout := retryBackoff, requestTimeout
	retryBackoff, requestTimeout = backoff, timeout
	t.Cleanup(func() { retryBackoff, requestTimeout = oldBackoff, oldTimeout })
}

func TestArenaFetchRetriesTransient(t *testing.T) {
	stubRetryTiming(t, []time.Duration{time.Millisecond, time.Millisecond}, time.Second)
	var calls atomic.Int32
	var sawUA atomic.Value
	page := arenaPageJSON([]arenaRow{{"GPT-5", 1500, "2026-11-22"}}, 1, false)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawUA.Store(r.Header.Get("User-Agent"))
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()

	got, err := NewArena(srv.URL, srv.Client()).Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("requests = %d, want 3 (two 503s then 200)", calls.Load())
	}
	if ua := sawUA.Load(); ua != wire.UserAgent() {
		t.Fatalf("User-Agent = %q, want %q", ua, wire.UserAgent())
	}
	if len(got.Entries) != 1 || got.Entries[0].Score != 1500 {
		t.Fatalf("entries = %+v", got.Entries)
	}
}

func TestArenaFetchErrorHasNoURL(t *testing.T) {
	stubRetryTiming(t, []time.Duration{time.Millisecond, time.Millisecond}, time.Second)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	_, err := NewArena(srv.URL, srv.Client()).Fetch(context.Background())
	if err == nil {
		t.Fatal("expected error on persistent 503")
	}
	if calls.Load() != 3 {
		t.Fatalf("requests = %d, want 3 attempts", calls.Load())
	}
	msg := err.Error()
	for _, want := range []string{"after 3 attempts", "HTTP 503"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error %q missing %q", msg, want)
		}
	}
	for _, bad := range []string{srv.URL, "datasets-server", "?"} {
		if strings.Contains(msg, bad) {
			t.Fatalf("error %q leaks %q", msg, bad)
		}
	}
}

func TestArenaFetchClientErrorNotRetried(t *testing.T) {
	stubRetryTiming(t, []time.Duration{time.Millisecond, time.Millisecond}, time.Second)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	_, err := NewArena(srv.URL, srv.Client()).Fetch(context.Background())
	if err == nil {
		t.Fatal("expected error on 400")
	}
	if calls.Load() != 1 {
		t.Fatalf("requests = %d, want 1 (4xx is not retried)", calls.Load())
	}
	if !strings.Contains(err.Error(), "HTTP 400") {
		t.Fatalf("error = %q, want HTTP 400", err.Error())
	}
}

func TestArenaFetchTimeoutReason(t *testing.T) {
	stubRetryTiming(t, []time.Duration{time.Millisecond, time.Millisecond}, 50*time.Millisecond)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(300 * time.Millisecond)
	}))
	defer srv.Close()

	_, err := NewArena(srv.URL, srv.Client()).Fetch(context.Background())
	if err == nil {
		t.Fatal("expected error on hung upstream")
	}
	if calls.Load() != 3 {
		t.Fatalf("requests = %d, want 3 attempts", calls.Load())
	}
	msg := err.Error()
	if !strings.Contains(msg, "context deadline exceeded") || !strings.Contains(msg, "after 3 attempts") {
		t.Fatalf("error = %q, want deadline reason with attempt count", msg)
	}
	if strings.Contains(msg, srv.URL) || strings.Contains(msg, "?") {
		t.Fatalf("error %q leaks the URL", msg)
	}
}
