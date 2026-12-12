package skill

import (
	"context"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// The manage tool is the review pass's only write surface: its schema is
// agent-callable and never system-hydrated, a nil use case is refused at
// construction, and every call lands on the injected ManageFunc — the
// tool itself writes nothing.
func TestSkillManageSchemaAndConstruction(t *testing.T) {
	if _, err := NewSkillManageTool(nil); err == nil {
		t.Fatal("a nil manage function was accepted")
	}
	tool, err := NewSkillManageTool(func(context.Context, ManageRequest) (ManageResponse, error) {
		return ManageResponse{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	schema := tool.Schema()
	if schema.Name() != "skill_manage" {
		t.Fatalf("name = %q", schema.Name())
	}
	if !schema.CallableByAgent() {
		t.Fatal("skill_manage must be agent-callable")
	}
	if schema.CallableBySystem() {
		t.Fatal("skill_manage must never hydrate as system context")
	}
	if !dservice.AllowlistOnlyTool("skill_manage") {
		t.Fatal("skill_manage must be allowlist-only")
	}
}

// A well-formed call reaches the use case with every field mapped, and an
// applied answer renders the change id the model can cite.
func TestSkillManageExecuteMapsRequestAndRendersApplied(t *testing.T) {
	var got ManageRequest
	tool, err := NewSkillManageTool(func(_ context.Context, in ManageRequest) (ManageResponse, error) {
		got = in
		return ManageResponse{Applied: true, ChangeID: "sprop_1", Digest: "abc123", Notes: []string{"heads up"}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("c1", "skill_manage", `{
		"action":"write_file","name":"release-notes","file_path":"references/api.md","file_content":"v1",
		"evidence":{"kind":"call","call":"#7","tool":"read_file"},"reason":"add the api notes"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(t.Context(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Action != "write_file" || got.Name != "release-notes" || got.FilePath != "references/api.md" || got.FileContent != "v1" {
		t.Fatalf("request = %+v", got)
	}
	if got.Evidence.Kind != "call" || got.Evidence.Call != "#7" || got.Evidence.Tool != "read_file" {
		t.Fatalf("evidence = %+v", got.Evidence)
	}
	if got.Reason != "add the api notes" {
		t.Fatalf("reason = %q", got.Reason)
	}
	for _, want := range []string{"applied", "sprop_1", "abc123", "heads up"} {
		if !strings.Contains(res.Text, want) {
			t.Fatalf("result %q missing %q", res.Text, want)
		}
	}
}

// The create-only fields — genre and each file's own evidence — parse
// through to the request the use case judges.
func TestSkillManageExecuteMapsGenreAndFileEvidence(t *testing.T) {
	var got ManageRequest
	tool, err := NewSkillManageTool(func(_ context.Context, in ManageRequest) (ManageResponse, error) {
		got = in
		return ManageResponse{Applied: true, ChangeID: "sprop_2"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("c1", "skill_manage", `{
		"action":"create","name":"release-digest","kind":"method","genre":"manual",
		"description":"Use when writing the weekly release digest","body":"## Coverage\nx",
		"files":[{"path":"references/layout.md","content":"# Layout","evidence":{"kind":"quote","quote":"group it like the last notes"}}],
		"evidence":{"kind":"quote","quote":"add a deploy checklist"},"reason":"the owner asked"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(t.Context(), call, nil); err != nil {
		t.Fatal(err)
	}
	if got.Genre != "manual" {
		t.Fatalf("genre = %q", got.Genre)
	}
	if len(got.Files) != 1 || got.Files[0].Path != "references/layout.md" {
		t.Fatalf("files = %+v", got.Files)
	}
	ev := got.Files[0].Evidence
	if ev == nil || ev.Kind != "quote" || ev.Quote != "group it like the last notes" {
		t.Fatalf("file evidence = %+v", ev)
	}
}

// A refusal is a result the model reads and fixes — violations named by
// rule — never a tool error.
func TestSkillManageExecuteRendersViolations(t *testing.T) {
	tool, err := NewSkillManageTool(func(context.Context, ManageRequest) (ManageResponse, error) {
		return ManageResponse{Violations: []ManageViolation{
			{Rule: "read-before-write", Message: "read the file first"},
			{Rule: "evidence-cited", Message: "the quote is not in the room"},
		}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	call, _ := entity.NewToolCall("c1", "skill_manage", `{"action":"patch","name":"x","evidence":{"kind":"quote","quote":"a b c"}}`, enum.TooltypeOrigin)
	res, err := tool.Execute(t.Context(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"refused", "read-before-write", "read the file first", "evidence-cited"} {
		if !strings.Contains(res.Text, want) {
			t.Fatalf("result %q missing %q", res.Text, want)
		}
	}
}

// Malformed input is a tool error, not a silent pass: bad JSON, a missing
// action, and a blank one all fail before the use case is consulted.
func TestSkillManageExecuteRejectsBadInput(t *testing.T) {
	called := false
	tool, err := NewSkillManageTool(func(context.Context, ManageRequest) (ManageResponse, error) {
		called = true
		return ManageResponse{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{`, `{"name":"x"}`, `{"action":" ","name":"x"}`} {
		call, _ := entity.NewToolCall("c1", "skill_manage", raw, enum.TooltypeOrigin)
		if _, err := tool.Execute(t.Context(), call, nil); err == nil {
			t.Errorf("input %s was accepted", raw)
		}
	}
	if called {
		t.Fatal("the use case ran on malformed input")
	}
	// A call missing name or evidence is well-formed enough to reach the
	// use case, which answers with named violations — the model reads
	// and fixes them, so it is a result, not a tool error.
	call, _ := entity.NewToolCall("c2", "skill_manage", `{"action":"create"}`, enum.TooltypeOrigin)
	if _, err := tool.Execute(t.Context(), call, nil); err != nil || !called {
		t.Fatalf("a thin call = %v (reached use case: %v), want a rendered refusal", err, called)
	}
}

// A use-case error propagates as a tool error — the turn records it like
// any executor failure.
func TestSkillManageExecutePropagatesUseCaseError(t *testing.T) {
	tool, err := NewSkillManageTool(func(context.Context, ManageRequest) (ManageResponse, error) {
		return ManageResponse{}, context.Canceled
	})
	if err != nil {
		t.Fatal(err)
	}
	call, _ := entity.NewToolCall("c1", "skill_manage", `{"action":"create","name":"x","evidence":{"kind":"quote","quote":"a b c"}}`, enum.TooltypeOrigin)
	if _, err := tool.Execute(t.Context(), call, nil); err != context.Canceled {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// A merge call carries its sources and its read citation through to the use
// case: the survivor's name, the skills it absorbs with their digests, and
// the evidence kind the validator proves against the pass's read log.
func TestSkillManageExecuteMapsMergeSourcesAndReadEvidence(t *testing.T) {
	var got ManageRequest
	tool, err := NewSkillManageTool(func(_ context.Context, in ManageRequest) (ManageResponse, error) {
		got = in
		return ManageResponse{Applied: true, ChangeID: "sprop_3", Digest: "def456"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("c1", "skill_manage", `{
		"action":"merge","name":"release-notes","description":"Use when writing release notes",
		"body":"## Steps\n1. read the log\n2. group by area",
		"files":[{"path":"references/layout.md","content":"# Layout","evidence":{"kind":"quote","quote":"group it like the last notes"}}],
		"sources":[{"name":"release-digest","digest":"abc123"}],
		"evidence":{"kind":"read","skill":"release-notes","digest":"abc123"},"reason":"same class as a live skill"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(t.Context(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Action != "merge" || got.Name != "release-notes" {
		t.Fatalf("request = %+v", got)
	}
	if len(got.Sources) != 1 || got.Sources[0].Name != "release-digest" || got.Sources[0].Digest != "abc123" {
		t.Fatalf("sources = %+v", got.Sources)
	}
	if got.Evidence.Kind != "read" || got.Evidence.Skill != "release-notes" || got.Evidence.Digest != "abc123" {
		t.Fatalf("evidence = %+v", got.Evidence)
	}
	if !strings.Contains(res.Text, "sprop_3") {
		t.Fatalf("result %q missing the change id", res.Text)
	}
}
