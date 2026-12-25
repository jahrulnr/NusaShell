package openrouter

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// O1 — NewFlow mints a verifier that decodes to 32 bytes and a consent URL
// carrying the callback, the S256 method, and the matching challenge.
func TestO1NewFlowBuildsPKCEURL(t *testing.T) {
	a := NewKeyAuthorizer("https://openrouter.ai", nil)
	callback := "https://nusa.example/cb/session?x=1&y=2"
	flow, err := a.NewFlow(callback)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(flow.CodeVerifier)
	if err != nil || len(raw) != 32 {
		t.Fatalf("verifier decodes to %d bytes (err %v), want 32", len(raw), err)
	}
	u, err := url.Parse(flow.AuthorizeURL)
	if err != nil {
		t.Fatalf("authorize URL %q: %v", flow.AuthorizeURL, err)
	}
	if u.Scheme != "https" || u.Host != "openrouter.ai" || u.Path != "/auth" {
		t.Fatalf("authorize URL = %q, want https://openrouter.ai/auth", flow.AuthorizeURL)
	}
	q := u.Query()
	if got := q.Get("callback_url"); got != callback {
		t.Fatalf("callback_url = %q, want %q", got, callback)
	}
	if got := q.Get("code_challenge_method"); got != "S256" {
		t.Fatalf("code_challenge_method = %q, want S256", got)
	}
	sum := sha256.Sum256([]byte(flow.CodeVerifier))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	if got := q.Get("code_challenge"); got != want {
		t.Fatalf("code_challenge = %q, want %q", got, want)
	}
}

// O2 — Exchange posts the exact JSON body to /api/v1/auth/keys and returns
// the key.
func TestO2ExchangePostsCodeAndVerifier(t *testing.T) {
	var gotMethod, gotPath, gotType, gotBody, gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotType = r.Header.Get("Content-Type")
		gotUA = r.Header.Get("User-Agent")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"key":"sk-or-test-key"}`)
	}))
	defer srv.Close()

	a := NewKeyAuthorizer(srv.URL, srv.Client())
	key, err := a.Exchange(context.Background(), "the-code", "the-verifier")
	if err != nil {
		t.Fatal(err)
	}
	if key != "sk-or-test-key" {
		t.Fatalf("key = %q", key)
	}
	if gotMethod != http.MethodPost || gotPath != "/api/v1/auth/keys" {
		t.Fatalf("request = %s %s, want POST /api/v1/auth/keys", gotMethod, gotPath)
	}
	if gotType != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", gotType)
	}
	if gotUA != wire.UserAgent() {
		t.Fatalf("User-Agent = %q, want %q", gotUA, wire.UserAgent())
	}
	want := `{"code":"the-code","code_verifier":"the-verifier","code_challenge_method":"S256"}`
	if gotBody != want {
		t.Fatalf("body = %s, want %s", gotBody, want)
	}
}

// O3 — a non-2xx answer is an error that never carries the vendor body.
func TestO3ExchangeErrorOmitsBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"error":"vendor-detail-SENTINEL"}`)
	}))
	defer srv.Close()

	a := NewKeyAuthorizer(srv.URL, srv.Client())
	_, err := a.Exchange(context.Background(), "c", "v")
	if err == nil {
		t.Fatal("403 exchange must fail")
	}
	if !strings.Contains(err.Error(), "status 403") {
		t.Fatalf("err = %q, want it to name the status", err)
	}
	if strings.Contains(err.Error(), "vendor-detail-SENTINEL") {
		t.Fatalf("err leaks the vendor body: %q", err)
	}
}

// O4 — a 200 answer without a key is an error.
func TestO4ExchangeEmptyKeyFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"key":""}`)
	}))
	defer srv.Close()

	a := NewKeyAuthorizer(srv.URL, srv.Client())
	if _, err := a.Exchange(context.Background(), "c", "v"); err == nil {
		t.Fatal("empty-key answer must fail")
	}
}
