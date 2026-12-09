package valueobject

import (
	"slices"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestAccessCategoriesDefaultDeny(t *testing.T) {
	categories := []AccessCategory{
		AccessReadWorkspace, AccessWriteWorkspace, AccessExec,
		AccessNetwork, AccessSendFiles, AccessBrowser, AccessMemory,
	}
	for _, c := range categories {
		if (AccessRules{}).AllowsTool(c) {
			t.Errorf("%s allowed by empty rules", c)
		}
		grant := AccessRules{Tools: []AccessCategory{c}}
		if !grant.AllowsTool(c) {
			t.Errorf("%s denied by granting rules", c)
		}
		for _, other := range categories {
			if other != c && grant.AllowsTool(other) {
				t.Errorf("%s leaked into rules granting %s", other, c)
			}
		}
	}
}

func TestAccessRulesAllows(t *testing.T) {
	r := AccessRules{
		Tools:       []AccessCategory{AccessExec},
		MCPServers:  []string{"docs"},
		Folders:     []string{"/work"},
		Projects:    []string{"p1"},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness},
		MemoryScope: MemoryScopeNone,
	}
	cases := []struct {
		name string
		ok   bool
	}{
		{"tool granted", r.AllowsTool(AccessExec)},
		{"tool denied", !r.AllowsTool(AccessReadWorkspace)},
		{"mcp granted", r.AllowsMCP("docs")},
		{"mcp denied", !r.AllowsMCP("other")},
		{"mcp empty denied", !r.AllowsMCP("")},
		{"folder granted", r.AllowsFolder("/work")},
		{"folder trailing slash is the same root", r.AllowsFolder("/work/")},
		{"folder child is not the root", !r.AllowsFolder("/work/sub")},
		{"folder sibling prefix denied", !r.AllowsFolder("/workshop")},
		{"project granted", r.AllowsProject("p1")},
		{"project unscoped allowed", r.AllowsProject("")},
		{"project denied", !r.AllowsProject("p2")},
		{"runtime granted", r.AllowsRuntime(enum.RuntimeHarness)},
		{"runtime denied", !r.AllowsRuntime(enum.RuntimeAgent)},
		{"owner memory denied", !r.AllowsOwnerMemory()},
	}
	for _, tc := range cases {
		if tc.ok != true {
			t.Errorf("%s", tc.name)
		}
	}
}

func TestAccessRulesWildcard(t *testing.T) {
	r := AccessRules{
		MCPServers: []string{"*"},
		Folders:    []string{"*"},
		Projects:   []string{"*"},
	}
	if !r.AllowsMCP("anything") || !r.AllowsFolder("/anywhere") || !r.AllowsProject("p9") {
		t.Fatal("wildcard did not admit")
	}
	if r.AllowsMCP("") || r.AllowsFolder("") {
		t.Fatal("wildcard admitted an empty value")
	}
}

func TestAccessRulesIntersect(t *testing.T) {
	wide := AccessRules{
		Tools:       []AccessCategory{AccessReadWorkspace, AccessExec, AccessMemory},
		MCPServers:  []string{"*"},
		Folders:     []string{"/a", "/b"},
		Projects:    []string{"*"},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent, enum.RuntimeStudio},
		MemoryScope: MemoryScopeOwner,
		TurnsPerDay: 0,
	}
	narrow := AccessRules{
		Tools:       []AccessCategory{AccessReadWorkspace},
		MCPServers:  []string{"docs", "extra"},
		Folders:     []string{"*"},
		Projects:    []string{"p1"},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness},
		MemoryScope: MemoryScopeNone,
		TurnsPerDay: 5,
	}
	got := wide.Intersect(narrow)
	if !slices.Equal(got.Tools, []AccessCategory{AccessReadWorkspace}) {
		t.Fatalf("tools %v", got.Tools)
	}
	if !slices.Equal(got.MCPServers, []string{"docs", "extra"}) {
		t.Fatalf("mcp %v", got.MCPServers)
	}
	if !slices.Equal(got.Folders, []string{"/a", "/b"}) {
		t.Fatalf("folders %v", got.Folders)
	}
	if !slices.Equal(got.Projects, []string{"p1"}) {
		t.Fatalf("projects %v", got.Projects)
	}
	if !slices.Equal(got.Runtimes, []enum.Runtime{enum.RuntimeHarness}) {
		t.Fatalf("runtimes %v", got.Runtimes)
	}
	if got.MemoryScope != MemoryScopeNone || got.TurnsPerDay != 5 {
		t.Fatalf("scope %q quota %d", got.MemoryScope, got.TurnsPerDay)
	}
	if got.AllowsOwnerMemory() {
		t.Fatal("intersection kept owner memory")
	}
	// Intersecting is symmetric for lists and commutative for the quota.
	back := narrow.Intersect(wide)
	if !slices.Equal(back.Tools, got.Tools) || back.TurnsPerDay != got.TurnsPerDay {
		t.Fatalf("reverse %+v", back)
	}
}

