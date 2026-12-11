package aggregate

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Rules a learned skill's body answers to beyond the draft shape: which
// genre contract it keeps, the one "## Verified" provenance section every
// learned skill carries, and — for a manual — the routing sections and
// manifest references that make it a reference document.
const (
	SkillRuleGenre         SkillRule = "genre"
	SkillRuleVerified      SkillRule = "verified"
	SkillRuleManualSection SkillRule = "manual-section"
	SkillRuleManualVerify  SkillRule = "manual-verify"
	SkillRuleManualFiles   SkillRule = "manual-files"
)

var (
	verifiedHeading = regexp.MustCompile(`(?im)^## +verified *$`)
	listItemLine    = regexp.MustCompile(`(?m)^\s*(?:[-*+]|\d+[.)])\s+\S`)
	// manifestPathRef is a supporting-file path as a body names it: a class
	// root and a relative file path. Sentence punctuation stays out of the
	// class, so a trailing period or comma never joins the reference.
	manifestPathRef = regexp.MustCompile(`(?:references|templates|scripts)/[A-Za-z0-9._~/-]+`)
)

// SkillGenreOrDefault resolves the genre a draft declared: unset means
// procedure, the stricter contract — a manual is a choice the draft makes,
// never an accident of a thin body.
func SkillGenreOrDefault(g enum.SkillGenre) enum.SkillGenre {
	if g == "" {
		return enum.SkillGenreProcedure
	}
	return g
}

// CheckSkillBodyContract returns every rule the body breaks under its
// genre's contract. A procedure answers to CheckSkillProcedure; a manual to
// CheckSkillManual. An unparsed genre falls back to the procedure contract —
// the genre rule itself reports the bad value.
func CheckSkillBodyContract(body string, files []valueobject.SkillFile, genre enum.SkillGenre) []SkillRuleViolation {
	if SkillGenreOrDefault(genre) == enum.SkillGenreManual {
		return CheckSkillManual(body, files)
	}
	return CheckSkillProcedure(body)
}

// InferSkillGenre reads the genre of a body found on disk — a patch target
// or a stored file — with the same rules a draft is held to: the genre whose
// contract the body satisfies, procedure winning when it satisfies both or
// neither (the stricter default, whose violations then say what to fix).
func InferSkillGenre(body string, files []valueobject.SkillFile) enum.SkillGenre {
	if len(CheckSkillProcedure(body)) != 0 && len(CheckSkillManual(body, files)) == 0 {
		return enum.SkillGenreManual
	}
	return enum.SkillGenreProcedure
}

// checkSkillShared returns the rules every learned genre answers to: no
// filler wording, no incident-log shape outside "## Verified" — dates,
// tickets, environment facts, and verification context live there and
// nowhere else — and the provenance section itself. manual picks the
// stricter content bar inside checkSkillVerified.
func checkSkillShared(body string, manual bool) []SkillRuleViolation {
	var out []SkillRuleViolation
	if m := fillerWords.FindString(body); m != "" {
		out = append(out, SkillRuleViolation{Rule: SkillRuleProcedureFiller, Message: fmt.Sprintf("the body uses %q: every sentence should change what the reader does", m)})
	}
	outside := skillBodyOutsideVerified(body)
	if HasDateOrTicket(outside) || changeNoteLine.MatchString(outside) {
		out = append(out, SkillRuleViolation{Rule: SkillRuleProcedureLog, Message: "the body carries a date, a ticket, or a change note outside \"## Verified\": fold the lesson into the section it changes so the skill reads as current truth"})
	}
	return append(out, checkSkillVerified(body, manual)...)
}

// checkSkillVerified enforces the one provenance section a learned skill
// carries: exactly one "## Verified" heading, with content that says how the
// skill was verified — drawn from the turn's evidence, never fabricated. A
// manual names at least one check as a list item; a procedure's statement
// may be prose. Dates and environment facts are allowed inside this section
// alone, which is why the incident-log rule scans the body without it.
func checkSkillVerified(body string, manual bool) []SkillRuleViolation {
	var out []SkillRuleViolation
	locs := verifiedHeading.FindAllStringIndex(body, -1)
	switch {
	case len(locs) == 0:
		out = append(out, SkillRuleViolation{Rule: SkillRuleVerified, Message: `the body has no "## Verified" section: a learned skill records how it was verified — the check that ran, the call that worked, or the owner's words"`})
	case len(locs) > 1:
		out = append(out, SkillRuleViolation{Rule: SkillRuleVerified, Message: fmt.Sprintf(`the body has %d "## Verified" sections: verification is rewritten in place, one section only`, len(locs))})
	}
	if len(locs) != 1 {
		return out
	}
	content := skillSectionContent(body, verifiedHeading)
	if strings.TrimSpace(content) == "" {
		out = append(out, SkillRuleViolation{Rule: SkillRuleVerified, Message: `the "## Verified" section is empty: say how the skill was verified — the check that ran, the call that worked, or the owner's words`})
		return out
	}
	if manual && !listItemLine.MatchString(content) {
		out = append(out, SkillRuleViolation{Rule: SkillRuleVerified, Message: `the "## Verified" section of a manual names at least one check: a bullet or numbered line saying what was verified`})
	}
	return out
}

