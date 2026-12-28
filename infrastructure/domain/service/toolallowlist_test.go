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

// The critic's surface is exactly read_file and search, and its tool is a
// wait with its own releases like the sidekick's — exempt from the tool-call
// ceiling.
func TestCriticSurfaceAndUnbounded(t *testing.T) {
	if !slices.Equal(CriticTools, []string{"read_file", "search"}) {
		t.Fatalf("CriticTools = %v, want read_file and search only", CriticTools)
	}
	if ToolCritic != "critic" {
		t.Fatalf("ToolCritic = %q, want critic", ToolCritic)
	}
	if !Unbounded(ToolCritic) || !Unbounded(ToolSidekickWait) || !Unbounded(ToolAskOwner) {
		t.Fatal("the critic wait must be unbounded like the sidekick wait")
	}
	if Unbounded("read_file") || Unbounded(ToolSidekickStop) {
		t.Fatal("an ordinary call must stay bounded")
	}
}
