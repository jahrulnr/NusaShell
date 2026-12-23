package skill

import (
	"context"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// SkillQuery is the Skills page's filter and window. Q is the whole
// trimmed query as one case-insensitive substring over name, description,
// and path — the same match the page's search box makes. Groups is the
// display-group filter, already validated by the transport; empty is
// every group. Offset and Limit are the page window; the transport
// validates them before the query reaches here.
type SkillQuery struct {
	Q      string
	Groups []enum.SkillGroup
	Offset int
	Limit  int
}

// SkillListing is one page of the joined catalog plus the numbers the
// page's chrome reports: Total counts the rows matching the filter,
// CatalogRows the catalog with no filter at all, and Counts the per-group
// totals over the text-matched rows — the chips' numbers, which must not
// shrink when a group chip is picked.
type SkillListing struct {
	Rows        []SkillRow
	Diagnostics []string
	Budget      SkillCatalogBudget
	UserSkills  int
	Total       int
	CatalogRows int
	Counts      map[string]int
	Offset      int
	Limit       int
}

// ListPage joins the catalog exactly as List does, then answers one page
// of it: the rows matching the text and group filters in the server's
// group-then-name order, sliced to the window. The budget stays the whole
// catalog's — a page never shrinks what the next draft is judged against —
// and the diagnostics, like the budget, describe the catalog, not the page.
// The read first forgets learned skills whose files were deleted outside
// NusaShell; List and ReadSkill stay read-only.
func ListPage(ctx context.Context, deps ListDeps, workspace string, query SkillQuery) (SkillListing, error) {
	forgetMissing(ctx, deps.Library, deps.Deletions, time.Now().UTC())
	page, err := List(ctx, deps, workspace)
	if err != nil {
		return SkillListing{}, err
	}
	needle := strings.ToLower(strings.TrimSpace(query.Q))
	var groups map[enum.SkillGroup]bool
	if len(query.Groups) > 0 {
		groups = make(map[enum.SkillGroup]bool, len(query.Groups))
		for _, g := range query.Groups {
			groups[g] = true
		}
	}
	matched := make([]SkillRow, 0, len(page.Rows))
	counts := map[string]int{}
	for _, r := range page.Rows {
		if needle != "" && !skillRowMatches(r, needle) {
			continue
		}
		counts[r.Group]++
		if groups != nil && !groups[enum.SkillGroup(r.Group)] {
			continue
		}
		matched = append(matched, r)
	}
	listing := SkillListing{
		Diagnostics: page.Diagnostics,
		Budget:      page.Catalog,
		UserSkills:  page.UserSkills,
		Total:       len(matched),
		CatalogRows: len(page.Rows),
		Counts:      counts,
		Offset:      query.Offset,
		Limit:       query.Limit,
	}
	start := min(query.Offset, len(matched))
	end := len(matched)
	if query.Limit <= len(matched)-start {
		end = start + query.Limit
	}
	listing.Rows = matched[start:end]
	return listing, nil
}

// skillRowMatches is the list's text filter: the whole trimmed query as
// one substring, case-insensitive, over the three fields the page's
// search box reads.
func skillRowMatches(r SkillRow, needle string) bool {
	return strings.Contains(strings.ToLower(r.Name), needle) ||
		strings.Contains(strings.ToLower(r.Description), needle) ||
		strings.Contains(strings.ToLower(r.Path), needle)
}
