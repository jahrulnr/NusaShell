package skill

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// RenderCatalog renders the effective skills catalog as the JSON the
// skills tool reports and the committed head's skills section carries —
// one implementation for both surfaces.
func RenderCatalog(catalog repository.SkillCatalog) (string, error) {
	raw, err := json.MarshalIndent(catalog, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// skillsDeltaEntry is one added or changed skill in a skills delta
// notice, holding the fields the model reads at their current values.
type skillsDeltaEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	Source      string `json:"source"`
}

// skillsDeltaNotice is the change document a skills delta carries. It
// diffs against the announced baseline — the catalog text the model was
// last told — so a revert renders as empty lists rather than a re-sent
// catalog.
type skillsDeltaNotice struct {
	Note    string             `json:"note"`
	Added   []skillsDeltaEntry `json:"added"`
	Changed []skillsDeltaEntry `json:"changed"`
	Removed []string           `json:"removed"`
}

// CatalogDelta compares the baseline catalog render with the current one
// on the fields the model reads — name, description, path, source —
// ignoring the digest and every other field, so a body-only edit produces
// nothing. The notice is cumulative against the baseline and always
// carries all three lists, sorted by name. ok is false when the two
// cannot be compared (an error text, an unknown shape): the caller then
// announces the full render as the new baseline.
func CatalogDelta(baseline, current string) (notice string, changed, ok bool) {
	var before, after repository.SkillCatalog
	if err := json.Unmarshal([]byte(baseline), &before); err != nil {
		return "", false, false
	}
	if err := json.Unmarshal([]byte(current), &after); err != nil {
		return "", false, false
	}
	prior := make(map[string]repository.Skill, len(before.Skills))
	for _, skill := range before.Skills {
		prior[skill.Name] = skill
	}
	now := make(map[string]repository.Skill, len(after.Skills))
	for _, skill := range after.Skills {
		now[skill.Name] = skill
	}
	entry := func(skill repository.Skill) skillsDeltaEntry {
		return skillsDeltaEntry{Name: skill.Name, Description: skill.Description, Path: skill.Path, Source: skill.Source}
	}
	noticeDoc := skillsDeltaNotice{
		Note:    "Changes to the skills catalog since the full catalog recorded earlier in this conversation; every other skill is unchanged.",
		Added:   []skillsDeltaEntry{},
		Changed: []skillsDeltaEntry{},
		Removed: []string{},
	}
	for name, skill := range now {
		old, ok := prior[name]
		switch {
		case !ok:
			noticeDoc.Added = append(noticeDoc.Added, entry(skill))
		case old.Description != skill.Description || old.Path != skill.Path || old.Source != skill.Source:
			noticeDoc.Changed = append(noticeDoc.Changed, entry(skill))
		}
	}
	for name := range prior {
		if _, ok := now[name]; !ok {
			noticeDoc.Removed = append(noticeDoc.Removed, name)
		}
	}
	byName := func(a, b skillsDeltaEntry) int { return strings.Compare(a.Name, b.Name) }
	slices.SortFunc(noticeDoc.Added, byName)
	slices.SortFunc(noticeDoc.Changed, byName)
	slices.Sort(noticeDoc.Removed)
	changed = len(noticeDoc.Added)+len(noticeDoc.Changed)+len(noticeDoc.Removed) > 0
	raw, err := json.MarshalIndent(noticeDoc, "", "  ")
	if err != nil {
		return "", false, false
	}
	return string(raw), changed, true
}
