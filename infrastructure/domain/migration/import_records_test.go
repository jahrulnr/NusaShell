package migration

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestSecretPayloadFailsClosedAndDoesNotFormatValue(t *testing.T) {
	payload := NewSecretPayload([]byte("canary-secret"))
	if raw, err := json.Marshal(payload); err == nil || raw != nil {
		t.Fatalf("secret marshal raw=%q err=%v, want failure", raw, err)
	}
	record := NamedSecret{Name: "TOKEN", Value: payload, HasValue: true}
	if raw, err := json.Marshal(record); err == nil {
		t.Fatalf("containing record marshaled secret: %s", raw)
	}
	for _, rendered := range []string{fmt.Sprint(payload), fmt.Sprintf("%v", payload), fmt.Sprintf("%#v", payload)} {
		if strings.Contains(rendered, "canary") || strings.Contains(rendered, "99") {
			t.Fatalf("secret payload formatted secret material: %q", rendered)
		}
	}
}

func TestDeterministicIDAndTargetPrefixes(t *testing.T) {
	first := DeterministicID("prj", []byte("projects|canonical"))
	second := DeterministicID("prj", []byte("projects|canonical"))
	if first != second {
		t.Fatalf("deterministic IDs differ: %q vs %q", first, second)
	}
	if !strings.HasPrefix(first, "prj_") || len(first) != len("prj_")+24 {
		t.Fatalf("deterministic ID shape = %q", first)
	}
	for kind, want := range map[string]string{
		"agent": "a", "mcp": "mcp", "project": "prj", "conversation": "c",
		"message": "m", "automation-run-message": "m", "upload": "u", "automation": "au",
		"automation-run": "ar", "approval-rule": "rule", "browser-login": "bl", "browser-recording": "rec",
	} {
		if got := TargetPrefix(kind); got != want {
			t.Fatalf("TargetPrefix(%q) = %q, want %q", kind, got, want)
		}
	}
	if got := TargetPrefix("setting"); got != "" {
		t.Fatalf("TargetPrefix(setting) = %q, want empty", got)
	}
}

func TestSurfaceInputValidateRequiresExactlyMatchingPayload(t *testing.T) {
	valid := SurfaceInput{Surface: SurfaceProjects, Payload: SurfacePayload{Projects: []ProjectRecord{}}}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid project payload rejected: %v", err)
	}
	for name, input := range map[string]SurfaceInput{
		"missing":  {Surface: SurfaceProjects},
		"wrong":    {Surface: SurfaceProjects, Payload: SurfacePayload{Agents: []AgentRecord{}}},
		"multiple": {Surface: SurfaceProjects, Payload: SurfacePayload{Projects: []ProjectRecord{}, Agents: []AgentRecord{}}},
	} {
		if err := input.Validate(); !errors.Is(err, ErrStateConflict) {
			t.Fatalf("%s payload error = %v, want state conflict", name, err)
		}
	}
}