func TestAccessRulesIntersectQuota(t *testing.T) {
	cases := []struct{ a, b, want int }{
		{0, 0, 0}, {0, 5, 5}, {5, 0, 5}, {10, 3, 3}, {3, 10, 3}, {7, 7, 7},
	}
	for _, tc := range cases {
		got := AccessRules{TurnsPerDay: tc.a}.Intersect(AccessRules{TurnsPerDay: tc.b})
		if got.TurnsPerDay != tc.want {
			t.Errorf("%d ∩ %d = %d, want %d", tc.a, tc.b, got.TurnsPerDay, tc.want)
		}
	}
}

func TestAccessRulesIntersectWildcardBothSides(t *testing.T) {
	got := AccessRules{MCPServers: []string{"*"}}.Intersect(AccessRules{MCPServers: []string{"*"}})
	if !slices.Equal(got.MCPServers, []string{"*"}) {
		t.Fatalf("wildcard ∩ wildcard = %v", got.MCPServers)
	}
	got = AccessRules{Folders: []string{"/a"}}.Intersect(AccessRules{Folders: []string{"*"}})
	if !slices.Equal(got.Folders, []string{"/a"}) {
		t.Fatalf("list ∩ wildcard = %v", got.Folders)
	}
}

func TestAccessOverrideCloneAndApply(t *testing.T) {
	tools := []AccessCategory{AccessExec}
	servers := []string{"docs"}
	limit := 3
	scope := MemoryScopeOwner
	o := AccessOverride{Tools: &tools, MCPServers: &servers, TurnsPerDay: &limit, MemoryScope: &scope}

	clone := o.Clone()
	tools[0] = AccessBrowser
	servers[0] = "mutated"
	limit = 9
	scope = MemoryScopeNone
	if got := *clone.Tools; len(got) != 1 || got[0] != AccessExec {
		t.Fatalf("clone shares tools: %v", got)
	}
	if got := *clone.MCPServers; got[0] != "docs" {
		t.Fatalf("clone shares servers: %v", got)
	}
	if *clone.TurnsPerDay != 3 || *clone.MemoryScope != MemoryScopeOwner {
		t.Fatalf("clone shares scalars: %d %q", *clone.TurnsPerDay, *clone.MemoryScope)
	}

	// Restore the override's view, then check Apply.
	tools[0], servers[0], limit, scope = AccessExec, "docs", 3, MemoryScopeOwner
	base := AccessRules{
		Tools:       []AccessCategory{AccessReadWorkspace},
		MCPServers:  []string{"base"},
		TurnsPerDay: 9,
		MemoryScope: MemoryScopeNone,
	}
	applied := o.Apply(base)
	if !slices.Equal(applied.Tools, []AccessCategory{AccessExec}) ||
		!slices.Equal(applied.MCPServers, []string{"docs"}) ||
		applied.TurnsPerDay != 3 || applied.MemoryScope != MemoryScopeOwner {
		t.Fatalf("apply %+v", applied)
	}
	// The applied result shares nothing with the override or the base.
	applied.Tools[0] = AccessSendFiles
	applied.MCPServers[0] = "changed"
	tools[0], servers[0] = AccessBrowser, "mutated"
	if base.Tools[0] != AccessReadWorkspace || base.MCPServers[0] != "base" {
		t.Fatal("apply aliases the base rules")
	}
	if applied.Tools[0] != AccessSendFiles || applied.MCPServers[0] != "changed" {
		t.Fatal("apply aliases the override")
	}
	// Fields the override leaves nil inherit from the base.
	partial := AccessOverride{TurnsPerDay: &limit}.Apply(base)
	if !slices.Equal(partial.Tools, base.Tools) || partial.MCPServers[0] != "base" {
		t.Fatalf("inherit %+v", partial)
	}
}

