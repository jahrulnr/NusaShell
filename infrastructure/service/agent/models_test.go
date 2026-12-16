package agent

import (
	"encoding/json"
	"reflect"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A set_config_option response names what the write changed. Folding it into the
// session's catalog must keep the options it does not mention — treating it as
// the offered list narrows the picker to whatever the agent echoed.
func TestMergeConfigOptionsKeepsWhatTheResponseOmits(t *testing.T) {
	stored := json.RawMessage(`[
		{"id":"model","type":"select","currentValue":"fake-fast","options":[{"value":"fake-fast"},{"value":"fake-smart"}]},
		{"id":"mode","type":"select","currentValue":"ask","options":[{"value":"ask"},{"value":"accept-edits"}]},
		{"id":"effort","type":"select","currentValue":"high","options":[{"value":"low"},{"value":"high"}]}
	]`)
	// The agent answered with the entry it changed and nothing else.
	update := json.RawMessage(`[{"id":"mode","type":"select","currentValue":"accept-edits","options":[{"value":"ask"},{"value":"accept-edits"}]}]`)

	merged := absorbConfigResponse(stored, update)
	for _, id := range []string{"model", "mode", "effort"} {
		if !json.Valid(merged) || !containsOption(t, merged, id) {
			t.Fatalf("option %q vanished from the catalog: %s", id, merged)
		}
	}
	if got := currentOf(t, merged, "mode"); got != "accept-edits" {
		t.Fatalf("mode = %q, want the value the write set", got)
	}
	if got := currentOf(t, merged, "effort"); got != "high" {
		t.Fatalf("effort = %q, want it untouched", got)
	}
}

// An entry that carries only an id says nothing: it must not erase the option
// the session already knows (the "Select Value" entry an agent's blank echo left
// behind).
func TestMergeConfigOptionsIgnoresABareId(t *testing.T) {
	stored := json.RawMessage(`[{"id":"speed","type":"select","currentValue":"normal","options":[{"value":"normal"},{"value":"fast"}]}]`)
	update := json.RawMessage(`[{"id":"speed","currentValue":null}]`)
	merged := absorbConfigResponse(stored, update)
	if got := currentOf(t, merged, "speed"); got != "normal" {
		t.Fatalf("speed = %q after a bare echo, want its stored value", got)
	}
	if !containsOption(t, merged, "speed") || !hasChoices(t, merged, "speed") {
		t.Fatalf("a bare echo erased the option's choices: %s", merged)
	}
}

// A model switch answers with the model entry alone when the agent works that
// way; the options it does not mention stay offered.
func TestModelSwitchKeepsTheCatalogAPartialResponseOmits(t *testing.T) {
	t.Setenv("FAKE_ACP_PARTIAL_CONFIG", "1")
	rt, in := setup(t, "hello")
	ctx := t.Context()
	liveMode(t, ctx, rt, in) // open the session
	before, _, _, err := rt.Options(ctx, in.Agent, in.Conversation.ID())
	if err != nil {
		t.Fatal(err)
	}
	in.Model = "fake-smart"
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	after, _, _, err := rt.Options(ctx, in.Agent, in.Conversation.ID())
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, o := range after {
		seen[o.ID] = true
	}
	for _, o := range before {
		if !seen[o.ID] {
			t.Fatalf("option %q vanished after a model switch: before=%+v after=%+v", o.ID, before, after)
		}
	}
}

// T1 (#285 design B): a Cursor-shaped advertised list whose agent declares
// no bracket keys — every bracketed id stays whole and becomes a member of
// its base's group row. "default[]" has no usable bracket and stays a plain
// row; "claude-opus-5-5-max-fast" carries no bracket and is not grouped.
func TestCatalogModelRowsGroupUndeclaredBracketIDs(t *testing.T) {
	advertised := []advertisedModel{
		{id: "default[]", name: "Default"},
		{id: "claude-opus-5-5[context=300k,effort=medium,fast=false]", name: "Opus Medium"},
		{id: "claude-opus-5-5[context=300k,effort=max,fast=true]", name: "Opus Max"},
		{id: "claude-opus-5-5-max-fast", name: "Opus Max Fast"},
		{id: "gpt-6.2-sol[high]", name: "Sol High"},
	}
	current := "claude-opus-5-5[context=300k,effort=medium,fast=false]"

	models, gotCurrent := catalogModelRows(advertised, current, map[string]bool{})

	want := []dservice.AgentModel{
		{ID: "default[]", Name: "default[]"},
		{ID: "claude-opus-5-5", Name: "claude-opus-5-5", Current: true, Members: []dservice.AgentModelMember{
			{ID: "claude-opus-5-5[context=300k,effort=medium,fast=false]", Options: valueobject.ConfigSelections{
				{ID: "context", Value: "300k"}, {ID: "effort", Value: "medium"}, {ID: "fast", Value: "false"}}},
			{ID: "claude-opus-5-5[context=300k,effort=max,fast=true]", Options: valueobject.ConfigSelections{
				{ID: "context", Value: "300k"}, {ID: "effort", Value: "max"}, {ID: "fast", Value: "true"}}},
		}},
		{ID: "claude-opus-5-5-max-fast", Name: "Opus Max Fast"},
		{ID: "gpt-6.2-sol", Name: "gpt-6.2-sol", Members: []dservice.AgentModelMember{
			{ID: "gpt-6.2-sol[high]", Options: valueobject.ConfigSelections{
				{ID: "reasoning_effort", Value: "high"}}},
		}},
	}
	if gotCurrent != "claude-opus-5-5" {
		t.Fatalf("current group key = %q, want claude-opus-5-5", gotCurrent)
	}
	if !reflect.DeepEqual(models, want) {
		t.Fatalf("models = %+v, want %+v", models, want)
	}
}

// T2 (#285 design B): the same advertised list with every bracket key
// declared — the ids split to their base rows exactly as before, with no
// Members and the picks not stored on the row.
func TestCatalogModelRowsSplitDeclaredBracketIDs(t *testing.T) {
	advertised := []advertisedModel{
		{id: "default[]", name: "Default"},
		{id: "claude-opus-5-5[context=300k,effort=medium,fast=false]", name: "Opus Medium"},
		{id: "claude-opus-5-5[context=300k,effort=max,fast=true]", name: "Opus Max"},
		{id: "claude-opus-5-5-max-fast", name: "Opus Max Fast"},
		{id: "gpt-6.2-sol[high]", name: "Sol High"},
	}
	current := "claude-opus-5-5[context=300k,effort=medium,fast=false]"
	declared := map[string]bool{"context": true, "effort": true, "fast": true, "reasoning_effort": true}

	models, gotCurrent := catalogModelRows(advertised, current, declared)

	want := []dservice.AgentModel{
		{ID: "default[]", Name: "default[]"},
		{ID: "claude-opus-5-5", Name: "claude-opus-5-5", Current: true},
		{ID: "claude-opus-5-5-max-fast", Name: "Opus Max Fast"},
		{ID: "gpt-6.2-sol", Name: "gpt-6.2-sol"},
	}
	if gotCurrent != "claude-opus-5-5" {
		t.Fatalf("current group key = %q, want claude-opus-5-5", gotCurrent)
	}
	if !reflect.DeepEqual(models, want) {
		t.Fatalf("models = %+v, want %+v", models, want)
	}
}

// T3 (#285 design B, documented consequence): through the config-option
// path, "opus[1m]"'s bare token is reasoning_effort — not the declared
// "effort" — so it stays whole as a member of group "opus". The group wins
// over the plain "opus" row of the same key: its Members are set and the
// row takes the base name, not the advertised "Opus".
func TestModelOptionGroupsUndeclaredBracketIDs(t *testing.T) {
	raw := json.RawMessage(`[
		{"id":"model","category":"model","type":"select","currentValue":"opus[1m]","options":[
			{"value":"opus","name":"Opus"},
			{"value":"sonnet","name":"Sonnet"},
			{"value":"opus[1m]","name":"Opus 1M"}
		]},
		{"id":"effort","category":"thought_level","type":"select","currentValue":"high","options":[
			{"value":"low","name":"Low"},{"value":"high","name":"High"}
		]}
	]`)

	id, current, models := modelOption(raw)

	if id != "model" {
		t.Fatalf("model option id = %q, want model", id)
	}
	if current != "opus" {
		t.Fatalf("current = %q, want the opus group key", current)
	}
	want := []dservice.AgentModel{
		{ID: "opus", Name: "opus", Current: true, Members: []dservice.AgentModelMember{
			{ID: "opus[1m]", Options: valueobject.ConfigSelections{
				{ID: "reasoning_effort", Value: "1m"}}},
		}},
		{ID: "sonnet", Name: "Sonnet"},
	}
	if !reflect.DeepEqual(models, want) {
		t.Fatalf("models = %+v, want %+v", models, want)
	}
}

func containsOption(t *testing.T, raw json.RawMessage, id string) bool {
	t.Helper()
	for _, o := range decodeOptions(t, raw) {
		if o["id"] == id {
			return true
		}
	}
	return false
}

func currentOf(t *testing.T, raw json.RawMessage, id string) string {
	t.Helper()
	for _, o := range decodeOptions(t, raw) {
		if o["id"] == id {
			value, _ := o["currentValue"].(string)
			return value
		}
	}
	return ""
}

func hasChoices(t *testing.T, raw json.RawMessage, id string) bool {
	t.Helper()
	for _, o := range decodeOptions(t, raw) {
		if o["id"] == id {
			choices, _ := o["options"].([]any)
			return len(choices) > 0
		}
	}
	return false
}

func decodeOptions(t *testing.T, raw json.RawMessage) []map[string]any {
	t.Helper()
	var list []map[string]any
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatalf("catalog is not JSON: %v (%s)", err, raw)
	}
	return list
}

