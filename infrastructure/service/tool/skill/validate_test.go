package skill

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The validate tool is a read-only harness check: its schema declares
// ReadOnly, a nil use case is refused at construction, and every call lands
// on the injected ValidateFunc — the tool itself writes nothing.
func TestSkillValidateSchemaAndConstruction(t *testing.T) {
	if _, err := NewSkillValidateTool(nil); err == nil {
		t.Fatal("a nil validate function was accepted")
	}
	tool, err := NewSkillValidateTool(func(context.Context, string, string, string) (ValidateResponse, error) {
		return ValidateResponse{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	schema := tool.Schema()
	if schema.Name() != "skill_validate" {
		t.Fatalf("name = %q", schema.Name())
	}
	if !schema.ReadOnly() {
		t.Fatal("skill_validate must declare ReadOnly")
	}
	if schema.Permission() != enum.ToolPermissionAgent {
		t.Fatalf("permission = %v", schema.Permission())
	}
}

// A relative path resolves against the turn's workspace before the use case
// sees it; kind and genre pass through trimmed.
func TestSkillValidateResolvesRelativePath(t *testing.T) {
	var gotPath, gotKind, gotGenre string
	tool, err := NewSkillValidateTool(func(_ context.Context, path, kind, genre string) (ValidateResponse, error) {
		gotPath, gotKind, gotGenre = path, kind, genre
		return ValidateResponse{Name: "release-notes", Valid: true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := dservice.WithWorkspaceDir(t.Context(), "/work/room")
	call, err := entity.NewToolCall("c1", "skill_validate", `{"path":"skills/release-notes","kind":" tool ","genre":"manual"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(ctx, call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/work/room/skills/release-notes" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotKind != "tool" || gotGenre != "manual" {
		t.Fatalf("kind/genre = %q/%q", gotKind, gotGenre)
	}
	if !strings.HasPrefix(res.Text, "valid: release-notes") {
		t.Fatalf("result = %q", res.Text)
	}
}

// A relative path with no workspace bound is an input error, not a guess.
func TestSkillValidateRelativePathNeedsWorkspace(t *testing.T) {
	tool, err := NewSkillValidateTool(func(context.Context, string, string, string) (ValidateResponse, error) {
		return ValidateResponse{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("c1", "skill_validate", `{"path":"skills/release-notes"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(t.Context(), call, nil); err == nil {
		t.Fatal("a relative path with no workspace was accepted")
	}
}

// A confined turn — a builder room's — validates only inside its bound
// workspace: an absolute path outside it is refused before the use case
// runs, and a path inside still reaches it.
func TestSkillValidateConfinedToWorkspace(t *testing.T) {
	var gotPath string
	tool, err := NewSkillValidateTool(func(_ context.Context, path, _, _ string) (ValidateResponse, error) {
		gotPath = path
		return ValidateResponse{Name: "ok", Valid: true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	outside := filepath.Join(t.TempDir(), "elsewhere")
	rules := valueobject.AccessRules{
		Tools:   []valueobject.AccessCategory{valueobject.AccessReadWorkspace, valueobject.AccessWriteWorkspace},
		Folders: []string{workspace},
	}
	ctx := dservice.WithContactAccess(context.Background(), rules)
	ctx = dservice.WithWorkspaceDir(ctx, workspace)

	call, err := entity.NewToolCall("c1", "skill_validate", `{"path":"`+outside+`"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(ctx, call, nil); err == nil || !strings.Contains(err.Error(), "outside this room's workspace") {
		t.Fatalf("outside path err = %v, want the workspace refusal", err)
	}
	if gotPath != "" {
		t.Fatal("the use case ran for a refused path")
	}

	inside := filepath.Join(workspace, "my-skill")
	call, err = entity.NewToolCall("c2", "skill_validate", `{"path":"`+inside+`"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(ctx, call, nil); err != nil {
		t.Fatalf("inside path refused: %v", err)
	}
	if gotPath != inside {
		t.Fatalf("path = %q, want %q", gotPath, inside)
	}
}

// The render shows the verdict line, one line per violation, and the notes.
func TestSkillValidateRendersViolationsAndNotes(t *testing.T) {
	tool, err := NewSkillValidateTool(func(context.Context, string, string, string) (ValidateResponse, error) {
		return ValidateResponse{
			Name: "release-notes",
			Violations: []ManageViolation{
				{Rule: "description-trigger", Message: `the description names no trigger`},
				{Rule: "file-path", Message: "agents/openai.yaml: the path is outside references/, templates/, assets/, and scripts/"},
			},
			Notes: []string{"the name \"release-notes\" is held by global/release-notes"},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("c1", "skill_validate", `{"path":"/tmp/skill"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(t.Context(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"invalid: release-notes — 2 violations",
		"- [description-trigger] the description names no trigger",
		"- [file-path] agents/openai.yaml: the path is outside references/, templates/, assets/, and scripts/",
		"note: the name \"release-notes\" is held by global/release-notes",
	} {
		if !strings.Contains(res.Text, want) {
			t.Fatalf("result %q missing %q", res.Text, want)
		}
	}
}

// The citable block prints only when the use case filled it: entries list
// under their heading, an empty builder-room list says "none yet", and a
// nil list — outside a builder room — prints nothing.
func TestSkillValidateRendersCitable(t *testing.T) {
	tool, err := NewSkillValidateTool(func(context.Context, string, string, string) (ValidateResponse, error) {
		return ValidateResponse{
			Name:    "release-notes",
			Valid:   true,
			Citable: []string{"c1 exec: sh scripts/run.sh", "c2 web_fetch: https://example.com/spec"},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("v1", "skill_validate", `{"path":"/tmp/skill"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(t.Context(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"calls you can cite (id tool: what):",
		"- c1 exec: sh scripts/run.sh",
		"- c2 web_fetch: https://example.com/spec",
	} {
		if !strings.Contains(res.Text, want) {
			t.Fatalf("result %q missing %q", res.Text, want)
		}
	}

	tool, err = NewSkillValidateTool(func(context.Context, string, string, string) (ValidateResponse, error) {
		return ValidateResponse{Name: "release-notes", Valid: true, Citable: []string{}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err = tool.Execute(t.Context(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "calls you can cite: none yet") {
		t.Fatalf("empty builder list result %q", res.Text)
	}

	tool, err = NewSkillValidateTool(func(context.Context, string, string, string) (ValidateResponse, error) {
		return ValidateResponse{Name: "release-notes", Valid: true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err = tool.Execute(t.Context(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Text, "calls you can cite") {
		t.Fatalf("nil citable printed anyway: %q", res.Text)
	}
}
