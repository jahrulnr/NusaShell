package skill

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

func deltaSkill(name string) repository.Skill {
	return repository.Skill{
		Name:        name,
		Description: "does " + name,
		Path:        "/skills/" + name + "/SKILL.md",
		Source:      "builtin",
		Digest:      "d-" + name,
	}
}

func deltaCatalog(names ...string) repository.SkillCatalog {
	skills := make([]repository.Skill, 0, len(names))
	for _, name := range names {
		skills = append(skills, deltaSkill(name))
	}
	return repository.SkillCatalog{Skills: skills}
}

func mustRender(t *testing.T, catalog repository.SkillCatalog) string {
	t.Helper()
	return RenderCatalog(catalog)
}

// noticeGroups splits a delta notice into its three groups — the line
// lists under each header, in render order.
func noticeGroups(t *testing.T, notice string) (added, changed, removed []string) {
	t.Helper()
	section := ""
	for _, line := range strings.Split(notice, "\n") {
		switch {
		case strings.HasPrefix(line, "Added:"):
			section = "added"
		case strings.HasPrefix(line, "Changed:"):
			section = "changed"
		case strings.HasPrefix(line, "Removed:"):
			section = "removed"
		case strings.HasPrefix(line, "- ") && section != "":
			switch section {
			case "added":
				added = append(added, line)
			case "changed":
				changed = append(changed, line)
			case "removed":
				removed = append(removed, strings.TrimPrefix(line, "- "))
			}
		}
	}
	return added, changed, removed
}

// The catalog renders one line per skill, sorted by name, carrying only
// what the model reads — never the path, digest, or frontmatter keys.
func TestRenderCatalogCompactSortedLines(t *testing.T) {
	catalog := repository.SkillCatalog{Skills: []repository.Skill{
		{Name: "zeta", Description: "last alphabetically", Path: "/skills/zeta/SKILL.md", Source: "workspace", Digest: "d-z", Frontmatter: []repository.SkillField{{Key: "license", Value: "MIT"}}},
		{Name: "alpha", Description: "first alphabetically", Path: "/skills/alpha/SKILL.md", Source: "builtin", Digest: "d-a", Frontmatter: []repository.SkillField{{Key: "version", Value: "2"}}},
	}}
	text := mustRender(t, catalog)
	want := catalogHeader + "\n- alpha [builtin]: first alphabetically\n- zeta [workspace]: last alphabetically"
	if text != want {
		t.Fatalf("render =\n%s\nwant:\n%s", text, want)
	}
	for _, banned := range []string{"digest", ".md", "license", "version", "/skills/"} {
		if strings.Contains(text, banned) {
			t.Fatalf("render leaks %q:\n%s", banned, text)
		}
	}
}

// A description's whitespace — newlines and repeats — collapses to one
// space so every skill stays on its single line.
func TestRenderCatalogCollapsesDescriptionWhitespace(t *testing.T) {
	catalog := repository.SkillCatalog{Skills: []repository.Skill{
		{Name: "alpha", Description: "  does\n\n  alpha   and\tmore  ", Source: "builtin"},
	}}
	text := mustRender(t, catalog)
	want := catalogHeader + "\n- alpha [builtin]: does alpha and more"
	if text != want {
		t.Fatalf("render = %q, want %q", text, want)
	}
}

// An empty catalog renders nothing — the head omits the section.
func TestRenderCatalogEmpty(t *testing.T) {
	if got := RenderCatalog(repository.SkillCatalog{}); got != "" {
		t.Fatalf("empty catalog render = %q, want \"\"", got)
	}
}

// A skill that appears only in current is an Added line — its full
// current line under the Added header, nothing else.
func TestCatalogDeltaAddedOnly(t *testing.T) {
	baseline := mustRender(t, deltaCatalog("alpha"))
	current := mustRender(t, deltaCatalog("alpha", "gamma"))

	notice, changed, comparable := CatalogDelta(baseline, current)
	if !comparable || !changed {
		t.Fatalf("delta = changed %v comparable %v, want true/true", changed, comparable)
	}
	added, edited, removed := noticeGroups(t, notice)
	if len(added) != 1 || added[0] != "- gamma [builtin]: does gamma" || len(edited) != 0 || len(removed) != 0 {
		t.Fatalf("notice groups = +%v ~%v -%v", added, edited, removed)
	}
	if !strings.HasPrefix(notice, "The skills list changed. Skills not named below are unchanged.\nAdded:\n") {
		t.Fatalf("notice shape = %q", notice)
	}
}

// A description edit is a Changed line carrying the new full line.
func TestCatalogDeltaChangedLine(t *testing.T) {
	baseline := mustRender(t, deltaCatalog("alpha", "beta"))
	catalog := deltaCatalog("alpha", "beta")
	catalog.Skills[0].Description = "does alpha differently"
	current := mustRender(t, catalog)

	notice, changed, comparable := CatalogDelta(baseline, current)
	if !comparable || !changed {
		t.Fatalf("delta = changed %v comparable %v, want true/true", changed, comparable)
	}
	added, edited, removed := noticeGroups(t, notice)
	if len(added) != 0 || len(removed) != 0 {
		t.Fatalf("notice groups = +%v ~%v -%v, want changed only", added, edited, removed)
	}
	if len(edited) != 1 || edited[0] != "- alpha [builtin]: does alpha differently" {
		t.Fatalf("changed = %v, want the new alpha line", edited)
	}
}

