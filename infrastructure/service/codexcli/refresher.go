package codexcli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// refreshRevokedCodes are the vendor error codes that mean the refresh
// token is dead for good — the account must sign in again.
var refreshRevokedCodes = map[string]bool{
	"invalid_grant":             true,
	"refresh_token_expired":     true,
	"refresh_token_invalidated": true,
	"refresh_token_reused":      true,
	"invalid_refresh_token":     true,
	"token_expired":             true,
}

// Refresher implements appprovider.OAuthRefresher for the Codex CLI token
// family: a JSON POST of client_id + grant_type + refresh_token.
type Refresher struct {
	tokenURL string
	client   *http.Client
}

// NewRefresher builds the refresher; a nil client gets a 15-second timeout.
func NewRefresher(tokenURL string, client *http.Client) *Refresher {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &Refresher{tokenURL: tokenURL, client: client}
}

var _ appprovider.OAuthRefresher = (*Refresher)(nil)

// refreshAnswer is the token endpoint's 200 body. The answer carries no
// account_id — the account id always stays the stored one.
type refreshAnswer struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
}

// Refresh exchanges the refresh token for fresh material. The new access
// token and its expiry always replace the old; the refresh token is
// replaced only when the answer rotates it; the account identity refreshes
// from the id_token when one comes back.
func (r *Refresher) Refresh(ctx context.Context, _ *aggregate.Provider, t valueobject.OAuthToken) (valueobject.OAuthToken, error) {
	if t.ClientID == "" {
		return valueobject.OAuthToken{}, fmt.Errorf("codex refresh: credential carries no client id")
	}
	body, err := json.Marshal(map[string]string{
		"client_id":     t.ClientID,
		"grant_type":    "refresh_token",
		"refresh_token": t.RefreshToken,
	})
	if err != nil {
		return valueobject.OAuthToken{}, fmt.Errorf("codex refresh: encode request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.tokenURL, bytes.NewReader(body))
	if err != nil {
		return valueobject.OAuthToken{}, fmt.Errorf("codex refresh: build request")
	}
	req.Header.Set("User-Agent", wire.UserAgent())
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		return valueobject.OAuthToken{}, fmt.Errorf("codex refresh: request failed")
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var probe struct {
			Error string `json:"error"`
		}
		if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized {
			_ = json.NewDecoder(resp.Body).Decode(&probe)
			if refreshRevokedCodes[probe.Error] {
				return valueobject.OAuthToken{}, valueobject.ErrRefreshRevoked
			}
		}
		return valueobject.OAuthToken{}, fmt.Errorf("codex refresh: status %d", resp.StatusCode)
	}

	var ans refreshAnswer
	if err := json.NewDecoder(resp.Body).Decode(&ans); err != nil {
		return valueobject.OAuthToken{}, fmt.Errorf("codex refresh: decode answer")
	}
	out := t
	out.AccessToken = ans.AccessToken
	out.ExpiresAt = jwtExpiry(ans.AccessToken)
	if ans.RefreshToken != "" {
		out.RefreshToken = ans.RefreshToken
	}
	if ans.IDToken != "" {
		email, name := accountClaims(ans.IDToken)
		out.Account.Email = email
		out.Account.Name = name
	}
	return out, nil
}
