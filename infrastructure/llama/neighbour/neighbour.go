// Package neighbour finds llama-servers that someone else runs on this
// computer, so the owner can use one instead of installing a second.
package neighbour

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Ports llama-server listens on by default: 8080 for years, 9931 now.
var Ports = []int{8080, 9931}

var client = &http.Client{
	Timeout:       1500 * time.Millisecond,
	Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Find asks each usual port but own. Only a server that names itself
// llama.cpp counts; anything else on those ports is not touched again.
func Find(ctx context.Context, own int) []dservice.LlamaNeighbour {
	found := make([]*dservice.LlamaNeighbour, len(Ports))
	var wg sync.WaitGroup
	for i, port := range Ports {
		if port == own {
			continue
		}
		wg.Go(func() { found[i] = ask(ctx, port) })
	}
	wg.Wait()
	var out []dservice.LlamaNeighbour
	for _, n := range found {
		if n != nil {
			out = append(out, *n)
		}
	}
	return out
}

func ask(ctx context.Context, port int) *dservice.LlamaNeighbour {
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/v1", port)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/models", nil)
	if err != nil {
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil || resp.StatusCode != http.StatusOK {
		return nil
	}
	var wire struct {
		Data []struct {
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &wire) != nil || len(wire.Data) == 0 || wire.Data[0].OwnedBy != "llamacpp" {
		return nil
	}
	return &dservice.LlamaNeighbour{Endpoint: endpoint, Models: len(wire.Data)}
}
