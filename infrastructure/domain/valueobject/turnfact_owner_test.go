package valueobject

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// OwnerFacing is the room-role test a finished-turn listener reads: a
// sidekick or watch room is not one of the owner's own rooms; every other
// room is, and a turn that ended before its room was read counts as the
// owner's so its failure is never hidden.
func TestTurnFactOwnerFacing(t *testing.T) {
	for _, tc := range []struct {
		name string
		fact TurnFact
		want bool
	}{
		{"ordinary room", TurnFact{}, true},
		{"sidekick room", TurnFact{Role: enum.RoomSidekick}, false},
		{"watch room", TurnFact{Role: enum.RoomWatch}, false},
		{"resident room", TurnFact{Role: enum.RoomResident}, true},
	} {
		if got := tc.fact.OwnerFacing(); got != tc.want {
			t.Errorf("%s: OwnerFacing() = %v, want %v", tc.name, got, tc.want)
		}
	}
}
