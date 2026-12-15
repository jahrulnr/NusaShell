package repoprovider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// credentialVaultRecord is the vault encoding of a non-literal credential —
// an account sign-in or a cloud identity — the only place the JSON shape
// lives. A raw api key is stored as itself; a value that starts with "{"
// must decode as this record.
type credentialVaultRecord struct {
	Kind         string `json:"kind"` // "oauth" or "cloud_identity"
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token,omitempty"`
	ClientID     string `json:"client_id,omitempty"`
	ExpiresAt    string `json:"expires_at,omitempty"` // RFC 3339, empty when zero
	AccountID    string `json:"account_id,omitempty"`
	Email        string `json:"email,omitempty"`
	Name         string `json:"name,omitempty"`
	Revoked      bool   `json:"revoked,omitempty"`
	// Cloud identity fields — Source is "adc" or "service_account";
	// VaultRef names the vault entry holding the service-account JSON
	// (bare key, e.g. "provider/<id>/cloud_identity"), empty for adc.
	Source   string `json:"source,omitempty"`
	VaultRef string `json:"vault_ref,omitempty"`
}

// encodeCredential renders c as its vault value: an api key byte for byte,
// an oauth sign-in or cloud identity as the JSON record. A none credential
// encodes nothing — callers delete the entry instead of writing it.
func encodeCredential(c valueobject.Credential) string {
	switch c.Kind() {
	case enum.CredentialOAuth:
		t, _ := c.OAuth()
		rec := credentialVaultRecord{
			Kind:         "oauth",
			AccessToken:  t.AccessToken,
			RefreshToken: t.RefreshToken,
			ClientID:     t.ClientID,
			AccountID:    t.Account.ID,
			Email:        t.Account.Email,
			Name:         t.Account.Name,
			Revoked:      t.Revoked,
		}
		if !t.ExpiresAt.IsZero() {
			rec.ExpiresAt = t.ExpiresAt.UTC().Format(time.RFC3339)
		}
		raw, _ := json.Marshal(rec) // strings and a bool cannot fail to encode
		return string(raw)
	case enum.CredentialCloudIdentity:
		ci, _ := c.CloudIdentity()
		rec := credentialVaultRecord{
			Kind:     "cloud_identity",
			Source:   string(ci.Source),
			VaultRef: ci.VaultRef,
		}
		raw, _ := json.Marshal(rec)
		return string(raw)
	}
	return c.APIKey()
}

// decodeCredential reads the resolved vault value back into a Credential.
// providerID names the record in a malformed-credential error. A trimmed
// value starting with "{" must be a credential record — valid JSON, a kind
// this build knows, and a parseable expires_at when set; anything else
// starting with "{" is a stored credential this build cannot read, not an
// api key. Every other non-empty value is literal api-key material; "" is
// none.
func decodeCredential(providerID, resolved string) (valueobject.Credential, error) {
	trimmed := strings.TrimSpace(resolved)
	if !strings.HasPrefix(trimmed, "{") {
		return valueobject.NewAPIKeyCredential(resolved), nil
	}
	var rec credentialVaultRecord
	if err := json.Unmarshal([]byte(trimmed), &rec); err != nil {
		return valueobject.Credential{}, fmt.Errorf("provider %q: stored credential is malformed: %v", providerID, err)
	}
	switch rec.Kind {
	case "oauth":
		var expiresAt time.Time
		if rec.ExpiresAt != "" {
			t, err := time.Parse(time.RFC3339, rec.ExpiresAt)
			if err != nil {
				return valueobject.Credential{}, fmt.Errorf("provider %q: stored credential is malformed: expires_at %q", providerID, rec.ExpiresAt)
			}
			expiresAt = t
		}
		return valueobject.NewOAuthCredential(valueobject.OAuthToken{
			AccessToken:  rec.AccessToken,
			RefreshToken: rec.RefreshToken,
			ClientID:     rec.ClientID,
			ExpiresAt:    expiresAt,
			Account: valueobject.OAuthAccount{
				ID:    rec.AccountID,
				Email: rec.Email,
				Name:  rec.Name,
			},
			Revoked: rec.Revoked,
		}), nil
	case "cloud_identity":
		cred, err := valueobject.NewCloudIdentityCredential(
			valueobject.CloudIdentitySource(rec.Source), rec.VaultRef)
		if err != nil {
			return valueobject.Credential{}, fmt.Errorf("provider %q: stored credential is malformed: %v", providerID, err)
		}
		return cred, nil
	default:
		return valueobject.Credential{}, fmt.Errorf("provider %q: stored credential is malformed: kind %q", providerID, rec.Kind)
	}
}

// SaveCredential writes c to the provider's vault entry under
// ProviderSecretKey(providerID) — the same slot the record's apiKey
// reference names. A none credential deletes the entry and a missing one
// is already clean. The vault write does not touch the provider record:
// the reference it names does not change when the material inside rotates.
func (r *ProviderRepository) SaveCredential(ctx context.Context, providerID string, c valueobject.Credential) error {
	if err := validID(providerID); err != nil {
		return err
	}
	if r.secrets == nil {
		return apperror.NewInternalError("provider credential storage unconfigured",
			fmt.Errorf("credential for %q requires a secret store", providerID))
	}
	key := drepo.ProviderSecretKey(providerID)
	if c.Kind() == enum.CredentialNone {
		if err := r.secrets.Delete(ctx, key); err != nil &&
			apperror.As(err).StatusCode() != apperror.StatusNotFound {
			return err
		}
		return nil
	}
	return r.secrets.Set(ctx, key, encodeCredential(c))
}
