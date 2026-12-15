package repoprovider

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

func oauthToken() valueobject.OAuthToken {
	return valueobject.OAuthToken{
		AccessToken:  "at-secret",
		RefreshToken: "rt-secret",
		ExpiresAt:    time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
		Account:      valueobject.OAuthAccount{ID: "acct-1", Email: "dev@example.com", Name: "Dev"},
		Revoked:      true,
	}
}

// R1: an api key encodes byte for byte — no JSON wrapping.
func TestCredentialEncodeAPIKeyByteEqual(t *testing.T) {
	c := valueobject.NewAPIKeyCredential("sk-raw-key")
	if got := encodeCredential(c); got != "sk-raw-key" {
		t.Fatalf("encodeCredential = %q, want the raw key", got)
	}
}

// R2: an oauth credential round-trips tokens, account, expiry, and the
// revoked flag through encode → decode.
func TestCredentialEncodeDecodeOAuthRoundtrip(t *testing.T) {
	in := valueobject.NewOAuthCredential(oauthToken())
	decoded, err := decodeCredential("p", encodeCredential(in))
	if err != nil {
		t.Fatal(err)
	}
	got, ok := decoded.OAuth()
	if !ok || decoded.Kind() != enum.CredentialOAuth {
		t.Fatalf("decoded kind = %v ok=%v", decoded.Kind(), ok)
	}
	want := oauthToken()
	if got.AccessToken != want.AccessToken || got.RefreshToken != want.RefreshToken ||
		!got.ExpiresAt.Equal(want.ExpiresAt) || got.Revoked != want.Revoked ||
		got.Account != want.Account {
		t.Fatalf("decoded token = %+v, want %+v", got, want)
	}
}

// R3: the stored oauth JSON names its kind.
func TestOAuthVaultRecordHasKind(t *testing.T) {
	raw := encodeCredential(valueobject.NewOAuthCredential(oauthToken()))
	var rec map[string]any
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		t.Fatal(err)
	}
	if rec["kind"] != "oauth" {
		t.Fatalf("stored credential kind = %v, want \"oauth\"", rec["kind"])
	}
}

// R4: a stored value that is not JSON and does not start with "{" is an
// api key — even when it happens to be valid JSON of another shape.
func TestDecodeNonBraceIsAPIKey(t *testing.T) {
	for _, stored := range []string{"sk-live", "plain json [1,2]", "  padded-key  "} {
		c, err := decodeCredential("p", stored)
		if err != nil {
			t.Fatalf("decodeCredential(%q) = %v", stored, err)
		}
		if c.Kind() != enum.CredentialAPIKey || c.APIKey() != stored {
			t.Fatalf("decodeCredential(%q) = %v key %q", stored, c.Kind(), c.APIKey())
		}
	}
}

// R5: a "{"-leading value that is not valid JSON is a malformed stored
// credential — the error names the provider and says so.
func TestDecodeMalformedBraceIsError(t *testing.T) {
	for _, stored := range []string{"{not json", `{"kind":"oauth","expires_at":`, "  {  "} {
		_, err := decodeCredential("prov-x", stored)
		if err == nil || !strings.Contains(err.Error(), "prov-x") ||
			!strings.Contains(err.Error(), "stored credential is malformed") {
			t.Fatalf("decodeCredential(%q) = %v, want malformed-credential error naming prov-x", stored, err)
		}
	}
}

// R6: a "{"-leading value whose kind is not "oauth" — including a
// well-formed record of another kind and an expires_at that does not
// parse — is the same malformed error, never an api key.
func TestDecodeNonOAuthKindIsError(t *testing.T) {
	for _, stored := range []string{
		`{"kind":"api_key","access_token":"x"}`,
		`{"kind":"oauth","expires_at":"not-a-time"}`,
		`{}`,
	} {
		_, err := decodeCredential("prov-y", stored)
		if err == nil || !strings.Contains(err.Error(), "prov-y") ||
			!strings.Contains(err.Error(), "stored credential is malformed") {
			t.Fatalf("decodeCredential(%q) = %v, want malformed-credential error naming prov-y", stored, err)
		}
	}
}

// R7: SaveCredential with a none credential deletes the vault entry, and
// deleting an already-missing entry is not an error.
func TestSaveCredentialNoneDeletes(t *testing.T) {
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer secrets.Close()
	repo := NewProviderRepository(t.TempDir(), secrets).(*ProviderRepository)
	ctx := context.Background()
	key := "provider/g/api_key"

	if err := secrets.Set(ctx, key, "material"); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveCredential(ctx, "g", valueobject.Credential{}); err != nil {
		t.Fatalf("SaveCredential none = %v", err)
	}
	if _, err := secrets.Get(ctx, key); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("vault entry survived none credential: %v", err)
	}
	// Missing entry is already clean — the second delete must not fail.
	if err := repo.SaveCredential(ctx, "g", valueobject.Credential{}); err != nil {
		t.Fatalf("SaveCredential none on missing entry = %v", err)
	}
}

