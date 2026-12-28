package skill

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// builderExecCall is an exec call with a real command input and a stored
// result — the shape a builder room's history leaves for evidence.
func builderExecCall(t *testing.T, id, command, output string, failed bool) entity.ToolCall {
	t.Helper()
	tc, err := entity.NewToolCall(id, "exec", fmt.Sprintf(`{"command":%q}`, command), enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	tc.SetOutput(output)
	tc.SetFailed(failed)
	return tc
}

// builderFactsWith is validateFacts plus the builder mark and the calls a
// builder room's history would carry.
func builderFactsWith(calls ...entity.ToolCall) Facts {
	f := validateFacts(validateQuote)
	f.Builder = true
	f.Calls = calls
	return f
}

func scriptFile(evidence *valueobject.SkillFileEvidence) []valueobject.SkillFile {
	return []valueobject.SkillFile{{
		Path: "scripts/run.sh", Content: "echo hi",
		Evidence: evidence,
	}}
}

// In a builder room a script's citation must rest on the exec run that
// passed and named the script: a passing run of the file is admitted.
func TestBuilderScriptNeedsThePassingRunThatNamesIt(t *testing.T) {
	pass := builderExecCall(t, "run-1", "sh scripts/run.sh", "hi\n(exit 0, 0.2s)", false)
	d := validateDraft()
	c := validateCheck(d, builderFactsWith(pass))
	c.Files = scriptFile(&valueobject.SkillFileEvidence{Kind: "call", Call: "run-1", Tool: "exec"})
	if r := Validate(c); len(r.Violations) != 0 {
		t.Fatalf("a passing run naming the script: %+v", r.Violations)
	}
}

// Every broken shape is refused with the rule's own message.
func TestBuilderScriptRefusals(t *testing.T) {
	pass := builderExecCall(t, "run-1", "sh scripts/run.sh", "hi\n(exit 0, 0.2s)", false)
	fail := builderExecCall(t, "run-2", "sh scripts/run.sh", "boom\n(exit 1, 0.2s)", false)
	other := builderExecCall(t, "run-3", "sh scripts/other.sh", "hi\n(exit 0, 0.2s)", false)
	fetch := validateCall(t, "fetch-1", "docs", false)

	for _, tc := range []struct {
		name     string
		calls    []entity.ToolCall
		evidence *valueobject.SkillFileEvidence
		want     string
	}{
		{"exit 1", []entity.ToolCall{fail},
			&valueobject.SkillFileEvidence{Kind: "call", Call: "run-2", Tool: "exec"},
			"did not end with exit 0"},
		{"other script", []entity.ToolCall{other},
			&valueobject.SkillFileEvidence{Kind: "call", Call: "run-3", Tool: "exec"},
			"does not name run.sh"},
		{"quote", []entity.ToolCall{pass},
			&valueobject.SkillFileEvidence{Kind: "quote", Quote: validateQuote},
			"a script rests on the exec run that passed"},
		{"web_fetch", []entity.ToolCall{fetch},
			&valueobject.SkillFileEvidence{Kind: "call", Call: "fetch-1", Tool: "fetch_page"},
			"a script rests on the exec run that passed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := validateDraft()
			c := validateCheck(d, builderFactsWith(tc.calls...))
			c.Files = scriptFile(tc.evidence)
			r := Validate(c)
			found := ""
			for _, v := range r.Violations {
				if v.Rule == RuleFileEvidence && strings.Contains(v.Message, tc.want) {
					found = v.Message
				}
			}
			if found == "" {
				t.Fatalf("violations = %+v, want file-evidence containing %q", r.Violations, tc.want)
			}
			if !strings.HasPrefix(found, "scripts/run.sh: ") {
				t.Fatalf("message = %q, want the file path prefix", found)
			}
		})
	}
}

// The same exit-1 citation outside a builder room keeps today's result:
// any proven call passes, because Facts.Builder is unset.
func TestScriptExitOneCitationOutsideBuilderUnchanged(t *testing.T) {
	fail := builderExecCall(t, "run-2", "sh scripts/run.sh", "boom\n(exit 1, 0.2s)", false)
	f := validateFacts(validateQuote)
	f.Calls = []entity.ToolCall{fail}
	d := validateDraft()
	c := validateCheck(d, f)
	c.Files = scriptFile(&valueobject.SkillFileEvidence{Kind: "call", Call: "run-2", Tool: "exec"})
	if r := Validate(c); len(r.Violations) != 0 {
		t.Fatalf("without Builder the exit-1 citation: %+v", r.Violations)
	}
}

// A references/ file keeps the ordinary rule in a builder room: a proven
// web_fetch citation still passes, exec evidence is still refused by the
// source-tool shape check.
func TestBuilderNonScriptFileKeepsOrdinaryEvidence(t *testing.T) {
	pass := builderExecCall(t, "run-1", "sh scripts/run.sh", "hi\n(exit 0, 0.2s)", false)
	fetch, err := entity.NewToolCall("fetch-1", "web_fetch", `{"url":"https://example.com/api"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	fetch.SetOutput("api docs")

	d := validateDraft()
	c := validateCheck(d, builderFactsWith(pass, fetch))
	c.Files = []valueobject.SkillFile{{
		Path: "references/api.md", Content: "api notes",
		Evidence: &valueobject.SkillFileEvidence{Kind: "call", Call: "fetch-1", Tool: "web_fetch"},
	}}
	if r := Validate(c); len(r.Violations) != 0 {
		t.Fatalf("a reference on web_fetch: %+v", r.Violations)
	}

	d = validateDraft()
	c = validateCheck(d, builderFactsWith(pass))
	c.Files = []valueobject.SkillFile{{
		Path: "references/api.md", Content: "api notes",
		Evidence: &valueobject.SkillFileEvidence{Kind: "call", Call: "run-1", Tool: "exec"},
	}}
	r := Validate(c)
	if !validateReported(r)[RuleFileEvidence] {
		t.Fatalf("a reference on exec: %+v; want file-evidence", r.Violations)
	}
}
