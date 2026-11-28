package valueobject

import (
	"encoding/json"
	"strings"
	"testing"
)

// The pick list is ordered: storage and the wire carry the array in apply
// order, and marshaling keeps that order.
func TestConfigSelectionsDecodeArrayInOrder(t *testing.T) {
	var list ConfigSelections
	if err := json.Unmarshal([]byte(`[{"id":"model","value":"a"},{"id":"effort","value":"high"}]`), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0] != (ConfigSelection{ID: "model", Value: "a"}) || list[1] != (ConfigSelection{ID: "effort", Value: "high"}) {
		t.Fatalf("array form = %v", list)
	}
	out, _ := json.Marshal(list)
	if string(out) != `[{"id":"model","value":"a"},{"id":"effort","value":"high"}]` {
		t.Fatalf("marshal = %s", out)
	}
}

// The unordered {id: value} object is not a pick list. Decoding it must
// fail loudly rather than dropping the owner's picks into an empty list.
func TestConfigSelectionsRejectAnObject(t *testing.T) {
	var picks ConfigSelections
	err := json.Unmarshal([]byte(`{"zeta":"1","mode":"plan"}`), &picks)
	if err == nil {
		t.Fatal("object form decoded")
	}
	if !strings.Contains(err.Error(), "cannot unmarshal object") || !strings.Contains(err.Error(), "ConfigSelections") {
		t.Fatalf("object error is not clear: %v", err)
	}
	if len(picks) != 0 {
		t.Fatalf("object form left picks behind: %v", picks)
	}
}

// Null is the ordinary JSON empty value for an optional pick list, not the
// historical object form.
func TestConfigSelectionsDecodeNullAsNoPicks(t *testing.T) {
	picks := ConfigSelections{{ID: "mode", Value: "plan"}}
	if err := json.Unmarshal([]byte(`null`), &picks); err != nil {
		t.Fatal(err)
	}
	if picks != nil {
		t.Fatalf("null = %v, want no picks", picks)
	}
}
