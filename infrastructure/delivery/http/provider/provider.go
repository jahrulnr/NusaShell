// Package provider is the WebUI provider-route boundary — list/get reads
// and the full-replace PUT/DELETE mutations, with the sanitized
// projection (key state, never key material or raw refs) owned here.
package provider

import (
	"context"

	"github.com/gin-gonic/gin"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Reader is the read surface — the sanitized ProviderInfo projection,
// never a raw record. *appprovider.ProviderApp satisfies it.
type Reader interface {
	Get(ctx context.Context, id string) (appprovider.ProviderInfo, error)
	List(ctx context.Context) ([]appprovider.ProviderInfo, error)
	ModelList(ctx context.Context, id string) (appprovider.ModelList, error)
	DiscoverUpstreams(ctx context.Context, id, modelID string) ([]dservice.Upstream, error)
}

// Writer is the mutation surface — full-document upsert, catalog
// re-import, credential sign-out, removal, and one model's generation
// defaults. *appprovider.ProviderApp satisfies it.
type Writer interface {
	Upsert(ctx context.Context, in appprovider.ProviderInput) (appprovider.UpsertOutcome, error)
	ImportModels(ctx context.Context, id string) (appprovider.UpsertOutcome, error)
	ClearCredential(ctx context.Context, id string) error
	Delete(ctx context.Context, id string) error
	SetMediaOptions(ctx context.Context, providerID, modelID string, opts valueobject.MediaOptions) error
}

// SignIn is the sign-in surface — device-code sessions and browser
// key consents. *appprovider.ProviderApp satisfies it.
type SignIn interface {
	StartSignIn(ctx context.Context, providerID string) (appprovider.SignInStart, error)
	PollSignIn(ctx context.Context, providerID, sessionID string) (appprovider.SignInStatusResult, error)
	StartKeySignIn(ctx context.Context, providerID string, callbackFor func(sessionID string) string) (appprovider.KeySignInStart, error)
	CompleteKeySignIn(ctx context.Context, providerID, sessionID, code string) appprovider.KeySignInResult
}

// Deps wires the use cases; Reads, Writes, and SignIn are optional — nil
// leaves the corresponding routes unregistered.
type Deps struct {
	Reads  Reader
	Writes Writer
	// SignIn is the device-code sign-in session surface; nil leaves the
	// sign-in routes unregistered.
	SignIn SignIn
	// Media reports media models' generation options; nil leaves the
	// route unregistered.
	Media MediaOptions
	// Jobs is the server-lifecycle context for an accepted delete.
	// A dropped connection must not cancel a removal halfway; server
	// shutdown still cancels it. Nil means Background.
	Jobs context.Context
}

// Register mounts this boundary's routes under /api.
func Register(api *gin.RouterGroup, d Deps) {
	jobs := d.Jobs
	if jobs == nil {
		jobs = context.Background()
	}
	s := &server{reads: d.Reads, writes: d.Writes, signIn: d.SignIn, media: d.Media, jobs: jobs}
	// The model presets are app knowledge, not owner state: the route is
	// static and mounts whatever the read/write surfaces are.
	api.GET("/model-presets", s.presets)
	if d.Reads != nil {
		api.GET("/providers", catalogTransport(s.list))
		api.GET("/providers/:id", s.get)
		api.GET("/providers/:id/models", s.models)
		api.GET("/providers/:id/upstreams", s.upstreams)
	}
	if d.Media != nil {
		api.GET("/providers/:id/media-capabilities", s.mediaCapabilities)
	}
	if d.Writes != nil {
		api.DELETE("/providers/:id", s.delete)
		// PUT and import answer with the write outcome merged into a fresh
		// read projection — a Writes-only composition has no projection to
		// render, so those routes stay unregistered rather than mounting a
		// handler that dereferences a nil reader.
		if d.Reads != nil {
			api.PUT("/providers/:id", s.put)
			api.PUT("/providers/:id/media-options", s.putMediaOptions)
			api.POST("/providers/:id/import-models", s.importModels)
			api.DELETE("/providers/:id/credential", s.signOut)
		}
	}
	if d.SignIn != nil {
		api.POST("/providers/:id/sign-in", s.startSignIn)
		api.GET("/providers/:id/sign-in/:signInId", s.pollSignIn)
		api.POST("/providers/:id/key-sign-in", s.startKeySignIn)
		api.POST("/providers/:id/key-sign-in/:signInId/complete", s.completeKeySignIn)
	}
}

type server struct {
	reads  Reader
	writes Writer
	signIn SignIn
	media  MediaOptions
	jobs   context.Context
}
