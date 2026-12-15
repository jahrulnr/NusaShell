package valueobject

import (
	"errors"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// ErrRefreshRevoked is what an OAuth refresh returns when the vendor refuses
// the refresh token for good. Only this error makes a credential need sign-in.
var ErrRefreshRevoked = errors.New("oauth refresh token revoked")

// ErrSignInRefused is what a device-code poll returns when the vendor refuses
// the sign-in for good — the owner declined, or the vendor denied it. Only
// this error fails a sign-in session; every other poll failure is transient.
var ErrSignInRefused = errors.New("sign-in refused")

// OAuthAccount identifies the vendor account a sign-in belongs to.
type OAuthAccount struct {
	ID    string
	Email string
	Name  string
}

// OAuthToken is an account sign-in's material. Its fields never leave the
// domain except through the repository's encoding.
type OAuthToken struct {
	AccessToken  string
	RefreshToken string
	// ClientID is the client id the vendor issued to this install for this
	// account. Refresh must present it. Empty for a vendor that issues none.
	ClientID  string
	ExpiresAt time.Time // zero when the vendor did not say
	Account   OAuthAccount
	Revoked   bool // a refresh was refused for good: the account must sign in again
}

// CloudIdentitySource names where a cloud identity's credential material
// comes from: the machine's Application Default Credentials, or a service
// account JSON document held in the vault.
type CloudIdentitySource string

const (
	CloudSourceADC            CloudIdentitySource = "adc"
	CloudSourceServiceAccount CloudIdentitySource = "service_account"
)

// CloudIdentity is a provider's cloud sign-in material: which identity
// source answers, and — for a service account — the vault reference to
// its JSON key document. The JSON itself never enters the domain; it is
// read through the vault at token time. Its fields never leave the domain
// except through the repository's encoding.
type CloudIdentity struct {
	Source   CloudIdentitySource
	VaultRef string
}

// Credential is a provider's sign-in material. Fields are unexported.
type Credential struct {
	kind   enum.CredentialKind
	apiKey string
	oauth  OAuthToken
	cloud  CloudIdentity
}

// NewAPIKeyCredential builds an api-key credential; an empty key is no
// credential at all.
func NewAPIKeyCredential(key string) Credential {
	if key == "" {
		return Credential{}
	}
	return Credential{kind: enum.CredentialAPIKey, apiKey: key}
}

// NewOAuthCredential builds an account sign-in credential.
func NewOAuthCredential(t OAuthToken) Credential {
	return Credential{kind: enum.CredentialOAuth, oauth: t}
}

// NewCloudIdentityCredential builds a cloud-identity credential. source
// must be adc or service_account; a service account needs the vault
// reference to its JSON key document, and adc takes none.
func NewCloudIdentityCredential(source CloudIdentitySource, vaultRef string) (Credential, error) {
	switch source {
	case CloudSourceADC:
		if vaultRef != "" {
			return Credential{}, errors.New("cloud identity: adc takes no vault reference")
		}
	case CloudSourceServiceAccount:
		if vaultRef == "" {
			return Credential{}, errors.New("cloud identity: service_account needs a vault reference")
		}
	default:
		return Credential{}, errors.New("cloud identity: source must be adc or service_account")
	}
	return Credential{kind: enum.CredentialCloudIdentity, cloud: CloudIdentity{Source: source, VaultRef: vaultRef}}, nil
}

func (c Credential) Kind() enum.CredentialKind {
	if c.kind == "" {
		return enum.CredentialNone
	}
	return c.kind
}

// APIKey is the static key — "" unless the kind is api_key.
func (c Credential) APIKey() string {
	if c.Kind() != enum.CredentialAPIKey {
		return ""
	}
	return c.apiKey
}

// OAuth is the account sign-in's token — ok only for kind oauth.
func (c Credential) OAuth() (OAuthToken, bool) {
	if c.Kind() != enum.CredentialOAuth {
		return OAuthToken{}, false
	}
	return c.oauth, true
}

// CloudIdentity is the cloud sign-in's source and vault reference — ok
// only for kind cloud_identity.
func (c Credential) CloudIdentity() (CloudIdentity, bool) {
	if c.Kind() != enum.CredentialCloudIdentity {
		return CloudIdentity{}, false
	}
	return c.cloud, true
}

// WithOAuth replaces the token of an oauth credential; any other kind is
// returned unchanged.
func (c Credential) WithOAuth(t OAuthToken) Credential {
	if c.Kind() != enum.CredentialOAuth {
		return c
	}
	c.oauth = t
	return c
}

// State reads the credential against now: a revoked sign-in, or one whose
// refresh token is gone and whose access token already expired, needs the
// owner to sign in again.
func (c Credential) State(now time.Time) enum.CredentialState {
	switch c.Kind() {
	case enum.CredentialNone:
		return enum.CredentialUnset
	case enum.CredentialAPIKey:
		return enum.CredentialAPIKeySet
	case enum.CredentialCloudIdentity:
		// The material is a source reference, not a token — there is no
		// stored expiry or revocation to read. An identity that cannot
		// produce a token fails the call, not this projection.
		return enum.CredentialSignedIn
	}
	if c.oauth.Revoked {
		return enum.CredentialNeedsSignIn
	}
	if c.oauth.RefreshToken == "" && !c.oauth.ExpiresAt.IsZero() && c.oauth.ExpiresAt.Before(now) {
		return enum.CredentialNeedsSignIn
	}
	return enum.CredentialSignedIn
}

// String never carries the material — diagnostics may log a credential's
// kind, never its tokens.
func (c Credential) String() string { return "credential(" + c.Kind().String() + ")" }

func (c Credential) GoString() string { return c.String() }
