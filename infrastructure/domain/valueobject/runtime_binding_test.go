package valueobject

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestRuntimeBindingRefusesEmptyPartialAndMixed(t *testing.T) {
	if _, err := NewAgentBinding("", "opus"); err == nil {
		t.Fatal("an agent binding with no agent id was built")
	}
	if _, err := NewAgentBinding("  ", ""); err == nil {
		t.Fatal("a blank agent id was built")
	}
	if _, err := NewHarnessBinding("", "m1"); err == nil {
		t.Fatal("a provider binding with no provider was built")
	}
	if _, err := NewHarnessBinding("gw1", ""); err == nil {
		t.Fatal("a provider binding with no model was built")
	}
	if _, err := NewHarnessBinding("", ""); err == nil {
		t.Fatal("an empty provider binding was built")
	}
	agent, err := NewAgentBinding("claude", "")
	if err != nil {
		t.Fatal(err)
	}
	if agent.Kind().String() != "agent" || agent.AgentID() != "claude" || agent.ProviderID() != "" || agent.ModelID() != "" {
		t.Fatalf("agent binding = %+v", agent)
	}
	if agent.AgentModel() != "" {
		t.Fatal("the agent's model is optional")
	}
	withModel, err := NewAgentBinding("claude", "opus")
	if err != nil || withModel.AgentModel() != "opus" || withModel.ModelID() != "" {
		t.Fatalf("agent model = %+v, %v", withModel, err)
	}
	harness, err := NewHarnessBinding("gw1", "m1")
	if err != nil {
		t.Fatal(err)
	}
	if !harness.Kind().UsesProviderRoute() || harness.ProviderID() != "gw1" || harness.ModelID() != "m1" || harness.AgentID() != "" {
		t.Fatalf("harness binding = %+v", harness)
	}
	var zero RuntimeBinding
	if !zero.IsZero() || zero.Kind().UsesProviderRoute() || zero.Kind().MirrorsAgentCommands() {
		t.Fatal("the zero binding must be absence, not a kind")
	}
}

func TestStudioBinding(t *testing.T) {
	b, err := NewStudioBinding("gw1", "image-1", enum.ModelTypeImage)
	if err != nil {
		t.Fatal(err)
	}
	if b.Kind() != enum.RuntimeStudio || b.ProviderID() != "gw1" || b.ModelID() != "image-1" || b.Studio() != enum.ModelTypeImage || b.AgentID() != "" {
		t.Fatalf("studio binding = %+v", b)
	}
	for _, kind := range []enum.ModelType{enum.ModelTypeVideo, enum.ModelTypeSpeech, enum.ModelTypeMusic} {
		b, err := NewStudioBinding("gw1", "m-1", kind)
		if err != nil || b.Studio() != kind {
			t.Fatalf("NewStudioBinding kind %s = %+v, %v", kind, b, err)
		}
	}
	for _, tc := range []struct {
		provider, model string
		kind            enum.ModelType
	}{
		{"", "image-1", enum.ModelTypeImage},
		{"gw1", "", enum.ModelTypeImage},
		{"gw1", "image-1", ""},
		{"gw1", "image-1", enum.ModelTypeText},
		{"gw1", "image-1", enum.ModelTypeTranscription},
	} {
		if _, err := NewStudioBinding(tc.provider, tc.model, tc.kind); err == nil {
			t.Errorf("NewStudioBinding(%q, %q, %q) succeeded, want refusal", tc.provider, tc.model, tc.kind)
		}
	}
}
