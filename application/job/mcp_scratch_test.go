package job

// Scratch end-to-end verification for the deferred-MCP handoff: a real
// MCP stdio server (built at /tmp/mcpscratch/server from the repo's own
// mcp.Serve) behind the real toolmcp.Registry, driven through runTurn's
// mcp_search/mcp_call path. Not hermetic — run manually, then remove.

import (
	"os"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	toolmcp "github.com/jahrulnr/nusashell/infrastructure/service/tool/mcp"
)

const scratchServerBin = "/tmp/mcpscratch/server"

func scratchRegistry(t *testing.T) *toolmcp.Registry {
	t.Helper()
	if _, err := os.Stat(scratchServerBin); err != nil {
		t.Skipf("scratch MCP server not built: %v", err)
	}
	reg := toolmcp.NewRegistry(nil, "nusashell-test", "test", nil)
	t.Cleanup(reg.Close)
	reg.Load(t.Context(), []toolmcp.External{{
		Name:      "scratch",
		Transport: enum.MCPStdio,
		Command:   scratchServerBin,
	}})
	st := reg.Status()
	if len(st) != 1 || !st[0].Connected || st[0].Tools != 2 {
		t.Fatalf("scratch registry status = %+v, want one connected server with 2 tools", st)
	}
	return reg
}

// The full discovery→call path against a live server: keyword and select
// modes, nested-argument validation, stale/unknown refs, the native-name
// collision rule, and the no-direct-wire-call rule.
func TestScratchMCPServerEndToEnd(t *testing.T) {
	reg := scratchRegistry(t)

	// A fixed tool collides with the MCP server's deploy_status wire name
	// ("scratch_deploy_status"): the fixed tool must win dispatch and the
	// deferred catalog must drop the MCP entry entirely.
	native := &extTool{schema: allowlistSchema(t, "scratch_deploy_status"), text: "NATIVE deploy_status"}
	driver := EnvironmentBundle{
		DefaultRoot: t.TempDir(),
		Tools: map[string]dservice.Tool{
			"read_file":             fatTool{schema: allowlistSchema(t, "read_file")},
			"scratch_deploy_status": native,
		},
		Extra: reg,
	}

	// The deferred catalog the turn binds: only deploy_probe survives —
	// deploy_status lost its name to the fixed tool.
	deferred := deferredToolSchemas(t.Context(), driver, nil)
	if names := deferredNames(deferred); len(names) != 1 || names[0] != "scratch_deploy_probe" {
		t.Fatalf("deferred = %v, want only [scratch_deploy_probe]", names)
	}

	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 16},
		SummaryTool: mustSummaryTool(t),
	}
	conv := seedRoom(t, d.Convs, "room", "deploy the thing")

	svc := &mcpScriptedService{t: t, calls: []scriptedCall{
		{name: dservice.ToolMCPSearch, input: `{"query":"deploy"}`},
		{name: dservice.ToolMCPSearch, input: `{"query":"select:scratch_deploy_probe"}`},
		{name: dservice.ToolMCPSearch, input: `{"query":"select:scratch_deploy_status"}`},
		{name: dservice.ToolMCPCall, input: `{"ref":"scratch_deploy_probe","arguments":{"target":"web-1","options":{"retries":3,"dry_run":true}}}`},
		{name: dservice.ToolMCPCall, input: `{"ref":"scratch_deploy_probe","arguments":{"target":"web-1"}}`},
		{name: dservice.ToolMCPCall, input: `{"ref":"scratch_deploy_probe","arguments":{"target":"web-1","options":{"retries":"three"}}}`},
		{name: dservice.ToolMCPCall, input: `{"ref":"ghost_ref","arguments":{}}`},
		{name: dservice.ToolMCPCall, input: `{"ref":"scratch_deploy_status","arguments":{"target":"x"}}`},
		{name: "scratch_deploy_probe", input: `{"target":"x","options":{"retries":1}}`},
		{name: "scratch_deploy_status", input: `{"target":"x"}`},
	}}
	if err := d.runTurn(t.Context(), conv.ID(), conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}

	keyword, _ := svc.result("call_0")
	if !strings.Contains(keyword, "scratch_deploy_probe") || strings.Contains(keyword, "scratch_deploy_status") {
		t.Fatalf("keyword search = %s, want only deploy_probe", keyword)
	}
	selected, failed := svc.result("call_1")
	if failed || !strings.Contains(selected, `"retries"`) || !strings.Contains(selected, `"options"`) {
		t.Fatalf("select = %q (failed=%v), want the full nested schema", selected, failed)
	}
	clashSelect, failed := svc.result("call_2")
	if !failed || !strings.Contains(clashSelect, "unknown MCP tool ref") {
		t.Fatalf("select on clash-excluded ref = %q (failed=%v)", clashSelect, failed)
	}
	called, failed := svc.result("call_3")
	if failed || !strings.Contains(called, "scratch:deploy_probe") || !strings.Contains(called, `"retries":3`) {
		t.Fatalf("mcp_call = %q (failed=%v), want the live server's echo", called, failed)
	}
	missing, _ := svc.result("call_4")
	if !strings.Contains(missing, "invalid arguments") || !strings.Contains(missing, "options") {
		t.Fatalf("missing nested arg = %q, want schema validation error", missing)
	}
	wrongType, _ := svc.result("call_5")
	if !strings.Contains(wrongType, "invalid arguments") {
		t.Fatalf("wrong nested type = %q, want schema validation error", wrongType)
	}
	stale, _ := svc.result("call_6")
	if !strings.Contains(stale, `unknown MCP tool ref "ghost_ref"`) {
		t.Fatalf("stale ref = %q, want the unknown-ref error", stale)
	}
	clashCall, _ := svc.result("call_7")
	if !strings.Contains(clashCall, `unknown MCP tool ref "scratch_deploy_status"`) {
		t.Fatalf("clash-excluded ref = %q, want unknown-ref — dispatch must not reach the native tool", clashCall)
	}
	direct, _ := svc.result("call_8")
	if !strings.Contains(direct, "tool not permitted") {
		t.Fatalf("direct wire-name call = %q, want refusal", direct)
	}
	nativeOut, _ := svc.result("call_9")
	if nativeOut != "NATIVE deploy_status" {
		t.Fatalf("native collision call = %q, want the fixed tool's output", nativeOut)
	}
	if native.calls != 1 {
		t.Fatalf("native tool ran %d times, want exactly 1", native.calls)
	}

	// The inventory announcement names only the reachable ref — its
	// baseline is the refs snapshot the reminder announced.
	baseline := conv.Announced()[mcpInventoryTool]
	if !strings.Contains(baseline, "scratch_deploy_probe") || strings.Contains(baseline, "scratch_deploy_status") {
		t.Fatalf("inventory baseline = %s, want only scratch_deploy_probe", baseline)
	}
}

