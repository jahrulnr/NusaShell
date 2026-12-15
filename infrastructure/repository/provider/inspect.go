package repoprovider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Inspect reads the record and hydrates it WITHOUT resolving the stored
// apiKey — the aggregate carries no key material and the raw stored value
// comes back beside it, so the management plane renders records whose
// credential is unresolvable. Resolution is still answered: KeyResolved
// probes the same dispatch Load enforces, non-fatally. A file that can't
// even decode still surfaces as a snapshot with nil Provider rather than
// hiding; only a truly absent id is 404, and genuine I/O failures
// (permissions, IO errors) propagate — they are operational faults, not
// corruption. The snapshot's ID is always the filename — the addressable
// id — even when the record decodes with a mismatched embedded id.
func (r *ProviderRepository) Inspect(ctx context.Context, id string) (drepo.ProviderSnapshot, error) {
	if err := validID(id); err != nil {
		return drepo.ProviderSnapshot{}, err
	}
	raw, err := os.ReadFile(r.file(id))
	if errors.Is(err, os.ErrNotExist) {
		return drepo.ProviderSnapshot{}, apperror.NewNotFoundError("provider "+id, err)
	}
	if err != nil {
		return drepo.ProviderSnapshot{}, err
	}
	var rec providerRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		// Corrupt JSON — recover the apiKey ref best-effort so a repair
		// upsert can still clean up the vaulted material it points at.
		var stub struct {
			ApiKey string `json:"apiKey"`
		}
		_ = json.Unmarshal(raw, &stub)
		return r.snapshot(ctx, id, stub.ApiKey, nil)
	}
	return r.snapshot(ctx, id, rec.ApiKey, func() (*aggregate.Provider, error) {
		return decodeProvider(rec, "")
	})
}

// snapshot resolves the stored apiKey value once — the same dispatch
// Load enforces, read non-fatally — decodes it into the credential
// kind the management projection reports, and hydrates the record
// without material. A ref that won't resolve, or vault content this
// build cannot decode, reports KeyResolved=false with a none credential:
// the entry is unusable either way. Only an operational store failure
// propagates.
func (r *ProviderRepository) snapshot(ctx context.Context, id, stored string, decode func() (*aggregate.Provider, error)) (drepo.ProviderSnapshot, error) {
	resolved, ok, err := r.resolveStored(ctx, id, stored)
	if err != nil {
		return drepo.ProviderSnapshot{}, err
	}
	cred, err := decodeCredential(id, resolved)
	if err != nil {
		// Load fails on the same value — vault content this build
		// cannot read is unusable material, not an api key.
		ok = false
	}
	snap := drepo.ProviderSnapshot{ID: id, ApiKeyRef: stored, KeyResolved: ok, Credential: cred}
	if decode == nil {
		return snap, nil
	}
	g, err := decode()
	if err != nil {
		return snap, nil
	}
	snap.Provider = g
	return snap, nil
}

// InspectList snapshots every <id>.json in the directory — including
// records Load would fail on — sorted by id for stable ordering.
func (r *ProviderRepository) InspectList(ctx context.Context) ([]drepo.ProviderSnapshot, error) {
	entries, err := os.ReadDir(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []drepo.ProviderSnapshot
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		snap, err := r.Inspect(ctx, strings.TrimSuffix(e.Name(), ".json"))
		if err != nil {
			// An id that fails validID can't be addressed by any op —
			// the file is only fixable on disk, so skip it. A real I/O
			// failure propagates so `list` doesn't hide a fault.
			if apperror.As(err).StatusCode() == 400 {
				continue
			}
			return nil, err
		}
		out = append(out, snap)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
