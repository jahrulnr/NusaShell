package cloudidentity

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// testServiceAccount builds a service-account JSON document whose
// token_uri points at the test server and whose key is a throwaway RSA
// pair — enough for the JWT-bearer exchange the token source performs.
func testServiceAccount(t *testing.T, tokenURL string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	raw, err := json.Marshal(map[string]string{
		"type":         "service_account",
		"client_email": "w@p.iam.gserviceaccount.com",
		"private_key":  pemKey,
		"token_uri":    tokenURL,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// A service-account document mints a token through the JWT-bearer
// exchange against its token_uri; a second call answers from the cached
// source without another exchange.
func TestServiceAccountMintsToken(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Ajwt-bearer") {
			t.Errorf("unexpected grant body: %s", body)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"access_token": "ya29.test-token",
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	}))
	defer srv.Close()

	svc := New()
	saJSON := testServiceAccount(t, srv.URL+"/token")
	for i := 0; i < 2; i++ {
		tok, err := svc.AccessToken(context.Background(), valueobject.CloudSourceServiceAccount, saJSON)
		if err != nil {
			t.Fatal(err)
		}
		if tok != "ya29.test-token" {
			t.Fatalf("token = %q", tok)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("token endpoint hits = %d, want 1 (cached)", hits.Load())
	}
}

// A rejected service-account document is an error, not a token.
func TestServiceAccountBadDocument(t *testing.T) {
	svc := New()
	if _, err := svc.AccessToken(context.Background(), valueobject.CloudSourceServiceAccount, "{not json"); err == nil {
		t.Fatal("bad document minted a token")
	}
}

// ADC with GOOGLE_APPLICATION_CREDENTIALS pointing nowhere fails fast —
// the machine has no usable default credential.
func TestADCUnreachable(t *testing.T) {
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "/nonexistent/adc.json")
	svc := New()
	if _, err := svc.AccessToken(context.Background(), valueobject.CloudSourceADC, ""); err == nil {
		t.Fatal("missing ADC file minted a token")
	}
}

// An unknown source is refused before any chain lookup.
func TestUnknownSource(t *testing.T) {
	svc := New()
	if _, err := svc.AccessToken(context.Background(), valueobject.CloudIdentitySource("gcp"), ""); err == nil {
		t.Fatal("unknown source minted a token")
	}
}

// A document rotated under the same vault key mints a fresh source — the
// material digest, not the key name, is the cache identity.
func TestServiceAccountRotation(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		json.NewEncoder(w).Encode(map[string]any{
			"access_token": "ya29.rotated",
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	}))
	defer srv.Close()

	svc := New()
	first := testServiceAccount(t, srv.URL+"/token")
	if _, err := svc.AccessToken(context.Background(), valueobject.CloudSourceServiceAccount, first); err != nil {
		t.Fatal(err)
	}
	// A different document (different key material) is a different
	// credential — it must not answer from the first source's cache.
	second := testServiceAccount(t, srv.URL+"/token")
	if _, err := svc.AccessToken(context.Background(), valueobject.CloudSourceServiceAccount, second); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 2 {
		t.Fatalf("token endpoint hits = %d, want 2", hits.Load())
	}
}
