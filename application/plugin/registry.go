package appplugin

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// A registry is a marketplace NusaShell asks instead of storing (ADR-0030). Its
// stored catalog holds only what the registry last said about the plugins that
// are installed from it.

const (
	clawHubMarketplace = "clawhub"
	clawHubHost        = "clawhub.ai"
)

// InstallChoice is what the owner settled before an install from a registry:
// the version whose scan they read, "" for the newest, and that they want it
// although the scan is not clean.
type InstallChoice struct {
	Version    string
	AcceptScan bool
}

// registrySource recognises a registry, also in the address of its site as
// someone would paste it where a marketplace's Git address goes.
func registrySource(src valueobject.PluginSource) (valueobject.PluginSource, bool) {
	if src.Kind.Registry() {
		src.URL = strings.TrimRight(strings.TrimSpace(src.URL), "/")
		return src, true
	}
	if src.Kind != enum.PluginSourceGit {
		return src, false
	}
	u, err := url.Parse(strings.TrimSpace(src.URL))
	if err != nil || u.Scheme != "https" || strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.") != clawHubHost {
		return src, false
	}
	return valueobject.PluginSource{Kind: enum.PluginSourceClawHub, URL: "https://" + clawHubHost}, true
}

// registryRef is how the registry names an installed package.
func registryRef(src valueobject.PluginSource) string {
	if src.Format == enum.PluginFormatBare {
		return strings.Replace(strings.TrimPrefix(src.Package, "@"), "/", "/skills/", 1)
	}
	return src.Package
}

func (a *App) addRegistry(ctx context.Context, src valueobject.PluginSource) (MarketplaceView, error) {
	if a.registry == nil {
		return MarketplaceView{}, apperror.New(503, "plugin registries are unavailable here", nil)
	}
	if err := src.Validate(); err != nil || src.Package != "" {
		return MarketplaceView{}, apperror.New(400, "invalid registry address", err)
	}
	existing, err := a.marketplaces.Get(ctx, clawHubMarketplace)
	if err == nil {
		if existing.Source() != src {
			return MarketplaceView{}, apperror.New(409, "plugin marketplace "+clawHubMarketplace+" is already added from another source", nil)
		}
		return a.RefreshMarketplace(ctx, clawHubMarketplace)
	}
	if apperror.As(err).StatusCode() != apperror.StatusNotFound {
		return MarketplaceView{}, err
	}
	// Adding stores nothing of the list, so this is the one proof it answers.
	if _, err := a.registry.Browse(ctx, src, valueobject.RegistryQuery{Kind: valueobject.RegistryPlugins, Limit: 1}); err != nil {
		return MarketplaceView{}, err
	}
	m, err := aggregate.NewPluginMarketplace(clawHubMarketplace, src, "", a.now())
	if err != nil {
		return MarketplaceView{}, err
	}
	if err := a.storeReleases(ctx, m, nil); err != nil {
		return MarketplaceView{}, err
	}
	return a.marketplaceView(ctx, m)
}

// storeReleases replaces what is kept about the installed plugins.
func (a *App) storeReleases(ctx context.Context, m *aggregate.PluginMarketplace, entries []valueobject.PluginMarketplaceEntry) error {
	dir, err := a.files.StoreCatalog(ctx, valueobject.PluginCatalog{Name: m.Name(), Entries: entries})
	if err != nil {
		return err
	}
	m.Hydrate(dir, entries, "")
	return a.marketplaces.Save(ctx, m)
}

// keepRelease notes what the registry said about an installed plugin; a nil
// entry forgets it. The plugin works without the note, so a failure is logged.
func (a *App) keepRelease(ctx context.Context, market, name string, entry *valueobject.PluginMarketplaceEntry) {
	a.releasesMu.Lock()
	defer a.releasesMu.Unlock()
	m, err := a.marketplaces.Get(ctx, market)
	if err == nil {
		entries := slices.DeleteFunc(slices.Clone(m.Entries()), func(kept valueobject.PluginMarketplaceEntry) bool { return kept.Name == name })
		if entry != nil {
			kept := *entry
			kept.Name = name
			entries = append(entries, kept)
		}
		err = a.storeReleases(ctx, m, entries)
	}
	if err != nil {
		a.log.Warn("registry note about a plugin not stored", "plugin", name+"@"+market, "error", err)
	}
}

