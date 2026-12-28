// Package appprovider is the provider management plane: registrations,
// edits, catalog updates, and removals for the API providers
// conversations run on. It is the sibling of appconversation — that app
// resolves a room's provider to serve turns; this one owns the lifecycle
// of the providers themselves.
//
// Credential rule: key material is write-only here and lives in the
// SecretStore — the provider record carries only its "secret:<key>" name.
// Upsert performs the vault CRUD itself (set on literal, delete on
// clear); keep-on-update carries the stored ref verbatim so env:/secret:
// indirections survive. Get/List answer a sanitized projection — KeyRef
// exposes the key name, never the resolved material — so transports can
// render "configured" without a key ever crossing the boundary.
package appprovider

import (
	"sync"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// ProviderApp fronts the drepo.Provider port plus the SecretStore the
// records reference by name. Unlike conversations there is no
// per-resource worker — providers are few, ops are single record writes,
// and the repository already serializes them.
//
// mu serializes each inspect→save read-modify-write (Upsert carries
// stored hidden fields forward; Delete can interleave mid-window). It
// is process-local by nature — a CLI process editing the same store
// concurrently is outside its reach.
type ProviderApp struct {
	providers drepo.Provider
	secrets   drepo.SecretStore
	catalog   dservice.ModelCatalog
	mu        sync.Mutex
	// oauth refreshes account sign-ins; nil means refresh is unavailable.
	oauth OAuthRefresher
	// signIn resolves the vendor device-code authorizer for a provider;
	// nil, or a false answer, means the provider has no sign-in.
	signIn DeviceAuthorizerFor
	// keySignIn resolves the vendor browser key-sign-in authorizer for a
	// provider; nil, or a false answer, means the provider has none.
	keySignIn KeyAuthorizerFor
	// cloud mints cloud-identity access tokens (ADC / service account);
	// nil means cloud credentials cannot produce a bearer.
	cloud CloudIdentityTokens
	// signInSessions holds pending device-code sign-ins in memory — a
	// restart drops them and the owner starts a new sign-in.
	// keySignIns holds pending browser key sign-ins the same way.
	signInMu       sync.Mutex
	signInSessions map[string]*signInSession
	keySignIns     map[string]*keySignInSession
	// refreshLocks serializes CredentialFor refreshes per provider id.
	refreshLocks sync.Map
	// onChange hears about every committed change to a provider record — a
	// save, a catalog merge, a removal. It is set once at composition; nil is
	// allowed.
	onChange func(providerID string)
	// threadDefault reads the provider and model new threads start on, for
	// the catalog's current row (UseThreadDefault); nil means none is known.
	threadDefault func() (providerID, modelID string, err error)
}

func New(providers drepo.Provider, secrets drepo.SecretStore, catalog dservice.ModelCatalog, oauth OAuthRefresher, signIn DeviceAuthorizerFor, keySignIn KeyAuthorizerFor, cloud CloudIdentityTokens) *ProviderApp {
	return &ProviderApp{
		providers:      providers,
		secrets:        secrets,
		catalog:        catalog,
		oauth:          oauth,
		signIn:         signIn,
		keySignIn:      keySignIn,
		cloud:          cloud,
		signInSessions: map[string]*signInSession{},
		keySignIns:     map[string]*keySignInSession{},
	}
}

// OnChange sets the socket broadcast hook. It is called after every committed
// change; nil is allowed.
func (app *ProviderApp) OnChange(fn func(providerID string)) { app.onChange = fn }

func (app *ProviderApp) changed(providerID string) {
	if app.onChange != nil {
		app.onChange(providerID)
	}
}