// The vault write and the Load read agree end to end: a provider saved
// with an api key references the vault slot, and SaveCredential rotating
// that slot to an oauth sign-in hydrates back through the same reference.
func TestSaveCredentialLoadRoundtrip(t *testing.T) {
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer secrets.Close()
	repo := NewProviderRepository(t.TempDir(), secrets)
	ctx := context.Background()

	g, err := aggregate.NewProvider("g", "n", "https://x", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	g.SetCredential(valueobject.NewAPIKeyCredential("sk-first"))
	if err := repo.Save(ctx, &g); err != nil {
		t.Fatal(err)
	}
	want := valueobject.NewOAuthCredential(oauthToken())
	if err := repo.SaveCredential(ctx, "g", want); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Load(ctx, "g")
	if err != nil {
		t.Fatal(err)
	}
	gt, ok := got.Credential().OAuth()
	if !ok {
		t.Fatalf("loaded credential kind = %v, want oauth", got.Credential().Kind())
	}
	wt := oauthToken()
	if gt.AccessToken != wt.AccessToken || gt.RefreshToken != wt.RefreshToken ||
		!gt.ExpiresAt.Equal(wt.ExpiresAt) || gt.Account != wt.Account || gt.Revoked != wt.Revoked {
		t.Fatalf("loaded token = %+v, want %+v", gt, wt)
	}
}

// R8: an issued client id round-trips through encode → decode with the
// rest of the token.
func TestCredentialEncodeDecodeOAuthClientID(t *testing.T) {
	in := oauthToken()
	in.ClientID = "oaiapp_test123"
	decoded, err := decodeCredential("p", encodeCredential(valueobject.NewOAuthCredential(in)))
	if err != nil {
		t.Fatal(err)
	}
	got, ok := decoded.OAuth()
	if !ok {
		t.Fatalf("decoded kind = %v, want oauth", decoded.Kind())
	}
	if got.ClientID != "oaiapp_test123" || got.AccessToken != in.AccessToken ||
		got.RefreshToken != in.RefreshToken || !got.ExpiresAt.Equal(in.ExpiresAt) ||
		got.Account != in.Account || got.Revoked != in.Revoked {
		t.Fatalf("decoded token = %+v, want %+v", got, in)
	}
}

// R9: a vault record written before client_id existed decodes with an
// empty ClientID and no error.
func TestDecodeOAuthWithoutClientID(t *testing.T) {
	stored := `{"kind":"oauth","access_token":"at","refresh_token":"rt","account_id":"a1","email":"e@x","name":"E"}`
	c, err := decodeCredential("p", stored)
	if err != nil {
		t.Fatal(err)
	}
	tok, ok := c.OAuth()
	if !ok {
		t.Fatalf("decoded kind = %v, want oauth", c.Kind())
	}
	if tok.ClientID != "" {
		t.Fatalf("ClientID = %q, want empty", tok.ClientID)
	}
}

// R10: an empty ClientID encodes with no client_id key in the JSON.
func TestEncodeOAuthEmptyClientIDOmitsKey(t *testing.T) {
	raw := encodeCredential(valueobject.NewOAuthCredential(oauthToken()))
	var rec map[string]any
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		t.Fatal(err)
	}
	if _, present := rec["client_id"]; present {
		t.Fatalf("client_id must be absent when empty: %s", raw)
	}
}

// C1: a cloud identity round-trips its source and vault reference through
// the vault record — adc carries no ref, service_account carries the key.
func TestCloudIdentityRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name     string
		source   valueobject.CloudIdentitySource
		vaultRef string
	}{
		{"adc", valueobject.CloudSourceADC, ""},
		{"service_account", valueobject.CloudSourceServiceAccount, "provider/g/cloud_identity"},
	} {
		cred, err := valueobject.NewCloudIdentityCredential(tc.source, tc.vaultRef)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		encoded := encodeCredential(cred)
		var rec map[string]any
		if err := json.Unmarshal([]byte(encoded), &rec); err != nil {
			t.Fatalf("%s: encoded %q is not JSON: %v", tc.name, encoded, err)
		}
		if rec["kind"] != "cloud_identity" {
			t.Fatalf("%s: kind = %v", tc.name, rec["kind"])
		}
		got, err := decodeCredential("g", encoded)
		if err != nil {
			t.Fatalf("%s: decode: %v", tc.name, err)
		}
		ci, ok := got.CloudIdentity()
		if !ok || ci.Source != tc.source || ci.VaultRef != tc.vaultRef {
			t.Fatalf("%s: decoded %+v ok=%v", tc.name, ci, ok)
		}
	}
}

// C2: a cloud_identity record whose fields violate the domain rules is a
// malformed stored credential — the same error class as a bad oauth record.
func TestDecodeCloudIdentityMalformed(t *testing.T) {
	for _, stored := range []string{
		`{"kind":"cloud_identity","source":"bogus"}`,
		`{"kind":"cloud_identity","source":"service_account"}`,
		`{"kind":"cloud_identity","source":"adc","vault_ref":"provider/g/cloud_identity"}`,
	} {
		if _, err := decodeCredential("prov-z", stored); err == nil ||
			!strings.Contains(err.Error(), "stored credential is malformed") {
			t.Fatalf("decodeCredential(%q) = %v, want malformed-credential error", stored, err)
		}
	}
}
