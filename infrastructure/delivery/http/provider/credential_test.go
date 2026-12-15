package provider

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// credentialFixture wires a real app over an in-memory vault, so the
// projection exercises the same Inspect→decode path production reads
// take rather than a hand-built ProviderInfo.
type credentialFixture struct {
	r       *gin.Engine
	app     *appprovider.ProviderApp
	repo    drepo.Provider
	secrets drepo.SecretStore
}

func newCredentialFixture(t *testing.T) *credentialFixture {
	t.Helper()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	repo := repoprovider.NewProviderRepository(t.TempDir(), secrets)
	app := appprovider.New(repo, secrets, nil, nil, nil, nil, nil)
	return &credentialFixture{
		r:       router(Deps{Reads: app, Writes: app}),
		app:     app,
		repo:    repo,
		secrets: secrets,
	}
}

// seedProvider writes the record through the real Upsert — apiKey ""
// leaves the credential unset.
func (f *credentialFixture) seedProvider(t *testing.T, id, apiKey string) {
	t.Helper()
	in := appprovider.ProviderInput{
		ID: id, Name: "G", Style: enum.StyleCompletion, Endpoint: "https://x",
	}
	if apiKey != "" {
		in.ApiKey = &apiKey
	}
	if _, err := f.app.Upsert(context.Background(), in); err != nil {
		t.Fatalf("seed upsert: %v", err)
	}
}

// seedOAuth gives the provider an account sign-in: the record first
// holds a vaulted api key (the canonical secret: ref), then the vault
// entry is overwritten with the oauth encoding — the shape a signed-in
// provider stores.
func (f *credentialFixture) seedOAuth(t *testing.T, id string, tok valueobject.OAuthToken) {
	t.Helper()
	f.seedProvider(t, id, "seed-placeholder")
	if err := f.repo.SaveCredential(context.Background(), id,
		valueobject.NewOAuthCredential(tok)); err != nil {
		t.Fatalf("seed oauth: %v", err)
	}
}

