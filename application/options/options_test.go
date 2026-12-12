package appoptions

import (
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestValidateAgentUsesOfferedTypesAndKeepsFreeValuesOpen(t *testing.T) {
	offered := []dservice.AgentOption{
		{ID: "mode", Name: "Mode", Type: "select", Choices: []dservice.OptionChoice{{Value: "plan"}, {Value: "build"}}},
		{ID: "fast", Name: "Fast", Type: "boolean"},
		{ID: "note", Name: "Note", Type: "text"},
	}
	report := ValidateAgent(offered, valueobject.ConfigSelections{
		{ID: "mode", Value: "plan"},
		{ID: "fast", Value: "false"},
		{ID: "note", Value: "anything the agent understands"},
	})
	if report.Applied != 3 || len(report.Issues) != 0 {
		t.Fatalf("valid picks: applied=%d issues=%+v", report.Applied, report.Issues)
	}
	if len(report.Options) != 3 || report.Options[0].ID != "mode" || report.Options[0].Type != "select" ||
		len(report.Options[0].Choices) != 2 || report.Options[0].Choices[0] != "plan" {
		t.Fatalf("normalized options = %+v", report.Options)
	}

	report = ValidateAgent(offered, valueobject.ConfigSelections{
		{ID: "mode", Value: "weird"},
		{ID: "fast", Value: "maybe"},
		{ID: "theme", Value: "dark"},
	})
	if report.Applied != 0 || len(report.Issues) != 3 {
		t.Fatalf("invalid picks: applied=%d issues=%+v", report.Applied, report.Issues)
	}
	want := []Issue{
		{ID: "mode", Value: "weird", Kind: IssueInvalid, Detail: "must be one of plan, build", Blocking: true},
		{ID: "fast", Value: "maybe", Kind: IssueInvalid, Detail: "must be true or false", Blocking: true},
		{ID: "theme", Value: "dark", Kind: IssueUndeclared, Detail: "is not declared"},
	}
	for i := range want {
		if report.Issues[i] != want[i] {
			t.Fatalf("issue %d = %+v, want %+v", i, report.Issues[i], want[i])
		}
	}
}

func TestValidateAgentIgnoresDeferredEntries(t *testing.T) {
	report := ValidateAgent([]dservice.AgentOption{{ID: "effort", Type: "select", Deferred: "high"}}, valueobject.ConfigSelections{{ID: "effort", Value: "high"}})
	if len(report.Options) != 0 || len(report.Issues) != 1 || report.Issues[0].Kind != IssueUndeclared {
		t.Fatalf("deferred entry was treated as a declaration: %+v", report)
	}
}

func TestValidateMediaUsesDescriptorKinds(t *testing.T) {
	min, max := 1.0, 3.0
	descs := []valueobject.MediaOptionDescriptor{
		{Key: "aspect_ratio", Kind: valueobject.MediaOptionEnum, Values: []string{"1:1", "16:9"}},
		{Key: "size", Kind: valueobject.MediaOptionEnum, Values: []string{"1K", "2K"}},
		{Key: "duration", Kind: valueobject.MediaOptionInteger, Min: &min, Max: &max},
		{Key: "hdr", Kind: valueobject.MediaOptionBoolean},
	}
	report := ValidateMedia(descs, nil, map[string]any{
		"aspect_ratio": "16:9",
		"size":         "2K",
		"duration":     float64(2),
		"hdr":          true,
	})
	if report.Applied != 4 || len(report.Issues) != 0 {
		t.Fatalf("valid media options: applied=%d issues=%+v", report.Applied, report.Issues)
	}
	if len(report.Options) != 4 || report.Options[0].ID != "aspect_ratio" || report.Options[0].Type != "enum" {
		t.Fatalf("normalized media options = %+v", report.Options)
	}

	report = ValidateMedia(descs, nil, map[string]any{
		"aspect_ratio": "9:9",
		"duration":     float64(4),
		"unknown":      "x",
	})
	if report.Applied != 0 || len(report.Issues) != 3 {
		t.Fatalf("invalid media options: applied=%d issues=%+v", report.Applied, report.Issues)
	}
	byID := map[string]Issue{}
	for _, issue := range report.Issues {
		byID[issue.ID] = issue
	}
	if byID["aspect_ratio"].Detail != "must be one of 1:1, 16:9" {
		t.Fatalf("aspect issue = %+v", byID["aspect_ratio"])
	}
	if byID["duration"].Kind != IssueInvalid || byID["duration"].Detail == "" {
		t.Fatalf("duration issue = %+v", byID["duration"])
	}
	if byID["unknown"].Kind != IssueUndeclared {
		t.Fatalf("unknown issue = %+v", byID["unknown"])
	}
}

func TestValidateMediaUsesUnavailableReason(t *testing.T) {
	report := ValidateMedia(nil, []valueobject.UnavailableMediaOption{{Key: "quality", Reason: "the endpoint cannot pin this option"}}, map[string]any{"quality": "high"})
	if len(report.Issues) != 1 || report.Issues[0].Detail != "the endpoint cannot pin this option" || !report.Issues[0].Blocking {
		t.Fatalf("unavailable media option issue = %+v", report.Issues)
	}
}