// registryName is what a registry's package is called here: the name it is
// installed under, else its own short name while that is free. Two publishers
// may use one name, so the second gets its publisher's in front.
func registryName(entry valueobject.PluginMarketplaceEntry, market string, plugins []*aggregate.Plugin) string {
	taken := map[string]bool{}
	for _, p := range plugins {
		if p.ID().Marketplace() != market {
			continue
		}
		if p.Source().SameOrigin(entry.Source) {
			return p.ID().Name()
		}
		taken[p.ID().Name()] = true
	}
	owner, short, _ := strings.Cut(strings.TrimPrefix(entry.Source.Package, "@"), "/")
	if short == "" {
		owner, short = "", owner
	}
	sum := sha256.Sum256([]byte(entry.Ref))
	mark := "-" + hex.EncodeToString(sum[:])[:8]
	for _, name := range []string{short, owner + "-" + short} {
		if len(name) > 64 {
			name = name[:55] + mark
		}
		if _, err := valueobject.NewPluginID(name, market); err == nil && !taken[name] {
			return name
		}
	}
	return "plugin" + mark
}

// registryEntries is one page of a registry. It has no totals: the registry
// does not tell them, and Next says whether more follows.
func (a *App) registryEntries(ctx context.Context, m *aggregate.PluginMarketplace, q EntryQuery, plugins []*aggregate.Plugin) (EntryPage, error) {
	page := EntryPage{Data: []EntryRow{}, Categories: map[string]int{}, Tiers: map[string]int{}}
	if a.registry == nil {
		return page, apperror.New(503, "plugin registries are unavailable here", nil)
	}
	kind := valueobject.RegistryKind(cmp.Or(q.Kind, string(valueobject.RegistryPlugins)))
	if kind != valueobject.RegistryPlugins && kind != valueobject.RegistrySkills {
		return page, apperror.New(400, "kind is plugin or skill", nil)
	}
	found, err := a.registry.Browse(ctx, m.Source(), valueobject.RegistryQuery{Kind: kind, Text: strings.TrimSpace(q.Text), Category: q.Category, All: q.All, Limit: q.Limit, Cursor: q.Cursor})
	if err != nil {
		return page, err
	}
	for i := range found.Entries {
		found.Entries[i].Name = registryName(found.Entries[i], m.Name(), plugins)
	}
	for _, view := range a.entryViews(m.Name(), false, found.Entries, plugins) {
		if q.Uninstalled && view.Installed {
			continue
		}
		page.Data = append(page.Data, EntryRow{MarketplaceEntryView: view, Marketplace: m.Name()})
	}
	page.Total, page.Next, page.Hidden, page.Choices = len(page.Data), found.Next, found.Hidden, found.Categories
	return page, nil
}

// release asks the registry about one package now, named the way it is or would
// be installed.
func (a *App) release(ctx context.Context, market, ref, version string) (*aggregate.PluginMarketplace, valueobject.PluginMarketplaceEntry, []*aggregate.Plugin, error) {
	m, err := a.marketplaces.Get(ctx, market)
	if err != nil {
		return nil, valueobject.PluginMarketplaceEntry{}, nil, err
	}
	if !m.Source().Kind.Registry() {
		return nil, valueobject.PluginMarketplaceEntry{}, nil, apperror.New(400, market+" is not a registry: its list already says everything about a plugin", nil)
	}
	if a.registry == nil {
		return nil, valueobject.PluginMarketplaceEntry{}, nil, apperror.New(503, "plugin registries are unavailable here", nil)
	}
	entry, err := a.registry.Release(ctx, m.Source(), ref, version)
	if err != nil {
		return nil, entry, nil, err
	}
	plugins, err := a.plugins.List(ctx)
	if err != nil {
		return nil, entry, nil, err
	}
	entry.Name = registryName(entry, market, plugins)
	return m, entry, plugins, nil
}

// Release is what the owner reads before an install from a registry: the exact
// version, its scan as the registry has it now, and whether it can run here.
func (a *App) Release(ctx context.Context, market, ref, version string) (EntryRow, error) {
	_, entry, plugins, err := a.release(ctx, market, ref, version)
	if err != nil {
		return EntryRow{}, err
	}
	return EntryRow{MarketplaceEntryView: a.entryViews(market, false, []valueobject.PluginMarketplaceEntry{entry}, plugins)[0], Marketplace: market}, nil
}

// installRelease installs or replaces one package from a registry. A scan that
// is not clean asks the owner first; a release the registry withholds cannot be
// installed at all.
func (a *App) installRelease(ctx context.Context, market, ref string, choice InstallChoice) (View, error) {
	_, entry, _, err := a.release(ctx, market, ref, choice.Version)
	if err != nil {
		return View{}, err
	}
	return a.installEntry(ctx, market, entry, choice.AcceptScan)
}

