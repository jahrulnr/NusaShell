package aggregate

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func skillDraftOK() SkillProposalInput {
	return SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod, Name: "release-notes",
		Description: "Use when writing release notes from merged changes",
		Body:        "## Steps\n1. read the log\n2. group by area",
		Evidence:    "write release notes like the last one", EvidenceKind: enum.SkillEvidenceQuote,
	}
}

func brokenRules(in SkillProposalInput) map[SkillRule]bool {
	got := map[SkillRule]bool{}
	for _, v := range CheckSkillDraft(in) {
		got[v.Rule] = true
	}
	return got
}

func TestSkillDraftThatFollowsEveryRuleIsAdmitted(t *testing.T) {
	if vs := CheckSkillDraft(skillDraftOK()); len(vs) != 0 {
		t.Fatalf("a valid method was refused: %+v", vs)
	}
}

func TestSkillRuleNameClassAcceptsOnlyClassLevelNames(t *testing.T) {
	for _, c := range []struct {
		name string
		ok   bool
	}{
		{"release-notes", true}, {"go-1-22", true}, {"x", true}, {strings.Repeat("a", SkillNameMax), true},
		{"", false}, {"Release-Notes", false}, {"release notes", false}, {"-release", false},
		{"release-", false}, {"release--notes", false}, {"release_notes", false}, {"1release", false},
		{strings.Repeat("a", SkillNameMax+1), false},
	} {
		in := skillDraftOK()
		in.Name = c.name
		if got := !brokenRules(in)[SkillRuleNameClass]; got != c.ok {
			t.Errorf("name-class(%q) passes = %v, want %v", c.name, got, c.ok)
		}
	}
}

func TestSkillRuleNameIncidentRefusesOneSessionsFingerprint(t *testing.T) {
	for _, c := range []struct {
		name string
		ok   bool
	}{
		{"release-notes", true}, {"go-1-22", true}, {"errors-catalog", true}, {"error-handling", true},
		{"panic-recovery", true}, {"timeout-tuning", true}, {"http-2", true},
		{"sha-256", true}, {"utf-16", true}, {"node-22", true}, {"postgres-16", true},
		// lowercase ticket shapes read as versions by design; the owner chose the uppercase form
		{"jira-12", true},
		{"fix-2026-11-26", false}, {"AB-1234", false}, {"exit-status-1", false}, {"status-500", false},
		// lowercase http never matches the ticket-key or error-code shapes; the owner
		// chose the uppercase ticket form, so http-404 reads as a version-like name
		{"http-404", true},
	} {
		in := skillDraftOK()
		in.Name = c.name
		if got := !brokenRules(in)[SkillRuleNameIncident]; got != c.ok {
			t.Errorf("name-incident(%q) passes = %v, want %v", c.name, got, c.ok)
		}
	}
}

func TestSkillRuleDescriptionLengthCapsAt280Characters(t *testing.T) {
	in := skillDraftOK()
	in.Description = "Use when " + strings.Repeat("a", SkillDescriptionMax-len("Use when "))
	if brokenRules(in)[SkillRuleDescriptionLength] {
		t.Error("a 280-character description was refused")
	}
	in.Description += "a"
	if !brokenRules(in)[SkillRuleDescriptionLength] {
		t.Error("a 281-character description was accepted")
	}
	in.Description = "Use when " + strings.Repeat("é", SkillDescriptionMax-len("Use when "))
	if brokenRules(in)[SkillRuleDescriptionLength] {
		t.Error("280 multibyte characters were refused: the cap counts characters, not bytes")
	}
}

func TestSkillRuleDescriptionTriggerNeedsAWholeUseWhenPhrase(t *testing.T) {
	for _, c := range []struct {
		desc string
		ok   bool
	}{
		{"Use when writing release notes", true},
		{"Write release notes. USE WHEN the log grows", true},
		{"Write release notes from merged changes", false},
		{"Writes release notes when asked", false},
		{"Reuse when the template matches", false},
		{"Misuse when inputs are odd", false},
		{"", false},
	} {
		in := skillDraftOK()
		in.Description = c.desc
		if got := !brokenRules(in)[SkillRuleDescriptionTrigger]; got != c.ok {
			t.Errorf("trigger(%q) passes = %v, want %v", c.desc, got, c.ok)
		}
	}
}

