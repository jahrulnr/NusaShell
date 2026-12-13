package skill

import (
	"encoding/json"
	"fmt"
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
	text, err := RenderCatalog(catalog)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// addedNames/changedNames/removedNames decode the notice's three lists —
// the fields the model reads, sorted by name.
func noticeLists(t *testing.T, notice string) (added, changed []string, removed []string) {
	t.Helper()
	var doc struct {
		Added []struct {
			Name string `json:"name"`
		} `json:"added"`
		Changed []struct {
			Name string `json:"name"`
		} `json:"changed"`
		Removed []string `json:"removed"`
	}
	if err := json.Unmarshal([]byte(notice), &doc); err != nil {
		t.Fatal(err)
	}
	for _, e := range doc.Added {
		added = append(added, e.Name)
	}
	for _, e := range doc.Changed {
		changed = append(changed, e.Name)
	}
	return added, changed, doc.Removed
}

// The delta diffs on the fields the model reads — name, description,
// path, source — and reports additions, field changes, and removals
// sorted by name against the baseline it is given.
func TestCatalogDeltaReportsAddedChangedRemoved(t *testing.T) {
	baseline := mustRender(t, deltaCatalog("alpha", "beta"))

	catalog := deltaCatalog("alpha", "beta", "gamma")
	catalog.Skills[0].Description = "does alpha differently"
	current := mustRender(t, catalog)

	notice, changed, ok := CatalogDelta(baseline, current)
	if !ok || !changed {
		t.Fatalf("delta = changed %v ok %v, want a change", changed, ok)
	}
	added, changedNames, removed := noticeLists(t, notice)
	if len(added) != 1 || added[0] != "gamma" {
		t.Fatalf("added = %v, want [gamma]", added)
	}
	if len(changedNames) != 1 || changedNames[0] != "alpha" {
		t.Fatalf("changed = %v, want [alpha]", changedNames)
	}
	if len(removed) != 0 {
		t.Fatalf("removed = %v, want none", removed)
	}
}

// A digest-only edit is invisible to the model: the entry fields the
// notice carries did not move, so nothing is reported.
func TestCatalogDeltaIgnoresDigestOnlyEdits(t *testing.T) {
	baseline := mustRender(t, deltaCatalog("alpha", "beta"))
	catalog := deltaCatalog("alpha", "beta")
	catalog.Skills[0].Digest = "d-alpha-v2"
	catalog.Skills[1].Digest += "+redigest"
	current := mustRender(t, catalog)

	if _, changed, ok := CatalogDelta(baseline, current); !ok || changed {
		t.Fatalf("digest-only delta = changed %v ok %v, want no change", changed, ok)
	}
}

// Identical renders report no change — the quiet pass.
func TestCatalogDeltaQuietWhenIdentical(t *testing.T) {
	baseline := mustRender(t, deltaCatalog("alpha"))
	if _, changed, ok := CatalogDelta(baseline, baseline); !ok || changed {
		t.Fatalf("identical delta = changed %v ok %v, want quiet", changed, ok)
	}
}

// A baseline that is not a catalog render — an error text, a non-JSON
// body — cannot be compared: ok is false and the caller announces the
// full render as the new baseline. An unknown-but-parseable shape reads
// as an empty catalog, which is comparable.
func TestCatalogDeltaIncomparableBaseline(t *testing.T) {
	current := mustRender(t, deltaCatalog("alpha"))
	for _, baseline := range []string{"error: discovery failed", "", "not json either"} {
		if _, _, ok := CatalogDelta(baseline, current); ok {
			t.Fatalf("baseline %q compared — want incomparable", baseline)
		}
	}
	if _, _, ok := CatalogDelta(current, "not json either"); ok {
		t.Fatal("unparseable current compared — want incomparable")
	}
}

// The @loon sequence replayed against an advancing announced baseline —
// the cadence the committed head applies: digest-only edits stay quiet,
// each pass that adds skills reports exactly the skills that pass added,
// and a revert reports the removals. Counts are the contract.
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
	redigest := func(n int) {
		for i := 0; i < n && i < len(catalog.Skills); i++ {
			catalog.Skills[i].Digest += "+"
		}
	}
	// pass diffs current against baseline and advances it only when a
	// notice lands — the head's announced baseline does the same: a quiet
	// pass leaves it standing, an incomparable one re-baselines silently.
	pass := func() (reported int) {
		current := mustRender(t, catalog)
		notice, changed, ok := CatalogDelta(baseline, current)
		if !ok {
			baseline = current
			return -1
		}
		if !changed {
			return 0
		}
		added, changedNames, removed := noticeLists(t, notice)
		reported = len(added) + len(changedNames) + len(removed)
		baseline = current
		return reported
	}

	for i := 0; i < 46; i++ {
		add(1)
	}
	// The first render is the baseline itself — no delta against it.
	baseline = mustRender(t, catalog)

	redigest(2)
	if got := pass(); got != 0 {
		t.Fatalf("pass 2 added = %d, want 0 — digest churn is quiet", got)
	}

	add(7)
	redigest(3)
	if got := pass(); got != 7 {
		t.Fatalf("pass 3 added = %d, want 7", got)
	}

	redigest(2)
	if got := pass(); got != 0 {
		t.Fatalf("pass 4 added = %d, want 0", got)
	}

	add(1)
	if got := pass(); got != 1 {
		t.Fatalf("pass 5 added = %d, want 1", got)
	}
	add(1)
	if got := pass(); got != 1 {
		t.Fatalf("pass 6 added = %d, want 1 — the advancing baseline reports only this pass's skill", got)
	}

	redigest(4)
	if got := pass(); got != 0 {
		t.Fatalf("pass 7 added = %d, want 0", got)
	}
	redigest(4)
	if got := pass(); got != 0 {
		t.Fatalf("pass 8 added = %d, want 0", got)
	}
	redigest(4)
	if got := pass(); got != 0 {
		t.Fatalf("pass 9 added = %d, want 0", got)
	}

	add(1)
	redigest(1)
	if got := pass(); got != 1 {
		t.Fatalf("pass 10 added = %d, want 1", got)
	}

	redigest(1)
	if got := pass(); got != 0 {
		t.Fatalf("pass 11 added = %d, want 0", got)
	}
}