func (a *App) installEntry(ctx context.Context, market string, entry valueobject.PluginMarketplaceEntry, accepted bool) (View, error) {
	if !entry.Installable {
		return View{}, apperror.New(409, entry.Title+" cannot be installed: "+entry.Reason, nil)
	}
	if reason := a.systemsReason(entry); reason != "" {
		return View{}, apperror.New(409, reason, nil)
	}
	if !accepted {
		if warning := scanWarning(entry); warning != "" {
			return View{}, apperror.NewCodedExtra(409, "plugin_scan_review", warning, map[string]any{"scan": entry.Scan, "version": entry.Version, "ref": entry.Ref}, nil)
		}
	}
	view, err := a.install(ctx, entry.Source, market, &entry)
	if err != nil {
		return View{}, err
	}
	a.keepRelease(ctx, market, entry.Name, &entry)
	if view.Enabled {
		a.serversChanged(ctx)
	}
	id, err := valueobject.ParsePluginID(view.ID)
	if err != nil {
		return View{}, err
	}
	return a.Get(ctx, id)
}

// scanWarning says why a release needs the owner's word first; "" when its scan
// is clean.
func scanWarning(entry valueobject.PluginMarketplaceEntry) string {
	what := entry.Title + " " + entry.Version
	if entry.Scan == nil || entry.Scan.Verdict == valueobject.PluginScanNone {
		return "ClawHub has no finished security scan of " + what + ". Nothing was installed."
	}
	if entry.Scan.Verdict == valueobject.PluginScanMalicious {
		return "ClawHub's security scan calls " + what + " malicious. Nothing was installed."
	}
	if entry.Scan.Verdict != valueobject.PluginScanClean {
		return "ClawHub's security scan found something to look at in " + what + ". Nothing was installed."
	}
	return ""
}

func (a *App) updateRelease(ctx context.Context, p *aggregate.Plugin) (View, bool, error) {
	_, entry, _, err := a.release(ctx, p.ID().Marketplace(), registryRef(p.Source()), "")
	if apperror.As(err).StatusCode() == apperror.StatusNotFound {
		return View{}, false, apperror.New(409, p.ID().Name()+" is no longer on ClawHub. The installed version stays as it is.", err)
	}
	if err != nil {
		return View{}, false, err
	}
	if entry.Version == p.Source().Version && p.Problem() == "" {
		a.keepRelease(ctx, p.ID().Marketplace(), p.ID().Name(), &entry)
		return a.view(p), true, nil
	}
	view, err := a.installEntry(ctx, p.ID().Marketplace(), entry, false)
	return view, false, err
}

// refreshRegistry asks about every plugin installed from the registry: its
// newest version, and what the registry says today about the installed one.
func (a *App) refreshRegistry(ctx context.Context, m *aggregate.PluginMarketplace) (MarketplaceView, error) {
	if a.registry == nil {
		return MarketplaceView{}, apperror.New(503, "plugin registries are unavailable here", nil)
	}
	plugins, err := a.plugins.List(ctx)
	if err != nil {
		return MarketplaceView{}, err
	}
	var entries []valueobject.PluginMarketplaceEntry
	for _, p := range plugins {
		if p.ID().Marketplace() != m.Name() {
			continue
		}
		ref := registryRef(p.Source())
		entry, err := a.registry.Release(ctx, m.Source(), ref, "")
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			entries = append(entries, valueobject.PluginMarketplaceEntry{Name: p.ID().Name(), Ref: ref, Source: p.Source(), Removed: "ClawHub no longer lists it."})
			continue
		}
		if err != nil {
			return MarketplaceView{}, err
		}
		here := entry
		if entry.Version != p.Source().Version {
			here, err = a.registry.Release(ctx, m.Source(), ref, p.Source().Version)
			if apperror.As(err).StatusCode() == apperror.StatusNotFound {
				here, err = entry, nil
				entry.Alert = "ClawHub has withdrawn the installed version."
			}
			if err != nil {
				return MarketplaceView{}, err
			}
		}
		if here.Scan != nil && here.Scan.Verdict == valueobject.PluginScanMalicious {
			entry.Alert = "ClawHub's scan now calls the installed version malicious."
		} else if here.Scan != nil && here.Scan.Blocked {
			entry.Alert = "ClawHub has withdrawn the installed version."
		}
		entry.Name = p.ID().Name()
		entries = append(entries, entry)
	}
	a.releasesMu.Lock()
	defer a.releasesMu.Unlock()
	m.SetRevision("", a.now())
	if err := a.storeReleases(ctx, m, entries); err != nil {
		return MarketplaceView{}, err
	}
	return a.marketplaceView(ctx, m)
}
