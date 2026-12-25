package agent

import (
	"encoding/json"
	"testing"
)

func quotaMeta(entries string) json.RawMessage {
	return json.RawMessage(`{"quota":{"model_usage":` + entries + `}}`)
}

func TestServedModelSingleEntryStripsVariant(t *testing.T) {
	meta := quotaMeta(`[{"model":"claude-opus-5-6[1m]","token_count":{"totalTokens":1234}}]`)
	if got := servedModel(meta, "opus"); got != "claude-opus-5-6" {
		t.Fatalf("servedModel = %q, want claude-opus-5-6", got)
	}
}

// Several entries: the asked pick keeps only the entries it names — an
// exact id or one of its "-"-separated parts — then the one that spent the
// most tokens wins.
func TestServedModelSeveralEntriesPickedMatchWins(t *testing.T) {
	meta := quotaMeta(`[
		{"model":"claude-opus-5-6","token_count":{"totalTokens":100}},
		{"model":"claude-haiku-5-5","token_count":{"totalTokens":5000}}
	]`)
	if got := servedModel(meta, "opus"); got != "claude-opus-5-6" {
		t.Fatalf("servedModel = %q, want claude-opus-5-6", got)
	}
}

// With no usable pick — none, or "default" — every entry competes and the
// largest token count wins.
func TestServedModelSeveralEntriesNoPickUsesTokens(t *testing.T) {
	meta := quotaMeta(`[
		{"model":"claude-opus-5-6","token_count":{"totalTokens":100}},
		{"model":"claude-haiku-5-5","token_count":{"totalTokens":5000}}
	]`)
	for _, asked := range []string{"", "default"} {
		if got := servedModel(meta, asked); got != "claude-haiku-5-5" {
			t.Fatalf("servedModel(%q) = %q, want claude-haiku-5-5", asked, got)
		}
	}
}

// A pick that names no entry falls back to every entry, and entries with
// an empty model never count.
func TestServedModelUnreadableMeta(t *testing.T) {
	for name, meta := range map[string]json.RawMessage{
		"absent":        nil,
		"empty":         {},
		"no quota":      json.RawMessage(`{"other":{}}`),
		"empty usage":   quotaMeta(`[]`),
		"blank models":  quotaMeta(`[{"model":"","token_count":{"totalTokens":9}}]`),
		"invalid json":  json.RawMessage(`{not json`),
		"not an object": json.RawMessage(`[1,2]`),
	} {
		if got := servedModel(meta, "opus"); got != "" {
			t.Fatalf("%s: servedModel = %q, want empty", name, got)
		}
	}
}
