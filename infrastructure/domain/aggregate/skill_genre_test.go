package aggregate

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// skillManualOK is a body that holds every manual rule: routing sections,
// a check, a manifest reference that ships, and provenance as a list.
const skillManualOK = "## Coverage\nRelease notes cover merged changes, grouped by area.\n\n## Format\nOne line per change under its area heading; details live in `references/layout.md`.\n\n## Verify\nThe note lists every merged change once.\n\n## Verified\n- The owner approved the grouped layout on 2026-11-26.\n- `references/layout.md` matches the approved sample."

var skillManualFiles = []valueobject.SkillFile{
	{Path: "references/layout.md", Content: "# Layout\narea heading, one line per change", Evidence: &valueobject.SkillFileEvidence{Kind: "quote", Quote: "group it like the last notes"}},
}

func manualRules(body string, files []valueobject.SkillFile) map[SkillRule]bool {
	got := map[SkillRule]bool{}
	for _, v := range CheckSkillManual(body, files) {
		got[v.Rule] = true
	}
	return got
}

func TestSkillManualAdmitsAReferenceDocument(t *testing.T) {
	if vs := CheckSkillManual(skillManualOK, skillManualFiles); len(vs) != 0 {
		t.Fatalf("a manual broke %v", vs)
	}
}

func TestSkillManualRefusesWhatIsNotAReference(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		files []valueobject.SkillFile
		rule  SkillRule
	}{
		{"no routing section", "## Verify\nIt reads.\n\n## Verified\n- the owner said so", skillManualFiles, SkillRuleManualSection},
		{"coverage but no check section", "## Coverage\nRelease notes cover merged changes.\n\n## Verified\n- the owner said so", skillManualFiles, SkillRuleManualVerify},
		{"empty verify", strings.Replace(skillManualOK, "The note lists every merged change once.", "", 1), skillManualFiles, SkillRuleManualVerify},
		{"a named file the manifest lacks", strings.Replace(skillManualOK, "references/layout.md", "references/missing.md", -1), skillManualFiles, SkillRuleManualFiles},
		{"provenance as prose", strings.Replace(skillManualOK, "- The owner approved the grouped layout on 2026-11-26.\n- `references/layout.md` matches the approved sample.", "the owner approved it", 1), skillManualFiles, SkillRuleVerified},
		{"two provenance sections", skillManualOK + "\n\n## Verified\n- again", skillManualFiles, SkillRuleVerified},
		{"empty provenance", strings.Replace(skillManualOK, "- The owner approved the grouped layout on 2026-11-26.\n- `references/layout.md` matches the approved sample.", "", 1), skillManualFiles, SkillRuleVerified},
		{"a date outside verified", strings.Replace(skillManualOK, "\n\n## Verified", "\nApproved on 2026-11-26.\n\n## Verified", 1), skillManualFiles, SkillRuleProcedureLog},
	}
	for _, c := range cases {
		found := false
		for _, v := range CheckSkillManual(c.body, c.files) {
			found = found || v.Rule == c.rule
		}
		if !found {
			t.Errorf("%s: %s did not fire", c.name, c.rule)
		}
	}
}

// A manual's "## Verified" names at least one check as a list item; a
// procedure's may be prose. The stricter bar is what tells the two genres
// apart inside the shared section.
func TestSkillVerifiedBarDiffersByGenre(t *testing.T) {
	prose := strings.Replace(skillProcedureOK, "- Call #4's rerun printed `PASS` for every package on 2026-11-26.", "the rerun printed PASS for every package", 1)
	if vs := CheckSkillProcedure(prose); len(vs) != 0 {
		t.Fatalf("a procedure's prose provenance was refused: %v", vs)
	}
	manualProse := strings.Replace(skillManualOK, "- The owner approved the grouped layout on 2026-11-26.\n- `references/layout.md` matches the approved sample.", "the owner approved the grouped layout", 1)
	if !manualRules(manualProse, skillManualFiles)[SkillRuleVerified] {
		t.Error("a manual's prose provenance passed: it must name at least one check as a list item")
	}
}

// "## Verified" is optional: a skill can rest on external sources, so a
// body without the section is clean under either genre. When it is present
// it must still be one non-empty section — and a manual's names a check.
func TestSkillVerifiedIsOptional(t *testing.T) {
	procedureNoVerified := strings.Replace(skillProcedureOK, "\n\n## Verified\n- Call #4's rerun printed `PASS` for every package on 2026-11-26.", "", 1)
	if vs := CheckSkillBodyContract(procedureNoVerified, nil, enum.SkillGenreProcedure); len(vs) != 0 {
		t.Fatalf("a procedure without ## Verified broke %v", vs)
	}
	manualNoVerified := strings.Replace(skillManualOK, "\n\n## Verified\n- The owner approved the grouped layout on 2026-11-26.\n- `references/layout.md` matches the approved sample.", "", 1)
	if vs := CheckSkillBodyContract(manualNoVerified, skillManualFiles, enum.SkillGenreManual); len(vs) != 0 {
		t.Fatalf("a manual without ## Verified broke %v", vs)
	}
	// Two sections, an empty one, and a manual's prose-only one still break.
	two := procedureNoVerified + "\n\n## Verified\n- once\n\n## Verified\n- twice"
	if !ruleFired(CheckSkillProcedure(two), SkillRuleVerified) {
		t.Error("two ## Verified sections passed")
	}
	empty := procedureNoVerified + "\n\n## Verified\n"
	if !ruleFired(CheckSkillProcedure(empty), SkillRuleVerified) {
		t.Error("an empty ## Verified section passed")
	}
	manualProse := strings.Replace(manualNoVerified, "\n\n## Verify\nThe note lists every merged change once.", "\n\n## Verify\nThe note lists every merged change once.\n\n## Verified\nthe owner approved the layout", 1)
	if !ruleFired(CheckSkillManual(manualProse, skillManualFiles), SkillRuleVerified) {
		t.Error("a manual's prose-only ## Verified passed: it must name a check as a list item")
	}
}