func TestSkillRuleOpShapeMatchesTheOpAndItsTarget(t *testing.T) {
	create := skillDraftOK()
	named := skillDraftOK()
	named.TargetName = "release-notes"
	patch := skillDraftOK()
	patch.Op, patch.TargetName, patch.TargetDigest, patch.TargetLevel = enum.SkillProposalPatch, "release-notes", "d1", enum.SkillLevelAgent
	renamed := patch
	renamed.Name = "release-log"
	noDigest := patch
	noDigest.TargetDigest = ""
	ownerLevel := patch
	ownerLevel.TargetLevel = enum.SkillLevelUser
	for _, c := range []struct {
		name string
		in   SkillProposalInput
		ok   bool
	}{
		{"a create with no target", create, true},
		{"a create that names a target", named, false},
		{"a patch that rewrites its own name", patch, true},
		{"a patch that renames the skill it rewrites", renamed, false},
		{"a patch with no digest", noDigest, false},
		{"a patch of a skill the owner took over", ownerLevel, false},
	} {
		if got := !brokenRules(c.in)[SkillRuleOpShape]; got != c.ok {
			t.Errorf("%s passes = %v, want %v", c.name, got, c.ok)
		}
	}
}

func TestSkillRuleBodySizeCapsAt100KiB(t *testing.T) {
	head := "## Steps\n1. read the log\n2. group by area\n"
	in := skillDraftOK()
	in.Body = head + strings.Repeat("a", SkillBodyMax-len(head))
	if brokenRules(in)[SkillRuleBodySize] {
		t.Error("a body of exactly 100 KB was refused")
	}
	in.Body += "a"
	if !brokenRules(in)[SkillRuleBodySize] {
		t.Error("a body one byte over 100 KB was accepted")
	}
}

func TestSkillRuleBodyShapeNeedsTwoSectionsOrTwoSteps(t *testing.T) {
	for _, c := range []struct {
		body string
		ok   bool
	}{
		{"## Steps\nfirst\n## Checks\nsecond", true},
		{"1. read the log\n2. group by area", true},
		{"## Only one\nsome text", false},
		{"plain text with no structure", false},
	} {
		in := skillDraftOK()
		in.Body = c.body
		if got := !brokenRules(in)[SkillRuleBodyShape]; got != c.ok {
			t.Errorf("body-shape(%q) passes = %v, want %v", c.body, got, c.ok)
		}
	}
}

func TestSkillRuleEvidenceKindMatchesTheSkillKind(t *testing.T) {
	for _, c := range []struct {
		kind enum.SkillKind
		ev   enum.SkillEvidenceKind
		ok   bool
	}{
		{enum.SkillKindTool, enum.SkillEvidenceCall, true},
		{enum.SkillKindTool, enum.SkillEvidenceQuote, false},
		{enum.SkillKindTool, enum.SkillEvidenceRewrite, false},
		{enum.SkillKindTool, enum.SkillEvidenceRepeat, false},
		{enum.SkillKindMethod, enum.SkillEvidenceQuote, true},
		{enum.SkillKindMethod, enum.SkillEvidenceRewrite, true},
		{enum.SkillKindMethod, enum.SkillEvidenceRepeat, true},
		{enum.SkillKindMethod, enum.SkillEvidenceCall, false},
	} {
		in := skillDraftOK()
		in.Kind, in.EvidenceKind = c.kind, c.ev
		if got := !brokenRules(in)[SkillRuleEvidenceKind]; got != c.ok {
			t.Errorf("%s resting on %s passes = %v, want %v", c.kind, c.ev, got, c.ok)
		}
	}
	in := skillDraftOK()
	in.Kind = ""
	if brokenRules(in)[SkillRuleEvidenceKind] {
		t.Error("an unknown kind reported an evidence rule; the caller reports the kind")
	}
}

