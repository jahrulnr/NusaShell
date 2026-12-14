package valueobject

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func approvalOptions() []ApprovalOption {
	return []ApprovalOption{
		{ID: "allow-once", Name: "Allow once", Choice: enum.ApprovalAllowOnce},
		{ID: "allow-always", Name: "Always", Choice: enum.ApprovalAllowAlways},
		{ID: "reject-once", Name: "Reject", Choice: enum.ApprovalRejectOnce},
	}
}

// hostRules is the whole-host grant AllowsHostExec delegates: every tool
// category, wildcard reach, owner memory, every runtime, no quota.
func hostRules(t *testing.T) AccessRules {
	t.Helper()
	return AccessRules{
		Tools: []AccessCategory{
			AccessReadWorkspace, AccessWriteWorkspace, AccessExec, AccessNetwork,
			AccessSendFiles, AccessBrowser, AccessMemory,
		},
		MCPServers:  []string{"*"},
		Folders:     []string{"*"},
		Projects:    []string{"*"},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent, enum.RuntimeStudio},
		MemoryScope: MemoryScopeOwner,
	}
}

func withQuota(r AccessRules, n int) AccessRules {
	r.TurnsPerDay = n
	return r
}

func withoutRuntimes(r AccessRules) AccessRules {
	r.Runtimes = r.Runtimes[:1]
	return r
}

// The contact policy answers a permission request from the action's
// category and the paths it names: allow-once inside the grant, the
// request's own rejection outside it, "" when it offers no rejection —
// and never allow_always, for any input.
func TestApprovalAnswerGrantDenyTable(t *testing.T) {
	rules := AccessRules{
		Tools:   []AccessCategory{AccessReadWorkspace, AccessWriteWorkspace, AccessNetwork},
		Folders: []string{"/work"},
	}
	const primary = "/work"
	roots := []string{"/work"}

	cases := []struct {
		name    string
		rules   AccessRules
		action  enum.ToolAction
		paths   []string
		options []ApprovalOption
		want    string
	}{
		{"read inside", rules, enum.ToolActionRead, []string{"/work/a.txt"}, approvalOptions(), "allow-once"},
		{"read relative inside", rules, enum.ToolActionRead, []string{"sub/b.txt"}, approvalOptions(), "allow-once"},
		{"read outside", rules, enum.ToolActionRead, []string{"/etc/passwd"}, approvalOptions(), "reject-once"},
		{"read dotdot escape", rules, enum.ToolActionRead, []string{"../secret"}, approvalOptions(), "reject-once"},
		{"read no paths", rules, enum.ToolActionRead, nil, approvalOptions(), "reject-once"},
		{"read one bad path", rules, enum.ToolActionRead, []string{"/work/a", "/work/../etc"}, approvalOptions(), "reject-once"},
		{"edit inside", rules, enum.ToolActionEdit, []string{"/work/a.txt"}, approvalOptions(), "allow-once"},
		{"edit outside", rules, enum.ToolActionEdit, []string{"/work/../etc/x"}, approvalOptions(), "reject-once"},
		{"delete inside", rules, enum.ToolActionDelete, []string{"/work/a.txt"}, approvalOptions(), "allow-once"},
		{"move two inside", rules, enum.ToolActionMove, []string{"/work/a", "/work/b"}, approvalOptions(), "allow-once"},
		{"move one path", rules, enum.ToolActionMove, []string{"/work/a"}, approvalOptions(), "reject-once"},
		{"move second outside", rules, enum.ToolActionMove, []string{"/work/a", "/etc/b"}, approvalOptions(), "reject-once"},
		{"search inside", rules, enum.ToolActionSearch, []string{"/work"}, approvalOptions(), "allow-once"},
		{"fetch network", rules, enum.ToolActionFetch, nil, approvalOptions(), "allow-once"},
		{"execute unknown", rules, enum.ToolActionExecute, []string{"/work/a"}, approvalOptions(), "reject-once"},
		{"execute exec-only grant", AccessRules{Tools: []AccessCategory{AccessExec}, Folders: []string{"/work"}}, enum.ToolActionExecute, nil, approvalOptions(), "reject-once"},
		{"execute exec grant under full guard", AccessRules{Tools: []AccessCategory{AccessExec}, Guard: GuardRules{GuardCheckpoints: AllGuardCheckpoints}}, enum.ToolActionExecute, nil, approvalOptions(), "allow-once"},
		{"execute exec grant tool checkpoint off", AccessRules{Tools: []AccessCategory{AccessExec}, Guard: GuardRules{GuardCheckpoints: GuardCheckpoints{Input: true, Reply: true}}}, enum.ToolActionExecute, nil, approvalOptions(), "reject-once"},
		{"execute full host grant", hostRules(t), enum.ToolActionExecute, nil, approvalOptions(), "allow-once"},
		{"execute quota-narrowed host", withQuota(hostRules(t), 3), enum.ToolActionExecute, nil, approvalOptions(), "allow-once"},
		{"execute runtimes-narrowed host", withoutRuntimes(hostRules(t)), enum.ToolActionExecute, nil, approvalOptions(), "allow-once"},
		{"other unknown", rules, enum.ToolActionOther, nil, approvalOptions(), "reject-once"},
		{"read without read grant", AccessRules{Tools: []AccessCategory{AccessWriteWorkspace}, Folders: []string{"/work"}}, enum.ToolActionRead, []string{"/work/a"}, approvalOptions(), "reject-once"},
		{"fetch without network", AccessRules{Tools: []AccessCategory{AccessReadWorkspace}, Folders: []string{"/work"}}, enum.ToolActionFetch, nil, approvalOptions(), "reject-once"},
		{
			"allow always only never grants",
			rules, enum.ToolActionRead, []string{"/work/a"},
			[]ApprovalOption{
				{ID: "allow-always", Name: "Always", Choice: enum.ApprovalAllowAlways},
				{ID: "reject-once", Name: "Reject", Choice: enum.ApprovalRejectOnce},
			},
			"reject-once",
		},
		{
			"no rejection cancels",
			rules, enum.ToolActionRead, []string{"/etc/passwd"},
			[]ApprovalOption{{ID: "allow-once", Name: "Allow once", Choice: enum.ApprovalAllowOnce}},
			"",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := NewApprovalRequest("r1", "c1", "tool", `{}`, tc.action, tc.options)
			if err != nil {
				t.Fatal(err)
			}
			got, err := tc.rules.ApprovalAnswer(r.WithPaths(tc.paths), primary, roots)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("ApprovalAnswer = %q, want %q", got, tc.want)
			}
			if got == "allow-always" {
				t.Fatal("policy answer must never pick allow_always")
			}
		})
	}
}
