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
		{"execute exec-only grant, guard off", AccessRules{Tools: []AccessCategory{AccessExec}, Folders: []string{"/work"}}, enum.ToolActionExecute, nil, approvalOptions(), "allow-once"},
		{"execute exec grant under full guard", AccessRules{Tools: []AccessCategory{AccessExec}, Guard: GuardRules{GuardCheckpoints: AllGuardCheckpoints}}, enum.ToolActionExecute, nil, approvalOptions(), "allow-once"},
		{"execute exec grant tool checkpoint off", AccessRules{Tools: []AccessCategory{AccessExec}, Guard: GuardRules{GuardCheckpoints: GuardCheckpoints{Input: true, Reply: true}}}, enum.ToolActionExecute, nil, approvalOptions(), "allow-once"},
		{"execute no exec grant under full guard", AccessRules{Tools: []AccessCategory{AccessReadWorkspace}, Guard: GuardRules{GuardCheckpoints: AllGuardCheckpoints}}, enum.ToolActionExecute, nil, approvalOptions(), "reject-once"},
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
			got, err := tc.rules.ApprovalAnswer(r.WithPaths(tc.paths), primary, roots, nil)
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

// A permission request that names an MCP tool — mcp__<alias>__<tool> in a
// structured field — is answered by the server it resolves to, whatever
// kind the agent reported: an attached bundled server the grant delegates
// allows once; a foreign or ungranted name is refused even under a kind
// that would otherwise pass. A title never identifies a tool.
func TestApprovalAnswerMCPAttachment(t *testing.T) {
	browserNet := AccessRules{
		Tools:   []AccessCategory{AccessBrowser, AccessNetwork},
		Folders: []string{"/work"},
	}
	networkOnly := AccessRules{
		Tools:   []AccessCategory{AccessNetwork},
		Folders: []string{"/work"},
	}
	browserOnly := AccessRules{
		Tools:   []AccessCategory{AccessBrowser},
		Folders: []string{"/work"},
	}
	docsRemote := AccessRules{
		Tools:      []AccessCategory{AccessNetwork},
		MCPServers: []string{"docs"},
		Folders:    []string{"/work"},
	}
	noDocsEntry := AccessRules{
		Tools:   []AccessCategory{AccessNetwork},
		Folders: []string{"/work"},
	}
	noNetwork := AccessRules{
		Tools:      []AccessCategory{AccessReadWorkspace},
		MCPServers: []string{"docs"},
		Folders:    []string{"/work"},
	}

	attached := []MCPAttachment{
		{Alias: "browser_ab12cd34", Server: "browser", Transport: ""},
		{Alias: "docs_00ff00ff", Server: "docs", Transport: enum.MCPHTTP},
	}

	req := func(tool string, action enum.ToolAction, options []ApprovalOption) ApprovalRequest {
		r, err := NewApprovalRequest("r1", "c1", "some title", `{}`, action, options)
		if err != nil {
			t.Fatal(err)
		}
		return r.WithTool(tool)
	}

	cases := []struct {
		name     string
		rules    AccessRules
		tool     string
		action   enum.ToolAction
		options  []ApprovalOption
		attached []MCPAttachment
		want     string
	}{
		{"bundled alias kind other", browserNet, "mcp__browser_ab12cd34__browser_navigate", enum.ToolActionOther, approvalOptions(), attached, "allow-once"},
		{"bundled alias no kind", browserNet, "mcp__browser_ab12cd34__browser_navigate", enum.ToolActionOther, approvalOptions(), attached, "allow-once"},
		{"bundled alias no kind empty action", browserNet, "mcp__browser_ab12cd34__browser_navigate", "", approvalOptions(), attached, "allow-once"},
		{"bundled without browser grant", networkOnly, "mcp__browser_ab12cd34__browser_navigate", enum.ToolActionOther, approvalOptions(), attached, "reject-once"},
		{"bundled without network grant", browserOnly, "mcp__browser_ab12cd34__browser_navigate", enum.ToolActionOther, approvalOptions(), attached, "reject-once"},
		{"foreign server kind other", browserNet, "mcp__browser__browser_navigate", enum.ToolActionOther, approvalOptions(), attached, "reject-once"},
		{"foreign server kind fetch", browserNet, "mcp__browser__browser_navigate", enum.ToolActionFetch, approvalOptions(), attached, "reject-once"},
		{"foreign server kind read", browserNet, "mcp__browser__browser_navigate", enum.ToolActionRead, approvalOptions(), attached, "reject-once"},
		{"remote alias with entry and network", docsRemote, "mcp__docs_00ff00ff__docs_search", enum.ToolActionOther, approvalOptions(), attached, "allow-once"},
		{"remote alias without entry", noDocsEntry, "mcp__docs_00ff00ff__docs_search", enum.ToolActionOther, approvalOptions(), attached, "reject-once"},
		{"remote alias without network", noNetwork, "mcp__docs_00ff00ff__docs_search", enum.ToolActionOther, approvalOptions(), attached, "reject-once"},
		{"bare mcp prefix", browserNet, "mcp__", enum.ToolActionOther, approvalOptions(), attached, "reject-once"},
		{"alias with no tool", browserNet, "mcp__browser_ab12cd34__", enum.ToolActionOther, approvalOptions(), attached, "reject-once"},
		{"no attachment list", browserNet, "mcp__browser_ab12cd34__browser_navigate", enum.ToolActionOther, approvalOptions(), nil, "reject-once"},
		{
			"only allow always never grants",
			browserNet, "mcp__browser_ab12cd34__browser_navigate", enum.ToolActionOther,
			[]ApprovalOption{
				{ID: "allow-always", Name: "Always", Choice: enum.ApprovalAllowAlways},
				{ID: "reject-once", Name: "Reject", Choice: enum.ApprovalRejectOnce},
			},
			attached, "reject-once",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.rules.ApprovalAnswer(req(tc.tool, tc.action, tc.options), "/work", []string{"/work"}, tc.attached)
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

	// An MCP name in the title alone is no structured name: the kind/path
	// logic still decides, and kind "other" never grants.
	titled := func(title string, action enum.ToolAction) ApprovalRequest {
		r, err := NewApprovalRequest("r2", "c1", title, `{}`, action, approvalOptions())
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	got, err := browserNet.ApprovalAnswer(titled("mcp__browser_ab12cd34__browser_navigate", enum.ToolActionOther), "/work", []string{"/work"}, attached)
	if err != nil {
		t.Fatal(err)
	}
	if got != "reject-once" {
		t.Fatalf("title-only MCP name = %q, want reject-once", got)
	}
}
