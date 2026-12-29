// Package modelsdev fetches the public models.dev catalog — the fallback
// source a fusion lead's side notes read when neither the provider nor the
// agent declares what a model takes in. The request carries nothing about
// the owner or any thread.
package modelsdev

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

const (
	// endpoint is the public catalog's JSON document.
	endpoint = "https://models.dev/api.json"
	// timeout bounds one fetch.
	timeout = 60 * time.Second
	// maxBody bounds the response: the real document is single-digit MB.
	maxBody = 32 << 20
)

// Fetcher downloads the catalog. A nil client uses http.DefaultClient.
type Fetcher struct {
	url    string
	client *http.Client
}

// New returns a fetcher for endpoint; "" selects the public catalog.
func New(endpointURL string, client *http.Client) *Fetcher {
	if endpointURL == "" {
		endpointURL = endpoint
	}
	return &Fetcher{url: endpointURL, client: client}
}

// Fetch GETs the catalog and folds it into a ModelDatabase keyed by
// lower-cased "provider/model". Only models that declare input modalities
// are kept.
func (f *Fetcher) Fetch(ctx context.Context) (valueobject.ModelDatabase, error) {
	client := f.client
	if client == nil {
		client = http.DefaultClient
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, f.url, nil)
	if err != nil {
		return valueobject.ModelDatabase{}, err
	}
	req.Header.Set("User-Agent", wire.UserAgent())
	res, err := client.Do(req)
	if err != nil {
		return valueobject.ModelDatabase{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return valueobject.ModelDatabase{}, fmt.Errorf("models.dev answered HTTP %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return valueobject.ModelDatabase{}, err
	}
	if len(body) > maxBody {
		return valueobject.ModelDatabase{}, fmt.Errorf("models.dev response exceeds %d bytes", maxBody)
	}
	return parse(body)
}

// providerDoc is the slice of the document the database reads: each
// provider's models object.
type providerDoc struct {
	Models map[string]modelDoc `json:"models"`
}

type modelDoc struct {
	Modalities struct {
		Input []string `json:"input"`
	} `json:"modalities"`
	ReleaseDate string `json:"release_date"`
}

func parse(body []byte) (valueobject.ModelDatabase, error) {
	var providers map[string]providerDoc
	if err := json.Unmarshal(body, &providers); err != nil {
		return valueobject.ModelDatabase{}, fmt.Errorf("models.dev document: %w", err)
	}
	db := valueobject.ModelDatabase{Models: map[string]valueobject.ModelRecord{}}
	for providerID, p := range providers {
		for modelKey, m := range p.Models {
			inputs := modalities(m.Modalities.Input)
			if len(inputs) == 0 {
				continue
			}
			key := strings.ToLower(providerID + "/" + modelKey)
			db.Models[key] = valueobject.ModelRecord{Inputs: inputs, Released: m.ReleaseDate}
		}
	}
	if len(db.Models) == 0 {
		return valueobject.ModelDatabase{}, fmt.Errorf("models.dev document declares no models")
	}
	return db, nil
}

// modalities maps the document's input kinds onto the domain's: text,
// image, audio and video keep their names, pdf reads as a file, and
// anything else is dropped.
func modalities(in []string) []enum.Modality {
	var out []enum.Modality
	seen := map[enum.Modality]bool{}
	for _, raw := range in {
		kind := strings.ToLower(strings.TrimSpace(raw))
		if kind == "pdf" {
			kind = enum.ModalityFile.String()
		}
		m, ok := enum.ParseModality(kind)
		if !ok || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out
}
