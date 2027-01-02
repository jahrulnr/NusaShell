package serviceplugin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// catalogReader reads a marketplace another agent keeps in a format of its own.
// ok is false when dir is not such a catalog. previous are the entries of the
// copy NusaShell holds, so an answer about an unchanged commit is asked once.
type catalogReader func(ctx context.Context, dir string, previous []valueobject.PluginMarketplaceEntry) (catalog valueobject.PluginCatalog, ok bool, err error)

// FetchMarketplace is Fetch for a marketplace. A foreign catalog comes back as
// a directory that holds only NusaShell's own catalog file, so storing and
// reading it is the same for every catalog and never touches its thousands of
// source files again.
func (f *Fetcher) FetchMarketplace(ctx context.Context, src valueobject.PluginSource, previous []valueobject.PluginMarketplaceEntry) (dir, revision string, cleanup func(), err error) {
	dir, revision, cleanup, err = f.Fetch(ctx, src)
	if err != nil || src.Kind == enum.PluginSourceBuiltin {
		return dir, revision, cleanup, err
	}
	for _, read := range f.catalogs {
		catalog, ok, err := read(ctx, dir, previous)
		if err != nil {
			cleanup()
			return "", "", func() {}, err
		}
		if !ok {
			continue
		}
		out, err := writeCatalog(catalog)
		cleanup()
		if err != nil {
			return "", "", func() {}, err
		}
		return out, revision, func() { _ = os.RemoveAll(out) }, nil
	}
	return dir, revision, cleanup, nil
}

func writeCatalog(catalog valueobject.PluginCatalog) (string, error) {
	body, err := json.Marshal(catalog)
	if err != nil {
		return "", err
	}
	out, err := os.MkdirTemp("", "nusashell-plugin-catalog-")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(out, repository.PluginCatalogFile), body, 0o600); err != nil {
		_ = os.RemoveAll(out)
		return "", err
	}
	return out, nil
}
