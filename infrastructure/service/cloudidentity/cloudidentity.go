// Package cloudidentity mints access tokens for cloud-identity provider
// credentials: Google Application Default Credentials, or a service-account
// JSON document the vault holds. It implements
// appprovider.CloudIdentityTokens — the token source caches and refreshes
// inside golang.org/x/oauth2/google, and the minted token is never
// persisted.
package cloudidentity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"sync"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// scope is the one cloud-platform scope every cloud-identity call asks for.
const scope = "https://www.googleapis.com/auth/cloud-platform"

// Service is the CloudIdentityTokens implementation. One TokenSource per
// credential material — ADC state or service-account document — because a
// source already caches its token until expiry.
type Service struct {
	mu      sync.Mutex
	sources map[string]oauth2.TokenSource
}

func New() *Service {
	return &Service{sources: map[string]oauth2.TokenSource{}}
}

// AccessToken returns a bearer token for source. serviceAccountJSON is the
// vaulted document for service_account and empty for adc. Lookup failures —
// no default credentials, a rejected document, a refused exchange — are
// errors; nothing here distinguishes them for the caller.
func (s *Service) AccessToken(ctx context.Context, source valueobject.CloudIdentitySource, serviceAccountJSON string) (string, error) {
	key, err := materialKey(source, serviceAccountJSON)
	if err != nil {
		return "", err
	}
	ts, err := s.tokenSource(ctx, key, source, serviceAccountJSON)
	if err != nil {
		return "", err
	}
	tok, err := ts.Token()
	if err != nil {
		// A dead source (revoked refresh, rotated document) must not be
		// served forever — drop it so the next call rebuilds from the
		// current ADC state or vault document.
		s.mu.Lock()
		delete(s.sources, key)
		s.mu.Unlock()
		return "", fmt.Errorf("cloud identity token: %w", err)
	}
	return tok.AccessToken, nil
}

// materialKey fingerprints the credential material a TokenSource belongs
// to. adc keys on the env var that redirects the default chain — a changed
// GOOGLE_APPLICATION_CREDENTIALS must not keep serving the old source —
// and service_account keys on the document's digest, so a rotated key
// file mints a fresh source.
func materialKey(source valueobject.CloudIdentitySource, serviceAccountJSON string) (string, error) {
	switch source {
	case valueobject.CloudSourceADC:
		return "adc\x00" + os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"), nil
	case valueobject.CloudSourceServiceAccount:
		sum := sha256.Sum256([]byte(serviceAccountJSON))
		return "sa\x00" + hex.EncodeToString(sum[:]), nil
	default:
		return "", fmt.Errorf("unknown cloud identity source %q", source)
	}
}

// tokenSource returns the cached TokenSource for key, building it from the
// vendor chain on first use. Lookup errors are not cached — a transient
// metadata-server miss must not poison the material.
func (s *Service) tokenSource(ctx context.Context, key string, source valueobject.CloudIdentitySource, serviceAccountJSON string) (oauth2.TokenSource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ts, ok := s.sources[key]; ok {
		return ts, nil
	}
	var creds *google.Credentials
	var err error
	switch source {
	case valueobject.CloudSourceADC:
		creds, err = google.FindDefaultCredentials(ctx, scope)
	case valueobject.CloudSourceServiceAccount:
		creds, err = google.CredentialsFromJSON(ctx, []byte(serviceAccountJSON), scope)
	}
	if err != nil {
		return nil, fmt.Errorf("cloud identity %s: %w", source, err)
	}
	ts := creds.TokenSource
	s.sources[key] = ts
	return ts, nil
}