// An agent that answers a write with only the changed entry must not shrink the
// picker: every option the session offered stays on the list.
func TestSetOptionKeepsTheCatalogAPartialResponseOmits(t *testing.T) {
	t.Setenv("FAKE_ACP_PARTIAL_CONFIG", "1")
	rt, in := setup(t, "hello")
	ctx := t.Context()
	mode := liveMode(t, ctx, rt, in)
	before, _, _, err := rt.Options(ctx, in.Agent, in.Conversation.ID())
	if err != nil {
		t.Fatal(err)
	}
	next := ""
	for _, c := range mode.Choices {
		if c.Value != mode.Current {
			next = c.Value
			break
		}
	}
	if err := rt.SetOption(ctx, in.Conversation.ID(), mode.ID, next); err != nil {
		t.Fatal(err)
	}
	after, _, _, err := rt.Options(ctx, in.Agent, in.Conversation.ID())
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("a partial response shrank the catalog: %d options before, %d after\nbefore=%+v\nafter=%+v", len(before), len(after), before, after)
	}
	// Every option the session offered before the write is still offered.
	seen := map[string]bool{}
	for _, o := range after {
		seen[o.ID] = true
	}
	for _, o := range before {
		if !seen[o.ID] {
			t.Fatalf("option %q vanished after a partial response: before=%+v after=%+v", o.ID, before, after)
		}
	}
}

// TestCatalogModelRowsMemberOptionsOmitDeclaredKeys pins the mixed case: a
// member id whose bracket holds a declared key and an undeclared key is a
// member, and only its undeclared keys are its controls. The declared key is
// the agent's own option, so the member does not carry it again.
func TestCatalogModelRowsMemberOptionsOmitDeclaredKeys(t *testing.T) {
	advertised := []advertisedModel{
		{id: "foo[context=1,effort=high]", name: "Foo High"},
	}
	models, _ := catalogModelRows(advertised, "", map[string]bool{"context": true})
	if len(models) != 1 || models[0].ID != "foo" || len(models[0].Members) != 1 {
		t.Fatalf("want one group foo with one member, got %+v", models)
	}
	got := models[0].Members[0].Options
	if len(got) != 1 || got[0].ID != "effort" || got[0].Value != "high" {
		t.Fatalf("member options = %+v, want only effort=high (context is declared)", got)
	}
}