func TestSkillRuleEvidenceNeedsItsTextOnceProven(t *testing.T) {
	in := skillDraftOK()
	in.Evidence = "   "
	if !brokenRules(in)[SkillRuleEvidenceKind] {
		t.Error("a proven citation with no text was admitted")
	}
	in = skillDraftOK()
	in.EvidenceKind, in.Evidence = "", ""
	if brokenRules(in)[SkillRuleEvidenceKind] {
		t.Error("an unproven citation reported a text rule; the caller reports the citation")
	}
}

func TestSkillRuleToolNameNeedsTheToolAToolSkillIsAbout(t *testing.T) {
	in := skillDraftOK()
	in.Kind, in.EvidenceKind, in.Tool = enum.SkillKindTool, enum.SkillEvidenceCall, ""
	if !brokenRules(in)[SkillRuleToolName] {
		t.Error("a tool skill that names no tool was admitted")
	}
	in.Tool = "fetch_page"
	if brokenRules(in)[SkillRuleToolName] {
		t.Error("a tool skill naming its tool was refused")
	}
	if brokenRules(skillDraftOK())[SkillRuleToolName] {
		t.Error("a method reported a tool rule")
	}
}

func TestSkillDraftReportsEveryRuleItBreaks(t *testing.T) {
	in := skillDraftOK()
	in.Name = "Release Notes"
	in.Description = "Write release notes " + strings.Repeat("x", 300)
	in.Body = "## Only one\nplain"
	in.Kind, in.EvidenceKind = enum.SkillKindTool, enum.SkillEvidenceQuote
	in.Tool = "fetch_page"
	want := map[SkillRule]bool{
		SkillRuleNameClass: true, SkillRuleDescriptionLength: true, SkillRuleDescriptionTrigger: true,
		SkillRuleBodyShape: true, SkillRuleEvidenceKind: true,
	}
	got := brokenRules(in)
	for r := range want {
		if !got[r] {
			t.Errorf("rule %s not reported", r)
		}
	}
	for r := range got {
		if !want[r] {
			t.Errorf("rule %s reported but not broken", r)
		}
	}
}

func TestHasDateOrTicketFindsDatesAndTicketNumbers(t *testing.T) {
	for _, c := range []struct {
		text string
		want bool
	}{
		{"shipped on 2026-11-26", true}, {"see AB-1234", true}, {"fixed in JIRA-12", true}, {"closes #1234", true},
		{"plain text", false}, {"go 1.22 and go-1-22", false}, {"sha-256 and utf-16", false}, {"node-22 and postgres-16", false},
	} {
		if got := HasDateOrTicket(c.text); got != c.want {
			t.Errorf("HasDateOrTicket(%q) = %v, want %v", c.text, got, c.want)
		}
	}
}

func TestAFifteenKBMethodBodyIsAdmitted(t *testing.T) {
	in := skillDraftOK()
	in.Body = strings.Repeat("## Step\n1. read the log, then group it by area\n", 320)
	if len(in.Body) < 14*1024 || len(in.Body) > 16*1024 {
		t.Fatalf("fixture is %d bytes, want about 15 KB", len(in.Body))
	}
	if vs := CheckSkillDraft(in); len(vs) != 0 {
		t.Fatalf("a 15 KB method was refused: %+v", vs)
	}
}

func TestSkillRuleQuoteNeedsThreeWords(t *testing.T) {
	for _, c := range []struct {
		quote string
		ok    bool
	}{
		{"release", false},
		{"release notes", false},
		{"write release notes", true},
		{"ship: the notes!", true},
	} {
		in := skillDraftOK()
		in.Evidence = c.quote
		if got := !brokenRules(in)[SkillRuleQuoteWords]; got != c.ok {
			t.Errorf("quote-words(%q) passes = %v, want %v", c.quote, got, c.ok)
		}
	}
}

func TestSkillRuleBlankQuoteIsOnlyTheMissingEvidence(t *testing.T) {
	in := skillDraftOK()
	in.Evidence = "  "
	broken := brokenRules(in)
	if !broken[SkillRuleEvidenceKind] {
		t.Error("a blank citation was not reported as missing evidence")
	}
	if broken[SkillRuleQuoteWords] {
		t.Error("a blank citation was also reported as a short quote: one cause, one violation")
	}
}

