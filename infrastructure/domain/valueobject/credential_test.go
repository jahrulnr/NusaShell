package valueobject

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestCredentialZeroIsUnset(t *testing.T) {
	var c Credential
	if c.Kind() != enum.CredentialNone {
		t.Fatalf("Kind = %s, want none", c.Kind())
	}
	if c.State(time.Now()) != enum.CredentialUnset {
		t.Fatalf("State = %s, want unset", c.State(time.Now()))
	}
	if c.APIKey() != "" {
		t.Fatalf("APIKey = %q, want empty", c.APIKey())
	}
	if _, ok := c.OAuth(); ok {
		t.Fatal("OAuth ok = true, want false")
	}
}

func TestCredentialAPIKey(t *testing.T) {
	c := NewAPIKeyCredential("sk-test")
	if c.State(time.Now()) != enum.CredentialAPIKeySet {
		t.Fatalf("State = %s, want api_key_set", c.State(time.Now()))
	}
	if c.APIKey() != "sk-test" {
		t.Fatalf("APIKey = %q", c.APIKey())
	}
	if NewAPIKeyCredential("").Kind() != enum.CredentialNone {
		t.Fatal("empty key must build the zero credential")
	}
}

func oauthCred(expiry time.Time, refresh string, revoked bool) Credential {
	return NewOAuthCredential(OAuthToken{
		AccessToken:  "at-secret",
		RefreshToken: refresh,
		ExpiresAt:    expiry,
		Account:      OAuthAccount{ID: "acct-1", Email: "a@b.c", Name: "A"},
		Revoked:      revoked,
	})
}

func TestCredentialOAuthStates(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		cred Credential
		want enum.CredentialState
	}{
		{"expiry in the future", oauthCred(now.Add(time.Hour), "rt", false), enum.CredentialSignedIn},
		{"expired with refresh token", oauthCred(now.Add(-time.Hour), "rt", false), enum.CredentialSignedIn},
		{"expired without refresh token", oauthCred(now.Add(-time.Hour), "", false), enum.CredentialNeedsSignIn},
		{"revoked with refresh token", oauthCred(now.Add(time.Hour), "rt", true), enum.CredentialNeedsSignIn},
	}
	for _, tc := range cases {
		if got := tc.cred.State(now); got != tc.want {
			t.Errorf("%s: State = %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestCredentialNeverPrintsMaterial(t *testing.T) {
	c := oauthCred(time.Now().Add(time.Hour), "rt-secret", false)
	tok, _ := c.OAuth()
	tok.ClientID = "client-id-secret"
	c = c.WithOAuth(tok)
	for _, s := range []string{
		fmt.Sprintf("%v", c),
		fmt.Sprintf("%+v", c),
		fmt.Sprintf("%#v", c),
	} {
		for _, leak := range []string{"at-secret", "rt-secret", "client-id-secret"} {
			if strings.Contains(s, leak) {
				t.Fatalf("format %q leaked %q", s, leak)
			}
		}
	}
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"at-secret", "rt-secret", "client-id-secret"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("json %s leaked %q", raw, leak)
		}
	}
}

func TestNewCloudIdentityCredentialValidation(t *testing.T) {
	cases := []struct {
		name      string
		source    CloudIdentitySource
		vaultRef  string
		wantErr   string
		wantState enum.CredentialState
	}{
		{"adc clean", CloudSourceADC, "", "", enum.CredentialSignedIn},
		{"adc with ref", CloudSourceADC, "provider/x/cloud_identity", "cloud identity: adc takes no vault reference", enum.CredentialUnset},
		{"service account", CloudSourceServiceAccount, "provider/x/cloud_identity", "", enum.CredentialSignedIn},
		{"service account no ref", CloudSourceServiceAccount, "", "cloud identity: service_account needs a vault reference", enum.CredentialUnset},
		{"unknown source", CloudIdentitySource("gcp"), "", "cloud identity: source must be adc or service_account", enum.CredentialUnset},
		{"empty source", "", "", "cloud identity: source must be adc or service_account", enum.CredentialUnset},
	}
	for _, tc := range cases {
		c, err := NewCloudIdentityCredential(tc.source, tc.vaultRef)
		if tc.wantErr != "" {
			if err == nil || err.Error() != tc.wantErr {
				t.Errorf("%s: err = %v, want %q", tc.name, err, tc.wantErr)
			}
			if c.Kind() != enum.CredentialNone {
				t.Errorf("%s: refused credential kind = %s, want none", tc.name, c.Kind())
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: unexpected err %v", tc.name, err)
			continue
		}
		if c.Kind() != enum.CredentialCloudIdentity {
			t.Errorf("%s: Kind = %s, want cloud_identity", tc.name, c.Kind())
		}
		ci, ok := c.CloudIdentity()
		if !ok || ci.Source != tc.source || ci.VaultRef != tc.vaultRef {
			t.Errorf("%s: CloudIdentity = %+v ok=%v", tc.name, ci, ok)
		}
		if got := c.State(time.Now()); got != tc.wantState {
			t.Errorf("%s: State = %s, want %s", tc.name, got, tc.wantState)
		}
		// The accessors of other kinds stay closed.
		if _, ok := c.OAuth(); ok {
			t.Errorf("%s: OAuth ok on cloud_identity", tc.name)
		}
		if c.APIKey() != "" {
			t.Errorf("%s: APIKey on cloud_identity = %q", tc.name, c.APIKey())
		}
	}
}

func TestCredentialCloudIdentityRoundTrip(t *testing.T) {
	c, err := NewCloudIdentityCredential(CloudSourceServiceAccount, "provider/p/cloud_identity")
	if err != nil {
		t.Fatal(err)
	}
	// WithOAuth/WithAPIKey-shaped mutations must not leak across kinds.
	if got := c.WithOAuth(OAuthToken{AccessToken: "x"}); got.Kind() != enum.CredentialCloudIdentity {
		t.Fatalf("WithOAuth changed kind to %s", got.Kind())
	}
}
