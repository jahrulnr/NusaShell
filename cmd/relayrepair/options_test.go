package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A legacy object becomes the tool's deterministic list: id order, then
// the same picks. A sibling field is not rewritten.
func TestRewriteAgentOptionsLegacyObjectBecomesTheDecodedList(t *testing.T) {
	raw := []byte("{\"title\":\"Room\",\"agentOptions\":{\"mode\":\"bypass\",\"effort\":\"high\"}}\n")
	next, class, err := rewriteAgentOptions(raw)
	if err != nil {
		t.Fatal(err)
	}
	if class != optionsLegacy {
		t.Fatalf("class = %v, want legacy", class)
	}
	if !bytes.HasSuffix(next, []byte("\n")) {
		t.Fatal("trailing newline was dropped")
	}
	want := valueobject.ConfigSelections{{ID: "effort", Value: "high"}, {ID: "mode", Value: "bypass"}}
	wantBytes, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(next, &doc); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.TrimSpace(doc["agentOptions"]), wantBytes) {
		t.Fatalf("agentOptions = %s, want %s", doc["agentOptions"], wantBytes)
	}
	if string(doc["title"]) != `"Room"` {
		t.Fatalf("title = %s", doc["title"])
	}
	var again valueobject.ConfigSelections
	if err := json.Unmarshal(doc["agentOptions"], &again); err != nil {
		t.Fatal(err)
	}
	if again[0].ID != "effort" || again[1].ID != "mode" || again[1].Value != "bypass" {
		t.Fatalf("order = %+v, want effort then mode", []valueobject.ConfigSelection(again))
	}
}

func TestRewriteAgentOptionsLeavesAnArrayAndAnUnreadableObject(t *testing.T) {
	array := []byte(`{"agentOptions":[{"id":"mode","value":"bypass"}]}`)
	next, class, err := rewriteAgentOptions(array)
	if err != nil || next != nil || class != optionsArray {
		t.Fatalf("array: next=%s class=%v err=%v", next, class, err)
	}
	bad := []byte(`{"agentOptions":{"mode":1}}`)
	next, class, err = rewriteAgentOptions(bad)
	if err != nil || next != nil || class != optionsUnreadable {
		t.Fatalf("unreadable: next=%s class=%v err=%v", next, class, err)
	}
	missing := []byte(`{"title":"Room"}`)
	next, class, err = rewriteAgentOptions(missing)
	if err != nil || next != nil || class != optionsNone {
		t.Fatalf("missing: next=%s class=%v err=%v", next, class, err)
	}
}
