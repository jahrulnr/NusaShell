package skill

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// The nominate tool is the review pass's hand-off to the builder: its
// schema is agent-callable and never system-hydrated, a nil use case is
// refused at construction, and the tool is allowlist-only like
// skill_manage.
func TestSkillNominateSchemaAndConstruction(t *testing.T) {
	if _, err := NewSkillNominateTool(nil); err == nil {
		t.Fatal("a nil nominate function was accepted")
	}
	tool, err := NewSkillNominateTool(func(context.Context, string, string, ManageEvidence) (string, error) {
		return "c_room", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	schema := tool.Schema()
	if schema.Name() != "skill_nominate" {
		t.Fatalf("name = %q", schema.Name())
	}
	if !schema.CallableByAgent() {
		t.Fatal("skill_nominate must be agent-callable")
	}
	if schema.CallableBySystem() {
		t.Fatal("skill_nominate must never hydrate as system context")
	}
	if schema.ReadOnly() {
		t.Fatal("skill_nominate starts a build; it is not read-only")
	}
	if !dservice.AllowlistOnlyTool("skill_nominate") {
		t.Fatal("skill_nominate must be allowlist-only")
	}
}

// A well-formed call reaches the use case with topic, brief, and evidence
// mapped, and the answer names the builder room it started.
func TestSkillNominateExecuteMapsRequest(t *testing.T) {
	var gotTopic, gotBrief string
	var gotEvidence ManageEvidence
	tool, err := NewSkillNominateTool(func(_ context.Context, topic, brief string, ev ManageEvidence) (string, error) {
		gotTopic, gotBrief, gotEvidence = topic, brief, ev
		return "c_build9", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("c1", "skill_nominate", `{
		"topic":"convert markdown tables to CSV",
		"brief":"the owner converted three tables by hand",
		"evidence":{"kind":"call","call":"#12","tool":"read_file"}}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(t.Context(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotTopic != "convert markdown tables to CSV" || gotBrief != "the owner converted three tables by hand" {
		t.Fatalf("request = %q / %q", gotTopic, gotBrief)
	}
	if gotEvidence.Kind != "call" || gotEvidence.Call != "#12" || gotEvidence.Tool != "read_file" {
		t.Fatalf("evidence = %+v", gotEvidence)
	}
	if res.Text != "nominated: the skill build runs in room c_build9" {
		t.Fatalf("result = %q", res.Text)
	}
}

// A refusal — busy gate, spent cap, unproven evidence — surfaces as the
// tool's error carrying the use case's message, never as a fake success.
func TestSkillNominateExecuteSurfacesRefusal(t *testing.T) {
	tool, err := NewSkillNominateTool(func(context.Context, string, string, ManageEvidence) (string, error) {
		return "", errors.New("a skill build is already running in room c_busy")
	})
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("c1", "skill_nominate", `{"topic":"t","brief":"b","evidence":{"kind":"quote","quote":"q"}}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	_, err = tool.Execute(t.Context(), call, nil)
	if err == nil || !strings.Contains(err.Error(), "already running in room c_busy") {
		t.Fatalf("err = %v, want the refusal message", err)
	}
}