func TestSkillRuleDescriptionIncidentRefusesOneSessionsFingerprint(t *testing.T) {
	in := skillDraftOK()
	in.Description = "Use when writing release notes for JIRA-12"
	if !brokenRules(in)[SkillRuleDescriptionIncident] {
		t.Error("a ticket number in the description passes")
	}
	in = skillDraftOK()
	if brokenRules(in)[SkillRuleDescriptionIncident] {
		t.Error("a plain description was refused")
	}
}

// skillProcedureOK is a body that holds every procedure rule.
const skillProcedureOK = "## Steps\n1. Rerun the suite with `TZ=UTC go test ./integration/...`.\n2. Only when it still fails, read the first failing case.\n\n## Pitfalls\n- A pass without `TZ=UTC` proves nothing about the flake.\n\n## Verify\nThe rerun prints `PASS` for every package.\n\n## Verified\n- Call #4's rerun printed `PASS` for every package on 2026-11-26."

func TestSkillProcedureAdmitsAMethod(t *testing.T) {
	if vs := CheckSkillProcedure(skillProcedureOK); len(vs) != 0 {
		t.Fatalf("a procedure broke %v", vs)
	}
}

func TestSkillProcedureRefusesWhatIsNotAMethod(t *testing.T) {
	cases := []struct {
		name string
		body string
		rule SkillRule
	}{
		{"a remembered rule", "## Rule\nAlways deploy on Fridays.\n## Why\nThe owner said so.\n\n## Verified\n- the owner said so", SkillRuleProcedureSteps},
		{"one step", "## Steps\n1. Run `make release`.\n## Verify\nThe tag exists.\n\n## Verified\n- `git tag` listed it", SkillRuleProcedureSteps},
		{"nothing concrete", "## Steps\n1. Check the thing.\n2. Fix the thing.\n## Verify\nIt works.\n\n## Verified\n- it worked", SkillRuleProcedureConcrete},
		{"no check", "## Steps\n1. Run `make release`.\n2. Push the tag with `git push --tags`.\n\n## Verified\n- the tag pushed", SkillRuleProcedureVerify},
		{"empty check", "## Steps\n1. Run `make release`.\n2. Push the tag with `git push --tags`.\n## Verify\n\n## Verified\n- the tag pushed", SkillRuleProcedureVerify},
		{"filler", strings.Replace(skillProcedureOK, "Only when", "Make sure to, only when", 1), SkillRuleProcedureFiller},
		{"refusals", skillProcedureOK + "\n- Never skip.\n- Don't guess.\n- Do not rush.", SkillRuleProcedureNegative},
		{"sprawl", skillProcedureOK + strings.Repeat("\nmore", SkillProcedureMaxLines), SkillRuleProcedureSprawl},
		{"incident date", strings.Replace(skillProcedureOK, "\n\n## Verified", "\nBroke on 2026-11-26.\n\n## Verified", 1), SkillRuleProcedureLog},
		{"change note", strings.Replace(skillProcedureOK, "\n\n## Verified", "\nUpdate: added the rerun.\n\n## Verified", 1), SkillRuleProcedureLog},
		{"empty provenance", strings.Replace(skillProcedureOK, "- Call #4's rerun printed `PASS` for every package on 2026-11-26.", "", 1), SkillRuleVerified},
	}
	for _, c := range cases {
		found := false
		for _, v := range CheckSkillProcedure(c.body) {
			found = found || v.Rule == c.rule
		}
		if !found {
			t.Errorf("%s: %s did not fire", c.name, c.rule)
		}
	}
}