func TestAccessRulesValidate(t *testing.T) {
	good := AccessRules{
		Tools:       []AccessCategory{AccessExec, AccessMemory},
		MCPServers:  []string{"docs"},
		Folders:     []string{"/work", "*"},
		Projects:    []string{"p1"},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent},
		MemoryScope: MemoryScopeNone,
		TurnsPerDay: 5,
	}
	if err := good.Validate(ContactPolicyTrusted); err != nil {
		t.Fatalf("valid rules rejected: %v", err)
	}
	ownerMemory := AccessRules{Tools: []AccessCategory{AccessMemory}, MemoryScope: MemoryScopeOwner}
	if err := ownerMemory.Validate(ContactPolicyOwner); err != nil {
		t.Fatalf("owner memory on owner rejected: %v", err)
	}
	cases := []struct {
		name  string
		rules AccessRules
		id    PolicyID
	}{
		{"unknown tool", AccessRules{Tools: []AccessCategory{"bogus"}}, ContactPolicyOwner},
		{"unknown runtime", AccessRules{Runtimes: []enum.Runtime{"bogus"}}, ContactPolicyOwner},
		{"negative quota", AccessRules{TurnsPerDay: -1}, ContactPolicyOwner},
		{"empty mcp name", AccessRules{MCPServers: []string{""}}, ContactPolicyOwner},
		{"padded mcp name", AccessRules{MCPServers: []string{" docs"}}, ContactPolicyOwner},
		{"empty project", AccessRules{Projects: []string{""}}, ContactPolicyOwner},
		{"padded project", AccessRules{Projects: []string{"p1 "}}, ContactPolicyOwner},
		{"relative folder", AccessRules{Folders: []string{"work"}}, ContactPolicyOwner},
		{"unclean folder", AccessRules{Folders: []string{"/work/../etc"}}, ContactPolicyOwner},
		{"trailing slash folder", AccessRules{Folders: []string{"/work/"}}, ContactPolicyOwner},
		{"unknown memory scope", AccessRules{MemoryScope: "everything"}, ContactPolicyOwner},
		{"owner memory on trusted", ownerMemory, ContactPolicyTrusted},
		{"owner memory on guest", ownerMemory, ContactPolicyGuest},
	}
	for _, tc := range cases {
		if err := tc.rules.Validate(tc.id); err == nil {
			t.Errorf("%s accepted", tc.name)
		}
	}
	// An empty memory scope is valid everywhere and normalizes at rest.
	if err := (AccessRules{}).Validate(ContactPolicyGuest); err != nil {
		t.Fatalf("empty rules rejected: %v", err)
	}
}

func TestAllowsMCPServerKeepsAmbientBuiltinCatalogsClosed(t *testing.T) {
	rules := AccessRules{MCPServers: []string{"skill", "conversation", "browser", "memory"}}
	for _, name := range []string{"skill", "conversation"} {
		if rules.AllowsMCPServer(name, true, "") {
			t.Errorf("restricted contact reached ambient built-in %q", name)
		}
	}
	if rules.AllowsMCPServer("memory", true, "") {
		t.Error("memory without owner memory scope must stay closed")
	}
	ownerMemory := rules
	ownerMemory.MemoryScope = MemoryScopeOwner
	ownerMemory.Tools = []AccessCategory{AccessMemory}
	if !ownerMemory.AllowsMCPServer("memory", true, "") {
		t.Error("owner memory scope should delegate the memory server it names")
	}
}
