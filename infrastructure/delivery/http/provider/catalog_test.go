package provider

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func catalogReader(t *testing.T, models int) *fakeReader {
	t.Helper()
	ms := make([]entity.Model, 0, models)
	for i := 0; i < models; i++ {
		m, err := entity.NewModel(fmt.Sprintf("growth-model-%05d", i))
		if err != nil {
			t.Fatal(err)
		}
		ms = append(ms, m)
	}
	return &fakeReader{infos: []appprovider.ProviderInfo{{
		ID: "big", Name: "Big", Style: enum.StyleCompletion,
		Endpoint: "https://x", Models: ms,
	}}}
}

func doHeaders(r *gin.Engine, path string, headers map[string]string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	r.ServeHTTP(rec, req)
	return rec
}

func gunzip(t *testing.T, b []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("response is not gzip: %v", err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A catalog over 1 KiB compresses when the client accepts gzip: the
// Content-Encoding marks it, and the inflated body is byte-identical to
// the identity answer.
func TestProvidersListGzip(t *testing.T) {
	r := router(Deps{Reads: catalogReader(t, 40)})

	identity := do(r, "GET", "/api/providers")
	if identity.Code != 200 {
		t.Fatalf("identity = %d: %s", identity.Code, identity.Body.String())
	}
	if identity.Header().Get("Content-Encoding") != "" {
		t.Fatal("identity request must not be compressed")
	}
	if identity.Header().Get("ETag") == "" || identity.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("identity must carry ETag and Vary: %v", identity.Header())
	}

	rec := doHeaders(r, "/api/providers", map[string]string{"Accept-Encoding": "br, gzip;q=0.8"})
	if rec.Code != 200 {
		t.Fatalf("gzip = %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	if !bytes.Equal(gunzip(t, rec.Body.Bytes()), identity.Body.Bytes()) {
		t.Fatal("gunzipped body differs from the identity body")
	}
	if got, want := rec.Header().Get("ETag"), identity.Header().Get("ETag"); got != want {
		t.Fatalf("ETag must cover the uncompressed body: %q vs %q", got, want)
	}

	// gzip;q=0 refuses the encoding even when the token is present.
	refused := doHeaders(r, "/api/providers", map[string]string{"Accept-Encoding": "gzip;q=0"})
	if refused.Header().Get("Content-Encoding") != "" {
		t.Fatal("gzip;q=0 must not compress")
	}
}

// Without an Accept-Encoding offering gzip the same catalog answers
// identity — compression is opt-in per request.
func TestProvidersListNoGzipWithoutAcceptEncoding(t *testing.T) {
	r := router(Deps{Reads: catalogReader(t, 40)})
	for _, ae := range []string{"", "identity", "br", "deflate"} {
		rec := doHeaders(r, "/api/providers", map[string]string{"Accept-Encoding": ae})
		if rec.Code != 200 {
			t.Fatalf("Accept-Encoding %q: %d", ae, rec.Code)
		}
		if got := rec.Header().Get("Content-Encoding"); got != "" {
			t.Fatalf("Accept-Encoding %q: Content-Encoding = %q", ae, got)
		}
		var page providerPage
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatalf("Accept-Encoding %q: body is not plain JSON: %v", ae, err)
		}
	}
}

// The ETag is a strong validator over the uncompressed body: identical
// catalogs answer the identical tag, and the tag is the quoted SHA-256 of
// the bytes a client would have received.
func TestProvidersListETagStable(t *testing.T) {
	r := router(Deps{Reads: catalogReader(t, 40)})
	first := do(r, "GET", "/api/providers")
	second := do(r, "GET", "/api/providers")
	tag := first.Header().Get("ETag")
	if tag == "" || tag != second.Header().Get("ETag") {
		t.Fatalf("ETag must be present and stable: %q vs %q", tag, second.Header().Get("ETag"))
	}
	sum := sha256.Sum256(first.Body.Bytes())
	if want := `"` + hex.EncodeToString(sum[:]) + `"`; tag != want {
		t.Fatalf("ETag = %q, want sha256 of body %q", tag, want)
	}
}

// A matching If-None-Match answers 304 with no body and the same ETag —
// the unchanged-catalog reload reads nothing.
func TestProvidersListIfNoneMatch304(t *testing.T) {
	r := router(Deps{Reads: catalogReader(t, 40)})
	first := do(r, "GET", "/api/providers")
	tag := first.Header().Get("ETag")
	if tag == "" {
		t.Fatal("first response must carry an ETag")
	}

	rec := doHeaders(r, "/api/providers", map[string]string{"If-None-Match": tag})
	if rec.Code != http.StatusNotModified {
		t.Fatalf("If-None-Match: want 304, got %d", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("304 must have no body, got %d bytes", rec.Body.Len())
	}
	if got := rec.Header().Get("ETag"); got != tag {
		t.Fatalf("304 ETag = %q, want %q", got, tag)
	}
	if got := rec.Header().Get("Vary"); got != "Accept-Encoding" {
		t.Fatalf("304 Vary = %q", got)
	}

	// The revalidation wins over compression too: still 304, still empty.
	gz := doHeaders(r, "/api/providers", map[string]string{
		"If-None-Match": tag, "Accept-Encoding": "gzip",
	})
	if gz.Code != http.StatusNotModified || gz.Body.Len() != 0 {
		t.Fatalf("gzip + If-None-Match: want empty 304, got %d/%dB", gz.Code, gz.Body.Len())
	}

	// A different tag is an ordinary 200.
	stale := doHeaders(r, "/api/providers", map[string]string{"If-None-Match": `"deadbeef"`})
	if stale.Code != 200 || stale.Body.Len() == 0 {
		t.Fatalf("stale If-None-Match: want 200 with body, got %d/%dB", stale.Code, stale.Body.Len())
	}
}

// A catalog under 1 KiB keeps its plain body even when the client accepts
// gzip — the framing would cost more than it saves — while still carrying
// the ETag.
func TestProvidersListSmallBodyNotCompressed(t *testing.T) {
	r := router(Deps{Reads: &fakeReader{infos: []appprovider.ProviderInfo{
		{ID: "openrouter", Name: "OpenRouter", Style: enum.StyleCompletion,
			Endpoint: "https://openrouter.ai/api/v1", Stream: true},
	}}})
	rec := doHeaders(r, "/api/providers", map[string]string{"Accept-Encoding": "gzip"})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("small body must not compress, Content-Encoding = %q", got)
	}
	if rec.Header().Get("ETag") == "" {
		t.Fatal("small body must still carry an ETag")
	}
	var page providerPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("body must stay plain JSON: %v", err)
	}
}
