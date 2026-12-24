// Package forwarding implements the ModelForwarding port: it asks a model
// server whether it passes a named model on to another host, the way
// Ollama's /api/show reports remote_host and remote_model for models it
// proxies to a cloud backend (ADR-0021).
package forwarding

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Probe asks {scheme}://{host}/api/show with {"model": id} — the provider
// endpoint's own path is dropped, the probe lives at the server root. It
// follows no redirects, uses no proxy, and reads at most 1 MiB of answer.
// A 2xx JSON body naming a non-empty remote_host or remote_model forwards;
// every other HTTP answer does not. No HTTP answer at all is an error —
// the caller cannot tell, so it must refuse.
type Probe struct {
	client *http.Client
}

// New builds the probe. timeout bounds the whole exchange.
func New(timeout time.Duration) *Probe {
	return &Probe{client: &http.Client{
		Timeout: timeout,
		// No redirects: a 3xx is just another HTTP answer, and following
		// one could carry the model name to a host the owner never sees.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			Proxy: nil, // never through a configured proxy — the point is this machine
			DialContext: (&net.Dialer{
				Timeout:   timeout,
				KeepAlive: 30 * time.Second,
			}).DialContext,
		},
	}}
}

var _ dservice.ModelForwarding = (*Probe)(nil)

// Forwards reports whether prov's server says it forwards model elsewhere.
func (p *Probe) Forwards(ctx context.Context, prov *aggregate.Provider, model entity.Model) (bool, error) {
	return p.ForwardsEndpoint(ctx, prov.Endpoint(), model.ID())
}

// ForwardsEndpoint reports whether the server at endpoint says it forwards
// modelID elsewhere.
func (p *Probe) ForwardsEndpoint(ctx context.Context, endpoint, modelID string) (bool, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return false, fmt.Errorf("provider endpoint is not a URL")
	}
	body, err := json.Marshal(map[string]string{"model": modelID})
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		u.Scheme+"://"+u.Host+"/api/show", bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := p.client.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return false, nil
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return false, err
	}
	var answer struct {
		RemoteHost  string `json:"remote_host"`
		RemoteModel string `json:"remote_model"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return false, nil // not JSON — not an Ollama show answer
	}
	return answer.RemoteHost != "" || answer.RemoteModel != "", nil
}
