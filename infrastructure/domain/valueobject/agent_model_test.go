package valueobject

import "testing"

func TestParseAgentModelIDSplitsCompositeWireForm(t *testing.T) {
	base, picks := ParseAgentModelID("gpt-6-luna[context=256k,reasoning_effort=high,fast=true]")
	if base != "gpt-6-luna" || len(picks) != 3 {
		t.Fatalf("base/picks = %q %#v", base, picks)
	}
	if picks[0].ID != "context" || picks[0].Value != "256k" || picks[1].ID != "reasoning_effort" || picks[1].Value != "high" || picks[2].ID != "fast" || picks[2].Value != "true" {
		t.Fatalf("picks = %#v", picks)
	}
	base, picks = ParseAgentModelID("gpt-6-luna[max]")
	if base != "gpt-6-luna" || len(picks) != 1 || picks[0].ID != "reasoning_effort" || picks[0].Value != "max" {
		t.Fatalf("bare effort = %q %#v", base, picks)
	}
	base, picks = ParseAgentModelID("gpt-6-luna")
	if base != "gpt-6-luna" || len(picks) != 0 {
		t.Fatalf("plain = %q %#v", base, picks)
	}
}
