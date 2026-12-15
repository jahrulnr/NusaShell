package enum

// CredentialKind identifies the sign-in material a provider carries: no
// credential, a static api key, an account sign-in (oauth tokens), or a
// cloud identity (ADC / service account resolved by the vendor chain).
type CredentialKind string

const (
	CredentialNone          CredentialKind = "none"
	CredentialAPIKey        CredentialKind = "api_key"
	CredentialOAuth         CredentialKind = "oauth"
	CredentialCloudIdentity CredentialKind = "cloud_identity"
)

func (k CredentialKind) String() string { return string(k) }

func ParseCredentialKind(v string) (CredentialKind, bool) {
	switch k := CredentialKind(v); k {
	case CredentialNone, CredentialAPIKey, CredentialOAuth, CredentialCloudIdentity:
		return k, true
	}
	return "", false
}

// CredentialState is what a provider's credential can do right now, read
// against a caller-supplied clock: unset (nothing stored), a static key
// that always works, a sign-in whose access token is usable, or a sign-in
// that must be renewed by the owner before any call can run.
type CredentialState string

const (
	CredentialUnset       CredentialState = "unset"
	CredentialAPIKeySet   CredentialState = "api_key_set"
	CredentialSignedIn    CredentialState = "signed_in"
	CredentialNeedsSignIn CredentialState = "needs_sign_in"
)

func (s CredentialState) String() string { return string(s) }

func ParseCredentialState(v string) (CredentialState, bool) {
	switch s := CredentialState(v); s {
	case CredentialUnset, CredentialAPIKeySet, CredentialSignedIn, CredentialNeedsSignIn:
		return s, true
	}
	return "", false
}
