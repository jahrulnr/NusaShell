package skill

import (
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// catalogHeader opens every catalog render — the committed head's skills
// section and the skills tool's answer share it, so CatalogDelta can
// prove two texts are catalog renders before diffing them line by line.
const catalogHeader = "Skills you can use. Read a skill's full instructions with read_skill before acting on it."

// RenderCatalog renders the effective skills catalog as one line per
// skill — name, source, and a single-line description — the text the
// skills tool reports and the committed head's skills section carries.
// Path, digest, and frontmatter stay out: the model picks a skill by
// name and description, and read_skill resolves the rest. An empty
// catalog renders nothing, so the head omits the section.
func RenderCatalog(catalog repository.SkillCatalog) string {
	skills := slices.Clone(catalog.Skills)
	slices.SortFunc(skills, func(a, b repository.Skill) int { return strings.Compare(a.Name, b.Name) })
	if len(skills) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(catalogHeader)
	for _, s := range skills {
		line := "- " + s.Name + " [" + s.Source + "]"
		if desc := strings.Join(strings.Fields(s.Description), " "); desc != "" {
			line += ": " + desc
		}
		b.WriteByte('\n')
		b.WriteString(line)
	}
	return b.String()
}

// catalogLineName is the name a catalog line carries — the text after
// "- " up to the first space.
func catalogLineName(line string) string {
	body := strings.TrimPrefix(line, "- ")
	if i := strings.IndexByte(body, ' '); i >= 0 {
		return body[:i]
	}
	return body
}

// catalogLines parses a catalog render into name → full line. ok is
// false for anything that is not the header followed by "- " lines only,
// so a baseline in another shape cannot be diffed by accident.
func catalogLines(text string) (map[string]string, bool) {
	if !strings.HasPrefix(text, catalogHeader) {
		return nil, false
	}
	rest := text[len(catalogHeader):]
	lines := map[string]string{}
	if rest == "" {
		return lines, true
	}
	if !strings.HasPrefix(rest, "\n") {
		return nil, false
	}
	for _, line := range strings.Split(rest[1:], "\n") {
		if !strings.HasPrefix(line, "- ") {
			return nil, false
		}
		lines[catalogLineName(line)] = line
	}
	return lines, true
}

// CatalogDelta compares two catalog renders line by line. comparable is
// true only when both texts are "" or both are catalog renders — an
// empty baseline against a render, an old JSON render, or an error text
// is incomparable, and the caller announces the full render as the new
// baseline. Lines compare whole and group by name: an added name lists
// its full current line, a name in both whose line differs is Changed,
// and a name only in prior is Removed as a bare name. The notice omits
// empty groups, sorts each by name, and is "" when nothing the model
// reads differs — a field the render does not carry cannot perturb it.
func CatalogDelta(prior, current string) (notice string, changed, comparable bool) {
	if prior == "" || current == "" {
		return "", false, prior == current
	}
	before, ok := catalogLines(prior)
	if !ok {
		return "", false, false
	}
	after, ok := catalogLines(current)
	if !ok {
		return "", false, false
	}
	var added, edited []string
	for name, line := range after {
		old, ok := before[name]
		switch {
		case !ok:
			added = append(added, line)
		case old != line:
			edited = append(edited, line)
		}
	}
	var removed []string
	for name := range before {
		if _, ok := after[name]; !ok {
			removed = append(removed, name)
		}
	}
	changed = len(added)+len(edited)+len(removed) > 0
	if !changed {
		return "", false, true
	}
	byName := func(a, b string) int { return strings.Compare(catalogLineName(a), catalogLineName(b)) }
	slices.SortFunc(added, byName)
	slices.SortFunc(edited, byName)
	slices.Sort(removed)
	var b strings.Builder
	b.WriteString("The skills list changed. Skills not named below are unchanged.")
	for _, group := range []struct {
		header string
		lines  []string
	}{{"Added:", added}, {"Changed:", edited}} {
		if len(group.lines) == 0 {
			continue
		}
		b.WriteString("\n" + group.header)
		for _, line := range group.lines {
			b.WriteByte('\n')
			b.WriteString(line)
		}
	}
	if len(removed) > 0 {
		b.WriteString("\nRemoved:")
		for _, name := range removed {
			b.WriteString("\n- " + name)
		}
	}
	return b.String(), true, true
}
