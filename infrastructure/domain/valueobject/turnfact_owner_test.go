package valueobject

import "testing"

// OwnerFacing is the room-role test a finished-turn listener reads: a
// sidekick or watch room is not one of the owner's own rooms; every other
// room is.
func TestTurnFactOwnerFacing(t *testing.T) {
	for _, tc := range []struct {
		name string
		fact TurnFact
		want bool
	}{
		{"ordinary room", TurnFact{}, true},
		{"sidekick room", TurnFact{SidekickOf: "c_lead"}, false},
		{"watch room", TurnFact{WatchOf: "c_resident"}, false},
		{"sidekick and watch", TurnFact{SidekickOf: "c_lead", WatchOf: "c_resident"}, false},
	} {
		if got := tc.fact.OwnerFacing(); got != tc.want {
			t.Errorf("%s: OwnerFacing() = %v, want %v", tc.name, got, tc.want)
		}
	}
}