// Dates, tickets, and change notes are forbidden everywhere in a learned
// body except inside its one "## Verified" section — the only place
// provenance may carry them.
func TestSkillProcedureLogAllowsFactsInsideVerifiedOnly(t *testing.T) {
	for _, c := range []struct {
		name string
		body string
		ok   bool
	}{
		{"a date inside verified", skillProcedureOK, true},
		{"a date outside verified", strings.Replace(skillProcedureOK, "\n\n## Verified", "\nBroke on 2026-11-26.\n\n## Verified", 1), false},
		{"a change note inside verified", strings.Replace(skillProcedureOK, "- Call #4's rerun printed `PASS` for every package on 2026-11-26.", "- Update: the rerun now sets `TZ=UTC`.", 1), true},
		{"two verified sections", skillProcedureOK + "\n\n## Verified\n- again", false},
	} {
		broken := false
		for _, v := range CheckSkillProcedure(c.body) {
			broken = broken || v.Rule == SkillRuleProcedureLog || v.Rule == SkillRuleVerified
		}
		if broken == c.ok {
			t.Errorf("%s: log/verified rules fired = %v, want %v", c.name, broken, !c.ok)
		}
	}
}

func TestSkillRuleDescriptionAngleRefusesBracketMarkup(t *testing.T) {
	in := skillDraftOK()
	in.Description = "Use when wiring the <reg> module"
	if !brokenRules(in)[SkillRuleDescriptionAngle] {
		t.Error("an angle bracket in the description passes")
	}
	in = skillDraftOK()
	if brokenRules(in)[SkillRuleDescriptionAngle] {
		t.Error("a plain description was refused")
	}
}

func TestSkillRuleTodoRefusesUnfinishedPlaceholders(t *testing.T) {
	in := skillDraftOK()
	in.Body = "## Steps\n1. read the log\n2. group by area\n[TODO: write the verify step]\n\n## Verify\nit works"
	if !brokenRules(in)[SkillRuleTodo] {
		t.Error("a TODO line in the body passes")
	}
	in = skillDraftOK()
	in.Description = "[TODO: write the release notes steps]"
	if !brokenRules(in)[SkillRuleTodo] {
		t.Error("a description that is a TODO placeholder passes")
	}
	in = skillDraftOK()
	in.Description = "Use when [TODO: wiring] the module"
	if brokenRules(in)[SkillRuleTodo] {
		t.Error("a TODO mid-description was refused: only a description that is the placeholder counts")
	}
	in = skillDraftOK()
	in.Body = "## Steps\n1. read the log\n2. group by area\n\n```\n[TODO: an example inside a fence]\n```\n\n## Verify\nit works"
	if brokenRules(in)[SkillRuleTodo] {
		t.Error("a TODO inside a code fence was refused: a fenced placeholder is an example")
	}
	in = skillDraftOK()
	if brokenRules(in)[SkillRuleTodo] {
		t.Error("a body without TODOs was refused")
	}
}

func TestSkillRuleBodyFrontmatterRefusesABlockOfItsOwn(t *testing.T) {
	in := skillDraftOK()
	in.Body = "---\nname: other\ndescription: other\n---\n\n## Steps\n1. read the log\n2. group by area\n\n## Verify\nit works"
	got := ""
	for _, v := range CheckSkillDraft(in) {
		if v.Rule == SkillRuleBodyFrontmatter {
			got = v.Message
		}
	}
	if got == "" {
		t.Fatal("a body opening its own frontmatter passes")
	}
	if !strings.Contains(got, "name, description") {
		t.Errorf("the refusal %q does not name the keys the block declares", got)
	}
	in = skillDraftOK()
	in.Body = "---\n\na thematic break, then prose without keys\n\n---\n\n## Steps\n1. read the log\n2. group by area\n\n## Verify\nit works"
	if brokenRules(in)[SkillRuleBodyFrontmatter] {
		t.Error("a thematic break was read as frontmatter")
	}
	in = skillDraftOK()
	in.Body = "---\nname: other\n\n## Steps\n1. read the log\n2. group by area\n\n## Verify\nit works"
	if brokenRules(in)[SkillRuleBodyFrontmatter] {
		t.Error("an unclosed block was read as frontmatter")
	}
	in = skillDraftOK()
	if brokenRules(in)[SkillRuleBodyFrontmatter] {
		t.Error("a body without a frontmatter block was refused")
	}
}