func ruleFired(vs []SkillRuleViolation, rule SkillRule) bool {
	for _, v := range vs {
		if v.Rule == rule {
			return true
		}
	}
	return false
}

func TestSkillRuleGenreRefusesAnUnknownGenre(t *testing.T) {
	for _, c := range []struct {
		genre enum.SkillGenre
		ok    bool
	}{
		{"", true}, {enum.SkillGenreProcedure, true}, {enum.SkillGenreManual, true},
		{enum.SkillGenre("reference"), false}, {enum.SkillGenre("PROCEDURE"), false},
	} {
		in := skillDraftOK()
		in.Genre = c.genre
		if got := !brokenRules(in)[SkillRuleGenre]; got != c.ok {
			t.Errorf("genre(%q) passes = %v, want %v", c.genre, got, c.ok)
		}
	}
}

// The declared genre picks the body-shape bar: a manual needs one "## "
// section where a procedure still needs two sections or two numbered steps.
// The same one-section body passes as manual and fails as procedure — the
// pass/reject pair the genre field exists to separate. (## Verified does
// not count here: this is the draft's shape bar, the contract check is the
// stricter one.)
func TestSkillDraftBodyShapeFollowsTheDeclaredGenre(t *testing.T) {
	body := "## Coverage\nRelease notes cover merged changes, grouped by area."
	manual := skillDraftOK()
	manual.Genre = enum.SkillGenreManual
	manual.Body = body
	if brokenRules(manual)[SkillRuleBodyShape] {
		t.Error("a manual's one-section body was refused by body-shape")
	}
	procedure := skillDraftOK()
	procedure.Body = body
	if !brokenRules(procedure)[SkillRuleBodyShape] {
		t.Error("the same body passed as procedure: the stricter shape still applies")
	}
	unset := skillDraftOK()
	unset.Body = body
	if !brokenRules(unset)[SkillRuleBodyShape] {
		t.Error("an unset genre took the manual bar: unset means procedure")
	}
}

func TestSkillGenreOrDefault(t *testing.T) {
	if got := SkillGenreOrDefault(""); got != enum.SkillGenreProcedure {
		t.Errorf("unset genre = %q, want procedure", got)
	}
	if got := SkillGenreOrDefault(enum.SkillGenreManual); got != enum.SkillGenreManual {
		t.Errorf("manual genre = %q, want manual", got)
	}
}

func TestCheckSkillBodyContractDispatchesOnGenre(t *testing.T) {
	// The same body that fails the procedure contract passes the manual one.
	if vs := CheckSkillBodyContract(skillManualOK, skillManualFiles, enum.SkillGenreProcedure); len(vs) == 0 {
		t.Fatal("the procedure contract admitted a manual body")
	}
	if vs := CheckSkillBodyContract(skillManualOK, skillManualFiles, enum.SkillGenreManual); len(vs) != 0 {
		t.Fatalf("the manual contract refused its own body: %v", vs)
	}
	// An unparsed genre falls back to the stricter procedure contract.
	if vs := CheckSkillBodyContract(skillManualOK, skillManualFiles, enum.SkillGenre("bogus")); len(vs) == 0 {
		t.Fatal("an unknown genre skipped the contract entirely")
	}
}

// InferSkillGenre reads a body found on disk with the same rules a draft is
// held to: the genre whose contract the body satisfies, procedure winning
// when it satisfies both or neither.
func TestInferSkillGenre(t *testing.T) {
	for _, c := range []struct {
		name  string
		body  string
		files []valueobject.SkillFile
		want  enum.SkillGenre
	}{
		{"a procedure body", skillProcedureOK, nil, enum.SkillGenreProcedure},
		{"a manual body", skillManualOK, skillManualFiles, enum.SkillGenreManual},
		{"a body satisfying neither", "plain prose with no structure", nil, enum.SkillGenreProcedure},
		{"a body satisfying both", skillProcedureOK, nil, enum.SkillGenreProcedure},
	} {
		if got := InferSkillGenre(c.body, c.files); got != c.want {
			t.Errorf("%s: InferSkillGenre = %q, want %q", c.name, got, c.want)
		}
	}
}
