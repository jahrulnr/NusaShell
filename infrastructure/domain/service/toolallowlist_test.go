package service

import (
	"slices"
	"testing"
)

// skill_nominate is the review pass's hand-off to the builder: it exists
// only inside a bound allowlist, the review room's list carries it, and
// the builder's does not — a builder never nominates another build.
func TestSkillNominateAllowlistPlacement(t *testing.T) {
	if !AllowlistOnlyTool("skill_nominate") {
		t.Fatal("skill_nominate must be allowlist-only")
	}
	if !slices.Contains(ReviewRoomTools, "skill_nominate") {
		t.Fatalf("ReviewRoomTools = %v, want skill_nominate", ReviewRoomTools)
	}
	if slices.Contains(BuilderRoomTools, "skill_nominate") {
		t.Fatalf("BuilderRoomTools = %v, must not carry skill_nominate", BuilderRoomTools)
	}
}