// skillBodyOutsideVerified is the body with every "## Verified" section
// removed — heading through the next "## " — so the incident-log rule reads
// only the text where dates and change notes are forbidden. With no section
// present the body is returned unchanged.
func skillBodyOutsideVerified(body string) string {
	locs := verifiedHeading.FindAllStringIndex(body, -1)
	if len(locs) == 0 {
		return body
	}
	var b strings.Builder
	prev := 0
	for _, loc := range locs {
		end := len(body)
		if next := anyH2.FindStringIndex(body[loc[1]:]); next != nil {
			end = loc[1] + next[0]
		}
		b.WriteString(body[prev:loc[0]])
		prev = end
	}
	b.WriteString(body[prev:])
	return b.String()
}

// skillSectionContent returns the text between the heading's match and the
// next "## " heading — "" when the heading is absent.
func skillSectionContent(body string, heading *regexp.Regexp) string {
	loc := heading.FindStringIndex(body)
	if loc == nil {
		return ""
	}
	rest := body[loc[1]:]
	if next := anyH2.FindStringIndex(rest); next != nil {
		rest = rest[:next[0]]
	}
	return rest
}

// CheckSkillManual returns every way a manual's body falls short of a
// reference document: at least one routing "## " section — something other
// than the verify and provenance sections — a nonempty "## Verify" saying
// how the result is checked, every supporting file the body names present
// in the manifest it ships, and the shared learned-body rules. A manual has
// no step order to check and no sprawl cap of its own; the draft's body-size
// rule still bounds it.
func CheckSkillManual(body string, files []valueobject.SkillFile) []SkillRuleViolation {
	var out []SkillRuleViolation
	add := func(rule SkillRule, format string, args ...any) {
		out = append(out, SkillRuleViolation{Rule: rule, Message: fmt.Sprintf(format, args...)})
	}
	if !skillHasRoutingSection(body) {
		add(SkillRuleManualSection, `the body has no routing "## " section: a manual routes the reader to its reference material — name what the skill covers in its own sections`)
	}
	if strings.TrimSpace(skillSectionContent(body, verifyHeading)) == "" {
		add(SkillRuleManualVerify, `the body has no "## Verify" section saying how the result is checked`)
	}
	for _, ref := range skillManifestRefs(body) {
		if !skillManifestHas(body, files, ref) {
			add(SkillRuleManualFiles, "%s is named by the body but is not in the manifest: every supporting file a manual references ships with it", ref)
		}
	}
	return append(out, checkSkillShared(body, true)...)
}

// skillHasRoutingSection reports whether the body holds a "## " heading
// that is not the verify or provenance section — the section a manual
// routes its reader through.
func skillHasRoutingSection(body string) bool {
	for _, m := range anyH2.FindAllStringIndex(body, -1) {
		line := body[m[0]:]
		if i := strings.IndexByte(line, '\n'); i >= 0 {
			line = line[:i]
		}
		title := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "##")))
		if title != "verify" && title != "verified" {
			return true
		}
	}
	return false
}

// skillManifestRefs lists the distinct supporting-file paths the body
// names, sorted so violations read in one order.
func skillManifestRefs(body string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range manifestPathRef.FindAllString(body, -1) {
		ref := strings.TrimRight(m, "./")
		if ref != "" && !seen[ref] {
			seen[ref] = true
			out = append(out, ref)
		}
	}
	sort.Strings(out)
	return out
}

// skillManifestHas reports whether the manifest holds the referenced path.
// A manifest path containing spaces extracts from the body as its first
// word, so it counts only when the full path is what the body names.
func skillManifestHas(body string, files []valueobject.SkillFile, ref string) bool {
	for _, f := range files {
		if f.Path == ref {
			return true
		}
		if strings.HasPrefix(f.Path, ref+" ") && strings.Contains(body, f.Path) {
			return true
		}
	}
	return false
}
