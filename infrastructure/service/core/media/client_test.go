package coremedia

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

func provider(t *testing.T, endpoint string) *aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider("p", "", endpoint, enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	p.SetCredential(valueobject.NewAPIKeyCredential("secret"))
	return &p
}

func TestURL(t *testing.T) {
	p := provider(t, "https://openrouter.ai/api/v1/")
	for in, want := range map[string]string{
		"images":                         "https://openrouter.ai/api/v1/images",
		"/api/v1/videos/j/content?i=0":   "https://openrouter.ai/api/v1/videos/j/content?i=0",
		"https://cdn.example/x.mp4?sig=": "https://cdn.example/x.mp4?sig=",
	} {
		if got := URL(p, in); got != want {
			t.Errorf("URL(%q) = %q, want %q", in, got, want)
		}
	}
}

// A pre-signed link on another host must not receive the provider key.
func TestDownloadKeepsKeyOnProviderHost(t *testing.T) {
	var auth, ua string
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		ua = r.Header.Get("User-Agent")
		_, _ = w.Write([]byte("data"))
	}))
	defer foreign.Close()
	c := New(Options{})
	// The provider lives on "localhost"; the server answers on 127.0.0.1.
	p := provider(t, strings.Replace(foreign.URL, "127.0.0.1", "localhost", 1)+"/v1")
	got, err := c.Download(context.Background(), p, "secret", enum.APIOpenAI, foreign.URL+"/x", 1<<10)
	if err != nil || string(got.Body) != "data" {
		t.Fatalf("got %q, %v", got.Body, err)
	}
	if auth != "" {
		t.Fatalf("foreign host received %q", auth)
	}
	if ua != wire.UserAgent() {
		t.Fatalf("foreign host User-Agent = %q, want %q", ua, wire.UserAgent())
	}
	// A link on the provider's own host goes through Do: the key rides and
	// the User-Agent is the same.
	auth = ""
	if _, err := c.Download(context.Background(), p, "secret", enum.APIOpenAI,
		strings.Replace(foreign.URL, "127.0.0.1", "localhost", 1)+"/y", 1<<10); err != nil {
		t.Fatalf("same-host download: %v", err)
	}
	if auth != "Bearer secret" {
		t.Fatalf("provider host auth = %q, want the key", auth)
	}
	if ua != wire.UserAgent() {
		t.Fatalf("provider host User-Agent = %q, want %q", ua, wire.UserAgent())
	}
	if _, err := c.Download(context.Background(), p, "secret", enum.APIOpenAI, foreign.URL+"/x", 2); err == nil {
		t.Fatal("download past the limit accepted")
	}
	if _, err := c.Download(context.Background(), p, "secret", enum.APIOpenAI, "file:///etc/passwd", 1<<10); err == nil {
		t.Fatal("non-http URL accepted")
	}
}

func TestEnvelopeErrorAndMediaType(t *testing.T) {
	if err := EnvelopeError([]byte(`{"data":[]}`)); err != nil {
		t.Fatalf("clean body flagged: %v", err)
	}
	if err := EnvelopeError([]byte(`{"error":{"message":"quota","code":402}}`)); err == nil || err.Error() != "quota" {
		t.Fatalf("err = %v", err)
	}
	if err := EnvelopeError([]byte(`{"error":"bad model"}`)); err == nil || err.Error() != "bad model" {
		t.Fatalf("err = %v", err)
	}
	if got := MediaType("", []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"/>`)); got != "image/svg+xml" {
		t.Fatalf("svg sniffed as %s", got)
	}
	if got := MediaType("application/octet-stream", []byte("\x89PNG\r\n\x1a\n")); got != "image/png" {
		t.Fatalf("png sniffed as %s", got)
	}
}

// The media client builds its default transport without a Proxy, so a
// loopback provider is never sent through HTTP_PROXY/HTTPS_PROXY — the
// same guarantee the text client gives the local-models-only rule
// (ADR-0021).
func TestClientIgnoresEnvironmentProxy(t *testing.T) {
	var hits int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("NO_PROXY", "")

	p := provider(t, server.URL)
	res, err := New(Options{}).Do(context.Background(), p, "secret", Request{
		Method: http.MethodGet, Path: "/v1/ping", Log: "proxy-test",
	})
	if err != nil {
		t.Fatalf("loopback media call through dead proxy env: %v", err)
	}
	if res.Status != http.StatusOK || atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("status %d hits %d", res.Status, hits)
	}
}