func (f *credentialFixture) getCredential(t *testing.T, id string) map[string]any {
	t.Helper()
	rec := do(f.r, "GET", "/api/providers/"+id)
	if rec.Code != 200 {
		t.Fatalf("get = %d: %s", rec.Code, rec.Body.String())
	}
	var doc struct {
		Credential map[string]any `json:"credential"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Credential == nil {
		t.Fatal("credential object missing from the projection")
	}
	return doc.Credential
}

func wantCredential(t *testing.T, cred map[string]any, kind, state, source string) {
	t.Helper()
	if cred["kind"] != kind || cred["state"] != state {
		t.Fatalf("credential = %v, want kind %q state %q", cred, kind, state)
	}
	got, _ := cred["source"].(string)
	if got != source {
		t.Fatalf("credential.source = %q, want %q (full: %v)", got, source, cred)
	}
	if kind != "oauth" {
		if _, present := cred["account"]; present {
			t.Fatalf("account must be absent for kind %q: %v", kind, cred)
		}
	}
}

// T1 — no credential → kind none, state unset, no source, no account.
func TestCredentialNoneUnset(t *testing.T) {
	f := newCredentialFixture(t)
	f.seedProvider(t, "g", "")
	wantCredential(t, f.getCredential(t, "g"), "none", "unset", "")
}

// T2 — a vaulted api key → api_key/api_key_set, source vaulted.
func TestCredentialVaultedAPIKey(t *testing.T) {
	f := newCredentialFixture(t)
	f.seedProvider(t, "g", "sk-live-abc123")
	wantCredential(t, f.getCredential(t, "g"), "api_key", "api_key_set", "vaulted")
}

// T3 — an env: reference that resolves → api_key/api_key_set, source env.
func TestCredentialEnvSource(t *testing.T) {
	f := newCredentialFixture(t)
	t.Setenv("NUSASHELL_T3_PROVIDER_KEY", "sk-from-env")
	f.seedProvider(t, "g", "env:NUSASHELL_T3_PROVIDER_KEY")
	wantCredential(t, f.getCredential(t, "g"), "api_key", "api_key_set", "env")
}

// T4 — an env: reference whose variable is missing → broken, source env.
func TestCredentialEnvMissingBroken(t *testing.T) {
	f := newCredentialFixture(t)
	f.seedProvider(t, "g", "env:NUSASHELL_T4_MISSING_KEY")
	wantCredential(t, f.getCredential(t, "g"), "api_key", "broken", "env")
}

// T5 — a secret: reference whose vault entry is missing → broken,
// source vaulted.
func TestCredentialVaultEntryMissingBroken(t *testing.T) {
	f := newCredentialFixture(t)
	f.seedProvider(t, "g", "secret:provider/g/api_key")
	wantCredential(t, f.getCredential(t, "g"), "api_key", "broken", "vaulted")
}

// T6 — a valid oauth sign-in → kind oauth, state signed_in, account
// carries email and name.
func TestCredentialOAuthSignedIn(t *testing.T) {
	f := newCredentialFixture(t)
	f.seedOAuth(t, "g", valueobject.OAuthToken{
		AccessToken:  "access-material",
		RefreshToken: "refresh-material",
		ClientID:     "oaiapp_test123",
		ExpiresAt:    time.Now().Add(time.Hour),
		Account:      valueobject.OAuthAccount{ID: "acct-1", Email: "owner@example.com", Name: "Owner"},
	})
	cred := f.getCredential(t, "g")
	wantCredential(t, cred, "oauth", "signed_in", "")
	account, ok := cred["account"].(map[string]any)
	if !ok {
		t.Fatalf("oauth credential must carry account: %v", cred)
	}
	if account["email"] != "owner@example.com" || account["name"] != "Owner" {
		t.Fatalf("account = %v", account)
	}
	for k := range cred {
		if strings.Contains(k, "client") {
			t.Fatalf("credential projection must not carry the client id: %v", cred)
		}
	}
}

// T7 — an oauth sign-in that needs renewal → needs_sign_in, account
// still present.
func TestCredentialOAuthNeedsSignIn(t *testing.T) {
	f := newCredentialFixture(t)
	f.seedOAuth(t, "g", valueobject.OAuthToken{
		AccessToken: "access-material",
		Account:     valueobject.OAuthAccount{Email: "owner@example.com", Name: "Owner"},
		Revoked:     true,
	})
	cred := f.getCredential(t, "g")
	wantCredential(t, cred, "oauth", "needs_sign_in", "")
	if _, ok := cred["account"].(map[string]any); !ok {
		t.Fatalf("needs_sign_in must still carry account: %v", cred)
	}
}

// T8 — redaction: unique sentinel tokens never appear in any response
// body; the email does, and only inside account.email.
func TestCredentialRedaction(t *testing.T) {
	f := newCredentialFixture(t)
	const (
		access  = "AT-SENTINEL-9f8e7d6c5b4a"
		refresh = "RT-SENTINEL-1a2b3c4d5e6f"
		email   = "t8-owner-SENTINEL@example.com"
		name    = "T8-SENTINEL-NAME"
		acctID  = "acct-SENTINEL-ID"
	)
	f.seedOAuth(t, "g", valueobject.OAuthToken{
		AccessToken:  access,
		RefreshToken: refresh,
		ExpiresAt:    time.Now().Add(time.Hour),
		Account:      valueobject.OAuthAccount{ID: acctID, Email: email, Name: name},
	})
	rec := do(f.r, "GET", "/api/providers/g")
	if rec.Code != 200 {
		t.Fatalf("get = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, leak := range []string{access, refresh, acctID, "secret:provider", "env:"} {
		if strings.Contains(body, leak) {
			t.Fatalf("response leaks %q: %s", leak, body)
		}
	}
	var doc struct {
		Credential struct {
			Account struct {
				Email string `json:"email"`
				Name  string `json:"name"`
			} `json:"account"`
		} `json:"credential"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Credential.Account.Email != email || doc.Credential.Account.Name != name {
		t.Fatalf("account = %+v, want email %q name %q", doc.Credential.Account, email, name)
	}
}

// T9 — DELETE on an oauth provider → 200 with kind none; the vault
// entry is gone and the record's apiKey reference is empty.
func TestDeleteCredentialOAuth(t *testing.T) {
	f := newCredentialFixture(t)
	f.seedOAuth(t, "g", valueobject.OAuthToken{
		AccessToken:  "access-material",
		RefreshToken: "refresh-material",
		ExpiresAt:    time.Now().Add(time.Hour),
		Account:      valueobject.OAuthAccount{Email: "owner@example.com"},
	})
	// A body is tolerated — the route ignores it.
	rec := doJSON(f.r, "DELETE", "/api/providers/g/credential", `{"ignored":true}`)
	if rec.Code != 200 {
		t.Fatalf("delete = %d: %s", rec.Code, rec.Body.String())
	}
	var doc struct {
		Credential map[string]any `json:"credential"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Credential["kind"] != "none" {
		t.Fatalf("credential after sign-out = %v", doc.Credential)
	}
	snap, err := f.repo.Inspect(context.Background(), "g")
	if err != nil {
		t.Fatal(err)
	}
	if snap.ApiKeyRef != "" {
		t.Fatalf("record apiKey ref = %q, want empty", snap.ApiKeyRef)
	}
	if _, err := f.secrets.Get(context.Background(), drepo.ProviderSecretKey("g")); err == nil {
		t.Fatal("vault entry still present after sign-out")
	}
}

// T10 — DELETE is idempotent: a second call on the cleared provider
// still answers 200.
func TestDeleteCredentialTwice(t *testing.T) {
	f := newCredentialFixture(t)
	f.seedProvider(t, "g", "sk-live-abc123")
	for i := 0; i < 2; i++ {
		rec := do(f.r, "DELETE", "/api/providers/g/credential")
		if rec.Code != 200 {
			t.Fatalf("delete %d = %d: %s", i+1, rec.Code, rec.Body.String())
		}
	}
	wantCredential(t, f.getCredential(t, "g"), "none", "unset", "")
}

// T11 — DELETE on an unknown id → 404, same as the other routes.
func TestDeleteCredentialUnknown404(t *testing.T) {
	f := newCredentialFixture(t)
	rec := do(f.r, "DELETE", "/api/providers/nope/credential")
	if rec.Code != 404 {
		t.Fatalf("delete unknown = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

// T12 — PUT with apiKey absent keeps an oauth credential: the tri-state
// rule is unchanged by the sign-out route.
func TestPutAbsentAPIKeyKeepsOAuth(t *testing.T) {
	f := newCredentialFixture(t)
	f.seedOAuth(t, "g", valueobject.OAuthToken{
		AccessToken:  "access-material",
		RefreshToken: "refresh-material",
		ExpiresAt:    time.Now().Add(time.Hour),
		Account:      valueobject.OAuthAccount{Email: "owner@example.com", Name: "Owner"},
	})
	rec := doJSON(f.r, "PUT", "/api/providers/g",
		`{"name":"G","style":"completion","endpoint":"https://x","models":[]}`)
	if rec.Code != 200 {
		t.Fatalf("put = %d: %s", rec.Code, rec.Body.String())
	}
	cred := f.getCredential(t, "g")
	wantCredential(t, cred, "oauth", "signed_in", "")
	if _, ok := cred["account"].(map[string]any); !ok {
		t.Fatalf("oauth account must survive the PUT: %v", cred)
	}
}

// T13 — PUT with apiKey "" clears an api key to kind none.
func TestPutEmptyAPIKeyClears(t *testing.T) {
	f := newCredentialFixture(t)
	f.seedProvider(t, "g", "sk-live-abc123")
	rec := doJSON(f.r, "PUT", "/api/providers/g",
		`{"name":"G","style":"completion","endpoint":"https://x","apiKey":"","models":[]}`)
	if rec.Code != 200 {
		t.Fatalf("put = %d: %s", rec.Code, rec.Body.String())
	}
	wantCredential(t, f.getCredential(t, "g"), "none", "unset", "")
	snap, err := f.repo.Inspect(context.Background(), "g")
	if err != nil {
		t.Fatal(err)
	}
	if snap.ApiKeyRef != "" {
		t.Fatalf("record apiKey ref = %q, want empty", snap.ApiKeyRef)
	}
}

// T14 — PUT with a credential object stores a cloud identity; the
// projection reports kind cloud_identity with the source, never the
// document.
func TestPutCloudIdentityServiceAccount(t *testing.T) {
	f := newCredentialFixture(t)
	saJSON := `{"type":"service_account","client_email":"w@p.iam.gserviceaccount.com"}`
	rec := doJSON(f.r, "PUT", "/api/providers/g",
		`{"name":"G","style":"generatecontent","endpoint":"https://aiplatform.googleapis.com/v1","credential":{"source":"service_account","serviceAccount":`+strconv.Quote(saJSON)+`},"models":[]}`)
	if rec.Code != 200 {
		t.Fatalf("put = %d: %s", rec.Code, rec.Body.String())
	}
	wantCredential(t, f.getCredential(t, "g"), "cloud_identity", "signed_in", "service_account")
	// The JSON stays in the vault — the projection must not echo it.
	if strings.Contains(rec.Body.String()+f.getCredential(t, "g")["source"].(string), "client_email") {
		t.Fatal("service-account JSON leaked into the projection")
	}
	snap, err := f.repo.Inspect(context.Background(), "g")
	if err != nil {
		t.Fatal(err)
	}
	ci, ok := snap.Credential.CloudIdentity()
	if !ok || ci.Source != valueobject.CloudSourceServiceAccount {
		t.Fatalf("stored credential = %+v ok=%v", ci, ok)
	}
	if got, err := f.secrets.Get(context.Background(), "provider/g/cloud_identity"); err != nil || got != saJSON {
		t.Fatalf("vaulted SA JSON = %q, %v", got, err)
	}
}

// T15 — adc needs no document; the projection reports source adc.
func TestPutCloudIdentityADC(t *testing.T) {
	f := newCredentialFixture(t)
	rec := doJSON(f.r, "PUT", "/api/providers/g",
		`{"name":"G","style":"generatecontent","endpoint":"https://aiplatform.googleapis.com/v1","credential":{"source":"adc"},"models":[]}`)
	if rec.Code != 200 {
		t.Fatalf("put = %d: %s", rec.Code, rec.Body.String())
	}
	wantCredential(t, f.getCredential(t, "g"), "cloud_identity", "signed_in", "adc")
}

// T16 — credential and apiKey in one document is a 400.
func TestPutCredentialAndAPIKeyConflict(t *testing.T) {
	f := newCredentialFixture(t)
	rec := doJSON(f.r, "PUT", "/api/providers/g",
		`{"name":"G","style":"completion","endpoint":"https://x","apiKey":"sk-x","credential":{"source":"adc"},"models":[]}`)
	if rec.Code != 400 {
		t.Fatalf("put = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

// T17 — a PUT without credential keeps the stored cloud identity, the
// same keep rule apiKey nil follows.
func TestPutAbsentCredentialKeepsCloud(t *testing.T) {
	f := newCredentialFixture(t)
	rec := doJSON(f.r, "PUT", "/api/providers/g",
		`{"name":"G","style":"generatecontent","endpoint":"https://aiplatform.googleapis.com/v1","credential":{"source":"adc"},"models":[]}`)
	if rec.Code != 200 {
		t.Fatalf("seed put = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(f.r, "PUT", "/api/providers/g",
		`{"name":"G2","style":"generatecontent","endpoint":"https://aiplatform.googleapis.com/v1","models":[]}`)
	if rec.Code != 200 {
		t.Fatalf("keep put = %d: %s", rec.Code, rec.Body.String())
	}
	wantCredential(t, f.getCredential(t, "g"), "cloud_identity", "signed_in", "adc")
}
