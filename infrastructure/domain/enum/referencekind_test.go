package enum

import "testing"

// memory and automation joined the selectable kinds; the parse stays
// exact — a capitalized "Memory" is not a kind.
func TestParseReferenceKindMemoryAutomation(t *testing.T) {
	for _, v := range []ReferenceKind{ReferenceMemory, ReferenceAutomation} {
		if got, ok := ParseReferenceKind(v.String()); !ok || got != v {
			t.Fatalf("ParseReferenceKind(%q) = %q, %v", v, got, ok)
		}
	}
	if _, ok := ParseReferenceKind("Memory"); ok {
		t.Fatal(`ParseReferenceKind accepted "Memory"`)
	}
}