// A contact-scoped room whose grant names no MCP server sees an empty
// deferred catalog: discovery answers [], calls refuse, and no inventory
// snapshot is written.
func TestScratchMCPServerContactScopeDenied(t *testing.T) {
	reg := scratchRegistry(t)
	dir := t.TempDir()
	driver := EnvironmentBundle{
		DefaultRoot: dir,
		Tools:       map[string]dservice.Tool{"read_file": fatTool{schema: allowlistSchema(t, "read_file")}},
		Extra:       reg,
	}
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 8},
		SummaryTool: mustSummaryTool(t),
	}
	conv := seedRoom(t, d.Convs, "room", "hi")

	rules := valueobject.AccessRules{
		Tools:    []valueobject.AccessCategory{valueobject.AccessReadWorkspace},
		Folders:  []string{dir},
		Projects: []string{"*"},
		Runtimes: []enum.Runtime{enum.RuntimeHarness},
	}
	ctx := dservice.WithContactAccess(t.Context(), rules)

	set := roomToolSchemas(ctx, conv, driver, d.SummaryTool, false)
	if len(set.deferred) != 0 {
		t.Fatalf("deferred under denied scope = %v, want empty", deferredNames(set.deferred))
	}

	svc := &mcpScriptedService{t: t, calls: []scriptedCall{
		{name: dservice.ToolMCPSearch, input: `{"query":"deploy"}`},
		{name: dservice.ToolMCPCall, input: `{"ref":"scratch_deploy_probe","arguments":{"target":"x","options":{"retries":1}}}`},
	}}
	if err := d.runTurn(ctx, conv.ID(), conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	search, _ := svc.result("call_0")
	if search != "[]" {
		t.Fatalf("scoped mcp_search = %s, want []", search)
	}
	call, _ := svc.result("call_1")
	if !strings.Contains(call, `unknown MCP tool ref "scratch_deploy_probe"`) {
		t.Fatalf("scoped mcp_call = %q, want unknown-ref refusal", call)
	}
	for _, m := range conv.Messages() {
		for _, tc := range m.ToolCalls() {
			if tc.Name() == mcpInventoryTool {
				t.Fatalf("scoped room wrote an inventory record: %s", tc.Input())
			}
		}
	}
}