// A skill only in prior is Removed by bare name.
func TestCatalogDeltaRemovedName(t *testing.T) {
	baseline := mustRender(t, deltaCatalog("alpha", "beta"))
	current := mustRender(t, deltaCatalog("alpha"))

	notice, changed, comparable := CatalogDelta(baseline, current)
	if !comparable || !changed {
		t.Fatalf("delta = changed %v comparable %v, want true/true", changed, comparable)
	}
	added, edited, removed := noticeGroups(t, notice)
	if len(added) != 0 || len(edited) != 0 || len(removed) != 1 || removed[0] != "beta" {
		t.Fatalf("notice groups = +%v ~%v -%v, want removed [beta]", added, edited, removed)
	}
	if !strings.Contains(notice, "\nRemoved:\n- beta") {
		t.Fatalf("notice lacks the bare removed name:\n%s", notice)
	}
}

// Identical renders are comparable and quiet — no notice at all.
func TestCatalogDeltaQuietWhenIdentical(t *testing.T) {
	baseline := mustRender(t, deltaCatalog("alpha"))
	if notice, changed, comparable := CatalogDelta(baseline, baseline); !comparable || changed || notice != "" {
		t.Fatalf("identical delta = notice %q changed %v comparable %v, want quiet", notice, changed, comparable)
	}
	if _, changed, comparable := CatalogDelta("", ""); !comparable || changed {
		t.Fatalf("empty delta = changed %v comparable %v, want quiet comparable", changed, comparable)
	}
}

// A field the render does not carry — digest, path, frontmatter — leaves
// the text identical, so the delta never sees it.
func TestCatalogDeltaIgnoresUnrenderedFields(t *testing.T) {
	baseline := mustRender(t, deltaCatalog("alpha", "beta"))
	catalog := deltaCatalog("alpha", "beta")
	catalog.Skills[0].Digest = "d-alpha-v2"
	catalog.Skills[0].Path = "/elsewhere/alpha/SKILL.md"
	catalog.Skills[0].Frontmatter = []repository.SkillField{{Key: "license", Value: "MIT"}}
	current := mustRender(t, catalog)

	if notice, changed, comparable := CatalogDelta(baseline, current); !comparable || changed || notice != "" {
		t.Fatalf("unrendered-field delta = notice %q changed %v comparable %v, want quiet", notice, changed, comparable)
	}
}

// A baseline in the old indented-JSON shape — or any text that is not a
// catalog render — is incomparable: the caller announces the full render
// as the new baseline. Empty against non-empty is incomparable too.
func TestCatalogDeltaIncomparableBaseline(t *testing.T) {
	current := mustRender(t, deltaCatalog("alpha"))
	oldJSON := `{
  "skills": [
    {
      "name": "alpha",
      "description": "does alpha",
      "path": "/skills/alpha/SKILL.md",
      "source": "builtin",
      "digest": "d-alpha"
    }
  ]
}`
	for _, pair := range [][2]string{
		{oldJSON, current},
		{"error: discovery failed", current},
		{"", current},
		{current, ""},
		{current, "not a catalog"},
	} {
		if _, _, comparable := CatalogDelta(pair[0], pair[1]); comparable {
			t.Fatalf("CatalogDelta(%q, %q) reported comparable", pair[0], pair[1])
		}
	}
}

// The @loon sequence replayed against an advancing announced baseline —
// the cadence the committed head applies: quiet passes stay quiet, each
// pass that changes skills reports exactly that pass's diff, and a
// revert reports the removals. Counts are the contract.
func TestCatalogDeltaLoonReplay(t *testing.T) {
	catalog := repository.SkillCatalog{}
	baseline := mustRender(t, catalog)

	next := 0
	add := func(n int) {
		for ; n > 0; n-- {
			catalog.Skills = append(catalog.Skills, deltaSkill(fmt.Sprintf("skill-%02d", next)))
			next++
		}
	}
	// pass diffs current against baseline and advances it only when a
	// notice lands — the head's announced baseline does the same: a quiet
	// pass leaves it standing, an incomparable one re-baselines silently.
	pass := func() (reported int) {
		current := mustRender(t, catalog)
		notice, changed, comparable := CatalogDelta(baseline, current)
		if !comparable {
			baseline = current
			return -1
		}
		if !changed {
			return 0
		}
		added, edited, removed := noticeGroups(t, notice)
		reported = len(added) + len(edited) + len(removed)
		baseline = current
		return reported
	}

	for i := 0; i < 46; i++ {
		add(1)
	}
	// The first render is the baseline itself — no delta against it.
	baseline = mustRender(t, catalog)

	add(7)
	if got := pass(); got != 7 {
		t.Fatalf("pass 1 added = %d, want 7", got)
	}

	add(1)
	if got := pass(); got != 1 {
		t.Fatalf("pass 2 added = %d, want 1 — the advancing baseline reports only this pass's skill", got)
	}

	// A description edit on an existing skill reports as a change.
	catalog.Skills[0].Description = "does skill-00 differently"
	if got := pass(); got != 1 {
		t.Fatalf("pass 3 changed = %d, want 1", got)
	}

	// Dropping skills reports removals by bare name, and reverting the
	// description edit reports the line's change back.
	catalog.Skills = catalog.Skills[:50] // drops skill-50..skill-53
	catalog.Skills[0].Description = "does skill-00"
	notice, changed, comparable := CatalogDelta(baseline, mustRender(t, catalog))
	if !comparable || !changed {
		t.Fatalf("revert delta = changed %v comparable %v, want true/true", changed, comparable)
	}
	added, edited, removed := noticeGroups(t, notice)
	if len(added) != 0 || len(edited) != 1 || edited[0] != "- skill-00 [builtin]: does skill-00" {
		t.Fatalf("revert groups = +%v ~%v, want the skill-00 line restored", added, edited)
	}
	if len(removed) != 4 || removed[0] != "skill-50" || removed[3] != "skill-53" {
		t.Fatalf("revert removed = %v, want [skill-50 … skill-53]", removed)
	}
}
