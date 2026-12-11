package valueobject

import "testing"

func TestAutomationGateWhen(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want AutomationGateWhen
	}{
		{"", GateAlways},
		{"always", GateAlways},
		{"  always  ", GateAlways},
		{"changed", GateChanged},
		{" changed ", GateChanged},
	} {
		g, err := NewAutomationGate(tc.in)
		if err != nil || g.When() != tc.want {
			t.Fatalf("NewAutomationGate(%q) = %v, %v — want %q", tc.in, g.When(), err, tc.want)
		}
	}
	for _, bad := range []string{"sometimes", "on-change", "true"} {
		if _, err := NewAutomationGate(bad); err == nil {
			t.Fatalf("NewAutomationGate(%q) must refuse", bad)
		}
	}
	var zero AutomationGate
	if zero.When() != GateAlways {
		t.Fatal("an unhydrated gate must read as always")
	}
}

func TestAutomationOutcomeHashNormalizes(t *testing.T) {
	same := AutomationOutcomeHash("the report\n\n  is   steady\n")
	if got := AutomationOutcomeHash("the report is steady"); got != same {
		t.Fatal("whitespace differences must not change the fingerprint")
	}
	if got := AutomationOutcomeHash("the report is fresh"); got == same {
		t.Fatal("different replies must fingerprint differently")
	}
	if AutomationOutcomeHash("") == same {
		t.Fatal("an empty reply must not collide with a real one")
	}
}