// The change decides which learned rows leave the budget with it: a patch or a
// delete its target, a merge its target and sources, a create only its own
// leftover. Nothing else leaves, so no other row's bytes go uncounted.
func TestBudgetChangeLeavesOnlyWhatTheChangeReplaces(t *testing.T) {
	cases := []struct {
		name   string
		change BudgetChange
		leaves map[string]bool
	}{
		{"patch", BudgetChange{Op: enum.SkillProposalPatch, Target: "a"}, map[string]bool{"a": true, "b": false}},
		{"delete", BudgetChange{Op: enum.SkillProposalDelete, Target: "a"}, map[string]bool{"a": true, "b": false}},
		{"merge", BudgetChange{Op: enum.SkillProposalMerge, Target: "a", Sources: []string{"b"}}, map[string]bool{"a": true, "b": true, "c": false}},
		{"create", BudgetChange{Op: enum.SkillProposalCreate}, map[string]bool{"a": false, "b": false}},
		{"create over its leftover", BudgetChange{Op: enum.SkillProposalCreate, Leftover: "a"}, map[string]bool{"a": true, "b": false}},
		{"unset op", BudgetChange{Target: "a"}, map[string]bool{"a": false}},
	}
	for _, c := range cases {
		for name, want := range c.leaves {
			if got := c.change.Leaves(name); got != want {
				t.Errorf("%s: Leaves(%q) = %v, want %v", c.name, name, got, want)
			}
		}
	}
}

// Only a learned skill counts toward the learned-skill budget; the owner's own
// skills are shown on the page and never budgeted.
func TestLearnedCatalogBytesCountsOnlyLearnedSkills(t *testing.T) {
	if got := LearnedCatalogBytes(enum.SkillRootNusashell, "ab", "cde"); got != 5 {
		t.Errorf("a learned skill = %d bytes, want 5", got)
	}
	for _, root := range []enum.SkillRoot{enum.SkillRootGlobal, enum.SkillRootWorkspace, enum.SkillRootBuiltin, enum.SkillRootPlugin} {
		if got := LearnedCatalogBytes(root, "ab", "cde"); got != 0 {
			t.Errorf("a %s skill = %d bytes, want 0: it is not budgeted", root, got)
		}
	}
}

// Room for a new skill is judged by the largest name and description the
// draft rules allow: exactly the reserve fits, one byte less does not, and a
// budget of zero or less never has room.
func TestLearnedLibraryHasRoom(t *testing.T) {
	budget := 1000
	if !LearnedLibraryHasRoom(budget-SkillCreateReserve, budget) {
		t.Error("exactly the reserve left was refused")
	}
	if LearnedLibraryHasRoom(budget-SkillCreateReserve+1, budget) {
		t.Error("one byte less than the reserve left was admitted")
	}
	if LearnedLibraryHasRoom(1, SkillCreateReserve) {
		t.Error("one used byte over a reserve-sized budget was admitted")
	}
	for _, b := range []int{0, -1} {
		if LearnedLibraryHasRoom(0, b) {
			t.Errorf("budget %d has room", b)
		}
	}
}

func TestCheckSkillFileFrontmatter(t *testing.T) {
	if vs := CheckSkillFileFrontmatter(nil); len(vs) != 0 {
		t.Errorf("no keys was refused: %+v", vs)
	}
	if vs := CheckSkillFileFrontmatter([]string{"name", "description"}); len(vs) != 0 {
		t.Errorf("allowed keys were refused: %+v", vs)
	}
	vs := CheckSkillFileFrontmatter([]string{"foo"})
	if len(vs) != 1 || vs[0].Rule != SkillRuleFileFrontmatter {
		t.Fatalf("a foreign key = %+v, want one file-frontmatter violation", vs)
	}
	if !strings.Contains(vs[0].Message, "foo") {
		t.Errorf("the refusal %q does not name the foreign key", vs[0].Message)
	}
	vs = CheckSkillFileFrontmatter([]string{"metadata", "zzz", "aaa"})
	if len(vs) != 1 {
		t.Fatalf("two foreign keys = %+v, want one violation naming both", vs)
	}
	if !strings.Contains(vs[0].Message, "declares aaa, zzz") {
		t.Errorf("the refusal %q does not name the foreign keys in order", vs[0].Message)
	}
}
