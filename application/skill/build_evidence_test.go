package skill

import (
	"context"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// builderConvs is the builder room's store: Load answers the room and
// LoadAt its whole persisted history — the same port the review pass reads
// its source window with, which is where a builder's earlier-step calls
// are already visible.
type builderConvs struct {
	drepo.Conversation
	conv *aggregate.Conversation
	msgs []entity.Message
}

func (f *builderConvs) Load(context.Context, string) (*aggregate.Conversation, error) {
	return f.conv, nil
}

func (f *builderConvs) LoadAt(context.Context, string, int, int) ([]entity.Message, error) {
	return f.msgs, nil
}

// builderRoom is a skill builder room whose history holds the build brief
// and the work it did: an exec run and a web_fetch, each with output.
func builderRoom(t *testing.T) (*aggregate.Conversation, []entity.Message) {
	t.Helper()
	brief := newMsg(t, "brief", enum.RoleUser, "build a skill: convert markdown tables to CSV")
	brief.SetUserType(enum.LLMUserTypeSystem)
	// The exec run a script's evidence must name (#485): a real passing
	// result whose command names the script's file.
	execMsg := newMsg(t, "exec-step", enum.RoleAssistant, "")
	execCall, err := entity.NewToolCall("exec-step-call", "exec",
		`{"command":"python3 /staging/md-to-csv/scripts/convert.py < sample.md"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if err := execMsg.AddToolCall(execCall); err != nil {
		t.Fatal(err)
	}
	if err := execMsg.SetToolOutput("exec-step-call", "name,age\nada,36\n(exit 0, 0.4s)"); err != nil {
		t.Fatal(err)
	}
	execMsg.SetFinishReason(enum.FinishReasonToolCalls)
	msgs := []entity.Message{
		brief,
		execMsg,
		callRound(t, "fetch-step", "web_fetch", "csv format docs", false),
		finalReply(t, "done", "submitted"),
	}
	conv := room(t, msgs...)
	build, err := valueobject.NewSkillBuild(valueobject.SkillBuildOwner, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.SetBuild(build); err != nil {
		t.Fatal(err)
	}
	return conv, msgs
}

func builderDepsFor(t *testing.T, w *decideWorld, conv *aggregate.Conversation, msgs []entity.Message) (ManageDeps, context.Context) {
	t.Helper()
	return ManageDeps{
		Convs:     &builderConvs{conv: conv, msgs: msgs},
		Passes:    NewReviewPasses(),
		Catalog:   decideCatalog{w},
		Proposals: decideProposals{w},
		Ownership: decideOwnership{w},
		Decisions: decideDecisions{w},
		Writer:    decideWriter{w},
		Budget:    1 << 20,
	}, manageCtx()
}

// A builder cites its own work: a script rests on the builder's exec run, a
// reference on the web_fetch that sourced it, and the skill itself on a
// quote of the build brief — all proven against the room's own history,
// with no review pass bound.
func TestManageBuilderCitesItsOwnWork(t *testing.T) {
	w, _ := decideSetup()
	conv, msgs := builderRoom(t)
	deps, ctx := builderDepsFor(t, w, conv, msgs)
	res, err := Manage(ctx, deps, ManageInput{
		Action: ManageCreate, Kind: "method", Name: "md-to-csv",
		Description: "Use when converting markdown tables to CSV",
		Body:        manageBody,
		Files: []valueobject.SkillFile{
			{Path: "scripts/convert.py", Content: "import sys\nprint(sys.stdin.read())",
				Evidence: &valueobject.SkillFileEvidence{Kind: "call", Call: "#exec-step-call", Tool: "exec"}},
			{Path: "references/csv.md", Content: "CSV is comma-separated values",
				Evidence: &valueobject.SkillFileEvidence{Kind: "call", Call: "#fetch-step-call", Tool: "web_fetch"}},
		},
		Evidence: Citation{Kind: "quote", Quote: "convert markdown tables"},
		Reason:   "the build produced a working converter", Now: manageNow(),
	})
	if err != nil {
		t.Fatalf("manage: %v", err)
	}
	if !res.Applied {
		t.Fatalf("result = %+v, want applied with no violations", res)
	}
}

// A citation naming a call the room never made is refused like any other
// unproven citation.
func TestManageBuilderUnknownCallIsRefused(t *testing.T) {
	w, _ := decideSetup()
	conv, msgs := builderRoom(t)
	deps, ctx := builderDepsFor(t, w, conv, msgs)
	res, err := Manage(ctx, deps, ManageInput{
		Action: ManageCreate, Kind: "method", Name: "md-to-csv",
		Description: "Use when converting markdown tables to CSV",
		Body:        manageBody,
		Files: []valueobject.SkillFile{
			{Path: "scripts/convert.py", Content: "import sys",
				Evidence: &valueobject.SkillFileEvidence{Kind: "call", Call: "#99", Tool: "exec"}},
		},
		Evidence: Citation{Kind: "quote", Quote: "convert markdown tables"},
		Reason:   "the build produced a working converter", Now: manageNow(),
	})
	if err != nil {
		t.Fatalf("manage: %v", err)
	}
	if res.Applied || !hasRule(res, "file-evidence") {
		t.Fatalf("result = %+v, want a file-evidence refusal", res)
	}
	found := false
	for _, v := range res.Violations {
		if strings.Contains(v.Message, "not one of this turn's model calls") {
			found = true
		}
	}
	if !found {
		t.Fatalf("violations = %+v, want the unknown-call message", res.Violations)
	}
}

// The source-call rule binds a builder too: a reference may not rest on the
// builder's exec run — that is raw tool output, not a sourced reference.
func TestManageBuilderReferenceCannotCiteExec(t *testing.T) {
	w, _ := decideSetup()
	conv, msgs := builderRoom(t)
	deps, ctx := builderDepsFor(t, w, conv, msgs)
	res, err := Manage(ctx, deps, ManageInput{
		Action: ManageCreate, Kind: "method", Name: "md-to-csv",
		Description: "Use when converting markdown tables to CSV",
		Body:        manageBody,
		Files: []valueobject.SkillFile{
			{Path: "references/csv.md", Content: "CSV is comma-separated values",
				Evidence: &valueobject.SkillFileEvidence{Kind: "call", Call: "#exec-step-call", Tool: "exec"}},
		},
		Evidence: Citation{Kind: "quote", Quote: "convert markdown tables"},
		Reason:   "the build produced a working converter", Now: manageNow(),
	})
	if err != nil {
		t.Fatalf("manage: %v", err)
	}
	if res.Applied || !hasRule(res, "file-evidence") {
		t.Fatalf("result = %+v, want a file-evidence refusal", res)
	}
	found := false
	for _, v := range res.Violations {
		if strings.Contains(v.Message, `cites a "exec" call`) {
			found = true
		}
	}
	if !found {
		t.Fatalf("violations = %+v, want the source-tool message", res.Violations)
	}
}

// A builder room submits the skill it was built to make and nothing else:
// every action but create is refused before the catalog is read, with the
// builder rule's one message, while its own create still applies.
func TestManageBuilderMayOnlyCreate(t *testing.T) {
	w, _ := decideSetup()
	conv, msgs := builderRoom(t)
	deps, ctx := builderDepsFor(t, w, conv, msgs)
	for _, action := range []string{ManagePatch, ManageWriteFile, ManageRemoveFile, ManageMerge, ManageDelete} {
		res, err := Manage(ctx, deps, ManageInput{Action: action, Now: manageNow()})
		if err != nil {
			t.Fatalf("%s: manage: %v", action, err)
		}
		if res.Applied || len(res.Violations) != 1 || res.Violations[0].Rule != RuleOp ||
			res.Violations[0].Message != "a skill builder submits its own skill with create; it does not change or remove other skills" {
			t.Fatalf("%s: result = %+v, want the builder-only-create refusal", action, res)
		}
	}
	res, err := Manage(ctx, deps, ManageInput{
		Action: ManageCreate, Kind: "method", Name: "md-to-csv",
		Description: "Use when converting markdown tables to CSV",
		Body:        manageBody,
		Evidence:    Citation{Kind: "quote", Quote: "convert markdown tables"},
		Reason:      "the build produced a working converter", Now: manageNow(),
	})
	if err != nil {
		t.Fatalf("create: manage: %v", err)
	}
	if !res.Applied {
		t.Fatalf("create result = %+v, want applied", res)
	}
}
