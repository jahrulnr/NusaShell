// Package openrouter adapts OpenRouter's browser key sign-in: the owner
// consents on openrouter.ai and the server trades the returned code — with
// the PKCE verifier it alone holds — for a normal API key.
package openrouter

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// KeyAuthorizer implements appprovider.KeyAuthorizer for OpenRouter.
type KeyAuthorizer struct {
	base   string
	client *http.Client
}

// NewKeyAuthorizer builds the adapter. base is "https://openrouter.ai" in
// production; tests pass an httptest URL. A nil client gets a 15 second
// timeout.
func NewKeyAuthorizer(base string, client *http.Client) *KeyAuthorizer {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &KeyAuthorizer{base: base, client: client}
}

var _ appprovider.KeyAuthorizer = (*KeyAuthorizer)(nil)

// NewFlow mints the PKCE verifier and the consent URL that returns the
// owner to callbackURL. The verifier is base64url of 32 random bytes; the
// challenge is base64url of its SHA-256 — OpenRouter's S256 exchange.
func (a *KeyAuthorizer) NewFlow(callbackURL string) (appprovider.KeyFlow, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return appprovider.KeyFlow{}, err
	}
	verifier := base64.RawURLEncoding.EncodeToString(b[:])
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	return appprovider.KeyFlow{
		AuthorizeURL: a.base + "/auth?callback_url=" + url.QueryEscape(callbackURL) +
			"&code_challenge=" + challenge + "&code_challenge_method=S256",
		CodeVerifier: verifier,
	}, nil
}

// Exchange trades the returned code and the held verifier for the API key.
// A non-2xx answer reports only its status — the vendor body never crosses.
func (a *KeyAuthorizer) Exchange(ctx context.Context, code, codeVerifier string) (string, error) {
	payload, err := json.Marshal(struct {
		Code                string `json:"code"`
		CodeVerifier        string `json:"code_verifier"`
		CodeChallengeMethod string `json:"code_challenge_method"`
	}{Code: code, CodeVerifier: codeVerifier, CodeChallengeMethod: "S256"})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base+"/api/v1/auth/keys", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", wire.UserAgent())
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("openrouter key exchange: status %d", resp.StatusCode)
	}
	var ans struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(raw, &ans); err != nil {
		return "", fmt.Errorf("openrouter key exchange: decode answer: %w", err)
	}
	if ans.Key == "" {
		return "", fmt.Errorf("openrouter key exchange: no key in answer")
	}
	return ans.Key, nil
}
