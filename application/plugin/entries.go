package appplugin

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// EntryQuery picks catalog entries. Marketplace "" is every marketplace. Every
// word of Text must match. All includes the entries NusaShell cannot install,
// and Uninstalled leaves out the plugins the owner already has.
type EntryQuery struct {
	Marketplace string
	Text        string
	Category    string
	Tier        string
	All         bool
	Uninstalled bool
	Limit       int
	Offset      int
	// Kind and Cursor are for a registry: what to list, "plugin" or "skill",
	// and the page after the one that answered this Next.
	Kind   string
	Cursor string
}

// EntryRow is a catalog entry with the marketplace it is from.
type EntryRow struct {
	MarketplaceEntryView
	Marketplace string `json:"marketplace"`
	Builtin     bool   `json:"builtin,omitempty"`
}

// EntryPage is one page of matches. Total counts every match that is listed and
// Hidden the matches left out because they cannot be installed. Categories and
// Tiers count the text's matches, so a filter shows what choosing it brings. A
// registry's page knows only itself: Total and Hidden are this page's, Next asks
// for the one after it, and Choices are the registry's categories.
type EntryPage struct {
	Data       []EntryRow                     `json:"data"`
	Total      int                            `json:"total"`
	Hidden     int                            `json:"hidden"`
	Categories map[string]int                 `json:"categories"`
	Tiers      map[string]int                 `json:"tiers"`
	Next       string                         `json:"next,omitempty"`
	Choices    []valueobject.RegistryCategory `json:"choices,omitempty"`
}

// Entries pages through the catalogs: the best matches of a search first, and
// by title without one. An installed plugin stays listed whatever its entry
// says now. A registry is listed only when it is the one asked for, so a search
// of every marketplace never waits for it.
func (a *App) Entries(ctx context.Context, q EntryQuery) (EntryPage, error) {
	page := EntryPage{Data: []EntryRow{}, Categories: map[string]int{}, Tiers: map[string]int{}}
	plugins, err := a.plugins.List(ctx)
	if err != nil {
		return page, err
	}
	if q.Marketplace != "" && q.Marketplace != valueobject.RecommendedMarketplace {
		m, err := a.marketplaces.Get(ctx, q.Marketplace)
		if err != nil {
			return page, err
		}
		if m.Source().Kind.Registry() {
			return a.registryEntries(ctx, m, q, plugins)
		}
	}
	type match struct {
		row  EntryRow
		rank int
	}
	words := strings.Fields(strings.ToLower(q.Text))
	var matches []match
	found := q.Marketplace == ""
	collect := func(market string, builtin bool, entries []valueobject.PluginMarketplaceEntry) {
		if q.Marketplace != "" && q.Marketplace != market {
			return
		}
		found = true
		var hits []valueobject.PluginMarketplaceEntry
		ranks := map[string]int{}
		for _, entry := range entries {
			if rank, ok := entryRank(entry, words); ok {
				hits = append(hits, entry)
				ranks[entry.Name] = rank
			}
		}
		for _, view := range a.entryViews(market, builtin, hits, plugins) {
			matches = append(matches, match{EntryRow{MarketplaceEntryView: view, Marketplace: market, Builtin: builtin}, ranks[view.Name]})
		}
	}
	if a.recommended != nil {
		name, entries, _, _, err := a.readRecommended(ctx)
		if err != nil {
			return page, err
		}
		collect(name, true, entries)
	}
	markets, err := a.marketplaces.List(ctx)
	if err != nil {
		return page, err
	}
	for _, m := range markets {
		if m.Source().Kind.Registry() {
			continue
		}
		collect(m.Name(), false, m.Entries())
	}
	if !found {
		return page, apperror.New(apperror.StatusNotFound, "plugin marketplace not found", nil)
	}
	kept := matches[:0]
	for _, m := range matches {
		if q.Uninstalled && m.row.Installed {
			continue
		}
		if !m.row.Installable && !m.row.Installed && !q.All {
			if (q.Category == "" || q.Category == m.row.Category) && (q.Tier == "" || q.Tier == m.row.Tier) {
				page.Hidden++
			}
			continue
		}
		inCategory, inTier := q.Category == "" || q.Category == m.row.Category, q.Tier == "" || q.Tier == m.row.Tier
		if m.row.Category != "" && inTier {
			page.Categories[m.row.Category]++
		}
		if m.row.Tier != "" && inCategory {
			page.Tiers[m.row.Tier]++
		}
		if inCategory && inTier {
			kept = append(kept, m)
		}
	}
	slices.SortStableFunc(kept, func(x, y match) int {
		return cmp.Or(cmp.Compare(x.rank, y.rank),
			strings.Compare(strings.ToLower(cmp.Or(x.row.Title, x.row.Name)), strings.ToLower(cmp.Or(y.row.Title, y.row.Name))),
			strings.Compare(x.row.Marketplace, y.row.Marketplace))
	})
	page.Total = len(kept)
	from := min(max(q.Offset, 0), len(kept))
	for _, m := range kept[from:min(from+q.Limit, len(kept))] {
		page.Data = append(page.Data, m.row)
	}
	return page, nil
}

// entryRank reports whether every word is somewhere in the entry, and how well:
// 0 for its exact name, 1 when all words are in the name or title, 2 when the
// description is needed.
func entryRank(entry valueobject.PluginMarketplaceEntry, words []string) (int, bool) {
	if len(words) == 0 {
		return 0, true
	}
	name := strings.ToLower(entry.Name + " " + entry.Title)
	rest := strings.ToLower(entry.Publisher + " " + entry.Category + " " + entry.Description)
	rank := 1
	for _, word := range words {
		if strings.Contains(name, word) {
			continue
		}
		if !strings.Contains(rest, word) {
			return 0, false
		}
		rank = 2
	}
	if joined := strings.Join(words, " "); joined == entry.Name || joined == strings.ToLower(entry.Title) {
		rank = 0
	}
	return rank, true
}
