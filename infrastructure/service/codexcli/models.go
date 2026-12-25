package codexcli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// ClientVersion is sent as client_version; the catalog may gate on it.
// Update when the bundled binary changes.
const ClientVersion = "0.177.3"

// ModelInfo is one entry of the ChatGPT Codex backend's /models answer.
// Fields the wire does not carry stay zero; filtering is the catalog's job.
type ModelInfo struct {
	Slug             string `json:"slug"`
	DisplayName      string `json:"display_name"`
	ContextWindow    int    `json:"context_window"`
	MaxContextWindow int    `json:"max_context_window"`
	SupportedInAPI   bool   `json:"supported_in_api"`
	Visibility       string `json:"visibility"`
}

// ListModels reads the ChatGPT-plan Codex model catalog. The endpoint is
// the provider's configured base — it already ends at the codex surface —
// and the account header rides only when the credential carries an
// account, like the turn path's rule. Errors name the status or the decode
// step, never the body.
func ListModels(ctx context.Context, client *http.Client, baseURL, token, accountID string) ([]ModelInfo, error) {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/models?client_version="+ClientVersion, nil)
	if err != nil {
		return nil, fmt.Errorf("codex models: %w", err)
	}
	req.Header.Set("User-Agent", wire.UserAgent())
	req.Header.Set("Authorization", "Bearer "+token)
	if accountID != "" {
		req.Header.Set("ChatGPT-Account-ID", accountID)
	}
	req.Header.Set("originator", "codex_cli_rs")
	req.Header.Set("OAI-Product-Sku", "codex")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("codex models: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("codex models: status %d", resp.StatusCode)
	}
	var body struct {
		Models []ModelInfo `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("codex models: decode answer")
	}
	return body.Models, nil
}
