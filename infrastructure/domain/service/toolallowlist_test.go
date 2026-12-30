package service

import "testing"

// The critic's waits are exempt from the tool-call ceiling like the
// sidekick's.
func TestCriticWaitUnbounded(t *testing.T) {
	if ToolCritic != "critic" {
		t.Fatalf("ToolCritic = %q, want critic", ToolCritic)
	}
	if !Unbounded(ToolCritic) || !Unbounded(ToolCriticWait) || !Unbounded(ToolSidekickWait) || !Unbounded(ToolAskOwner) {
		t.Fatal("the critic waits must be unbounded like the sidekick wait")
	}
}
