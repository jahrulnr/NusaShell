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

// The exec grant is inert unless every guard checkpoint is on: the
// unconfined terminal is judged only while input, each command, and the
// reply all reach the guard. A whole-host grant ignores the toggles.
func TestAccessRulesAllowsExec(t *testing.T) {
	execGuarded := func(cp GuardCheckpoints) AccessRules {
		return AccessRules{
			Tools: []AccessCategory{AccessExec},
			Guard: GuardRules{GuardCheckpoints: cp},
		}
	}
	cases := []struct {
		name  string
		rules AccessRules
		want  bool
	}{
		{"whole host, guard off", hostRules(t), true},
		{"exec grant, all checkpoints", execGuarded(AllGuardCheckpoints), true},
		{"exec grant, input off", execGuarded(GuardCheckpoints{Tool: true, Reply: true}), false},
		{"exec grant, tool off", execGuarded(GuardCheckpoints{Input: true, Reply: true}), false},
		{"exec grant, reply off", execGuarded(GuardCheckpoints{Input: true, Tool: true}), false},
		{"no exec grant, all checkpoints", AccessRules{
			Tools: []AccessCategory{AccessReadWorkspace},
			Guard: GuardRules{GuardCheckpoints: AllGuardCheckpoints},
		}, false},
	}
	for _, tc := range cases {
		if got := tc.rules.AllowsExec(); got != tc.want {
			t.Errorf("%s: AllowsExec = %v, want %v", tc.name, got, tc.want)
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

// The browser grant delegates the bundled server on the browser and
// network categories alone — no MCP server entry, no whole-host reach:
// which browser a call drives is decided per call. Built-in trusted and
// guest shapes stay closed (trusted has network but no browser, guest
// neither), an external server named "browser" keeps the external rule,
// and a group ceiling that drops the browser category closes it again.
func TestAllowsMCPServerBrowserChatGrant(t *testing.T) {
	chat := AccessRules{Tools: []AccessCategory{AccessBrowser, AccessNetwork}}
	if !chat.AllowsMCPServer("browser", true, "") {
		t.Fatal("browser+network without an mcpServers entry must allow the bundled browser")
	}
	for name, rules := range map[string]AccessRules{
		"browser without network": {Tools: []AccessCategory{AccessBrowser}},
		"network without browser": {Tools: []AccessCategory{AccessNetwork}},
		"trusted builtin":         {Tools: []AccessCategory{AccessReadWorkspace, AccessWriteWorkspace, AccessNetwork, AccessSendFiles}},
		"guest builtin":           {Tools: []AccessCategory{AccessReadWorkspace, AccessWriteWorkspace, AccessSendFiles}},
	} {
		if rules.AllowsMCPServer("browser", true, "") {
			t.Errorf("%s reached the bundled browser", name)
		}
	}
	owner := AccessRules{
		Tools: []AccessCategory{
			AccessReadWorkspace, AccessWriteWorkspace, AccessExec, AccessNetwork,
			AccessSendFiles, AccessBrowser, AccessMemory,
		},
		MCPServers: []string{"*"}, Folders: []string{"*"}, Projects: []string{"*"},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent, enum.RuntimeStudio},
		MemoryScope: MemoryScopeOwner,
	}
	if !owner.AllowsMCPServer("browser", true, "") {
		t.Error("the owner policy must allow the bundled browser")
	}

	// An external server that happens to be named "browser" is not the
	// bundled one: it keeps the external rule — remote transport plus
	// network, never stdio.
	external := AccessRules{
		Tools:      []AccessCategory{AccessBrowser, AccessNetwork},
		MCPServers: []string{"browser"},
	}
	if external.AllowsMCPServer("browser", false, enum.MCPStdio) {
		t.Error("an external stdio server named browser must stay refused")
	}
	if !external.AllowsMCPServer("browser", false, enum.MCPHTTP) {
		t.Error("an external remote server named browser keeps the external rule")
	}

	// A group ceiling that lacks the browser category intersects it away.
	ceiling := AccessRules{Tools: []AccessCategory{AccessNetwork}}
	if chat.Intersect(ceiling).AllowsMCPServer("browser", true, "") {
		t.Error("a ceiling without browser must close the bundled browser")
	}
}

// Within is the fold's "no broader than the sender" test (ADR-0015 §7): a
// turn's access must grant nothing the sender's own does not.
func TestAccessRulesWithin(t *testing.T) {
	// The built-ins' shapes, spelled here because this package cannot import
	// the aggregate that builds them.
	owner := AccessRules{
		Tools: []AccessCategory{
			AccessReadWorkspace, AccessWriteWorkspace, AccessExec, AccessNetwork,
			AccessSendFiles, AccessBrowser, AccessMemory,
		},
		MCPServers: []string{"*"}, Folders: []string{"*"}, Projects: []string{"*"},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent, enum.RuntimeStudio},
		MemoryScope: MemoryScopeOwner,
	}
	guest := AccessRules{Runtimes: []enum.Runtime{enum.RuntimeHarness}, Guard: GuardRules{GuardCheckpoints: AllGuardCheckpoints}}
	trusted := AccessRules{Runtimes: []enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent}, Guard: GuardRules{GuardCheckpoints: AllGuardCheckpoints}}

	if !owner.Within(owner) {
		t.Fatal("owner not within owner")
	}
	if !guest.Within(owner) {
		t.Fatal("guest not within owner")
	}
	if owner.Within(guest) {
		t.Fatal("owner within guest — a narrow sender admitted a broad turn")
	}
	// One tool category is the whole difference here, so the tools rule is
	// what decides.
	withExec := AccessRules{Tools: []AccessCategory{AccessReadWorkspace, AccessExec}}
	noExec := AccessRules{Tools: []AccessCategory{AccessReadWorkspace}}
	if withExec.Within(noExec) {
		t.Fatal("a grant keeping exec passed a set without it")
	}
	if !noExec.Within(withExec) {
		t.Fatal("a narrower tool grant was refused by a broader one")
	}
	// A ceiling that removed a tool leaves the sender broader than what the
	// group actually grants, with every other grant equal.
	sender := trusted
	sender.Tools = []AccessCategory{AccessReadWorkspace, AccessExec}
	ceiling := AccessRules{Tools: []AccessCategory{AccessReadWorkspace}, Runtimes: sender.Runtimes}
	narrowed := sender.Intersect(ceiling)
	if sender.Within(narrowed) {
		t.Fatal("a sender keeping exec passed a set the ceiling removed it from")
	}
	if !narrowed.Within(sender) {
		t.Fatal("the narrowed set is not within its own sender")
	}

	// Wildcards: "*" in the turn needs "*" in the sender; a named grant is
	// covered by a wildcard sender, a wildcard turn is not covered by one name.
	broad := AccessRules{MCPServers: []string{"*"}, Folders: []string{"*"}, Projects: []string{"*"}}
	named := AccessRules{MCPServers: []string{"files"}, Folders: []string{"/work"}, Projects: []string{"p1"}}
	if broad.Within(named) {
		t.Fatal("a wildcard grant passed a named sender")
	}
	if !named.Within(broad) {
		t.Fatal("named grants not within a wildcard sender")
	}
	if !broad.Within(broad) {
		t.Fatal("wildcard not within wildcard")
	}

	// Owner memory only when the sender holds it.
	memory := AccessRules{MemoryScope: MemoryScopeOwner}
	if memory.Within(AccessRules{}) {
		t.Fatal("owner memory passed a sender without it")
	}
	if !memory.Within(AccessRules{MemoryScope: MemoryScopeOwner}) {
		t.Fatal("owner memory not within owner memory")
	}

	// Guard checkpoints narrow the other way: every checkpoint the sender
	// guards must be on for the turn. A turn guarding more than its sender
	// judges harder, so it is still no broader.
	turn := AccessRules{Guard: GuardRules{GuardCheckpoints: GuardCheckpoints{Input: true, Reply: true}}}
	senderAll := AccessRules{Guard: GuardRules{GuardCheckpoints: AllGuardCheckpoints}}
	if turn.Within(senderAll) {
		t.Fatal("a turn without the sender's tool checkpoint was accepted")
	}
	turnAll := AccessRules{Guard: GuardRules{GuardCheckpoints: AllGuardCheckpoints}}
	senderInput := AccessRules{Guard: GuardRules{GuardCheckpoints: GuardCheckpoints{Input: true}}}
	if !turnAll.Within(senderInput) {
		t.Fatal("a turn guarding more than its sender was refused")
	}
	if !turnAll.Within(turnAll) {
		t.Fatal("a turn is not within itself")
	}
	// Quotas and instructions are not compared.
	if !(AccessRules{}).Within(AccessRules{TurnsPerDay: 5, Guard: GuardRules{Prompt: "words"}}) {
		t.Fatal("quota or prompt was compared by Within")
	}
}
