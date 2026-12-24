package job

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	toolfile "github.com/jahrulnr/nusashell/infrastructure/service/tool/file"
)

// markedCtx builds the context a sandboxed automation room's turn runs
// under — the same bindings bindRoomScope and the turn make of a marked
// room: the confined rules over the project's folders, the private
// sandbox scope, the room allowlist, and the resolved workspace dir.
func markedCtx(t *testing.T, folders []string, workspace string) context.Context {
	t.Helper()
	rules := valueobject.AccessRules{
		Tools: []valueobject.AccessCategory{
			valueobject.AccessReadWorkspace,
			valueobject.AccessWriteWorkspace,
			valueobject.AccessNetwork,
		},
		Folders:     folders,
		Runtimes:    []enum.Runtime{enum.RuntimeHarness},
		MemoryScope: valueobject.MemoryScopeNone,
		Guard:       valueobject.GuardRules{GuardCheckpoints: valueobject.NoGuardCheckpoints},
	}
	return dservice.WithWorkspaceDir(
		dservice.WithExtraFolders(
			dservice.WithSandbox(
				dservice.WithToolAllowlist(
					dservice.WithContactAccess(context.Background(), rules),
					dservice.SandboxedRoomTools,
				),
				dservice.SandboxScope{ReadWrite: append([]string{"/private/room"}, folders...)},
			),
			folders[1:],
		),
		workspace,
	)
}

// The allowlist a marked room binds is exactly the seven tools ADR-0019
// §8 grants it — pinned here so adding an eighth is a deliberate edit.
func TestSandboxedRoomToolsIsTheContract(t *testing.T) {
	want := []string{"read_file", "search", "write_file", "apply_patch", "web_search", "web_fetch", "exec"}
	if !slices.Equal(dservice.SandboxedRoomTools, want) {
		t.Fatalf("SandboxedRoomTools = %v, want %v", dservice.SandboxedRoomTools, want)
	}
}

// Every tool the harness can offer a marked room is judged by the same
// gate the offered list, pending calls, hydration, and the executor
// recheck read: the seven names pass, everything else — including tools
// that only exist inside an allowlist, MCP-declared schemas that borrow
// an allowed name, harness routers, and names nobody has registered yet —
// refuses by default.
func TestSandboxedRoomToolTable(t *testing.T) {
	project := t.TempDir()
	extra := t.TempDir()
	ctx := markedCtx(t, []string{project, extra}, project)

	cases := []struct {
		name   string
		schema valueobject.ToolSchema
		want   bool
	}{
		// The contract surface.
		{"read_file", mustSchema(t, "read_file"), true},
		{"search", mustSchema(t, "search"), true},
		{"write_file", mustSchema(t, "write_file"), true},
		{"apply_patch", mustSchema(t, "apply_patch"), true},
		{"web_search", mustSchema(t, "web_search"), true},
		{"web_fetch", mustSchema(t, "web_fetch"), true},
		{"exec", mustSchema(t, "exec"), true},
		// Workspace-adjacent names the allowlist does not carry.
		{"read_media", mustSchema(t, "read_media"), false},
		{"project_context", mustSchema(t, "project_context"), false},
		{"exec_session", mustSchema(t, "exec_session"), false},
		{"write_stdin", mustSchema(t, "write_stdin"), false},
		{"update_plan", mustSchema(t, "update_plan"), false},
		// Skill and review surfaces.
		{"skills", mustSchema(t, "skills"), false},
		{"read_skill", mustSchema(t, "read_skill"), false},
		{"skill_validate", mustSchema(t, "skill_validate"), false},
		{"skill_manage", mustSchema(t, "skill_manage"), false},
		{"skill_nominate", mustSchema(t, "skill_nominate"), false},
		// Owner memory and media generation.
		{"memory", mustSchema(t, "memory"), false},
		{"owner", mustSchema(t, "owner"), false},
		{"memory_mark", mustSchema(t, "memory_mark"), false},
		{"web_search_media", mustSchema(t, "web_search_media"), false},
		{"web_answer", mustSchema(t, "web_answer"), false},
		{"web_search_products", mustSchema(t, "web_search_products"), false},
		{"web_search_places", mustSchema(t, "web_search_places"), false},
		{"generate_image", mustSchema(t, "generate_image"), false},
		{"generate_video", mustSchema(t, "generate_video"), false},
		{"speak", mustSchema(t, "speak"), false},
		{"transcribe", mustSchema(t, "transcribe"), false},
		{"generate_music", mustSchema(t, "generate_music"), false},
		{"media_models", mustSchema(t, "media_models"), false},
		{"summary", mustSchema(t, "summary"), false},
		// Harness routers and inventories.
		{"ask_owner", mustSchema(t, "ask_owner"), false},
		{"mcp_search", mustSchema(t, "mcp_search"), false},
		{"mcp_call", mustSchema(t, "mcp_call"), false},
		{"tool_load", mustSchema(t, "tool_load"), false},
		{"mcp_inventory", mustSchema(t, "mcp_inventory"), false},
		{"builtin_inventory", mustSchema(t, "builtin_inventory"), false},
		// Room-family tools a plugin or family server could name.
		{"browser_navigate", mustSchema(t, "browser_navigate"), false},
		{"chat_notify_owner", mustSchema(t, "chat_notify_owner"), false},
		{"board_create", mustSchema(t, "board_create"), false},
		{"conversation_create_project", mustSchema(t, "conversation_create_project"), false},
		// A name nobody registered yet fails closed.
		{"future_tool_2099", mustSchema(t, "future_tool_2099"), false},
		// An MCP server declaring a tool under an allowed name still
		// refuses: the allowlist is the outer gate, the contact rules
		// classify MCP origin first and this room grants no server.
		{"read_file@mcp", mustSchema(t, "read_file").WithMCPServer("plugin_files"), false},
		{"exec@mcp-external", mustSchema(t, "exec").WithExternalMCPServer("remote", enum.MCPHTTP), false},
	}
	for _, tc := range cases {
		if got := restrictedToolAllowed(ctx, tc.schema); got != tc.want {
			t.Errorf("%s: restrictedToolAllowed = %v, want %v", tc.name, got, tc.want)
		}
	}

	// And the same names under an unmarked room's unrestricted context
	// are not the point — but under a marked ctx with the allowlist
	// lifted the contact rules alone still refuse everything outside
	// the granted categories: exec passes on its sandbox, the file and
	// network four pass on their grants, and every other registered
	// name fails closed.
	unlisted := dservice.WithContactAccess(context.Background(), valueobject.AccessRules{
		Tools: []valueobject.AccessCategory{
			valueobject.AccessReadWorkspace,
			valueobject.AccessWriteWorkspace,
			valueobject.AccessNetwork,
		},
		Folders:     []string{project},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness},
		MemoryScope: valueobject.MemoryScopeNone,
		Guard:       valueobject.GuardRules{GuardCheckpoints: valueobject.NoGuardCheckpoints},
	})
	unlisted = dservice.WithSandbox(unlisted, dservice.SandboxScope{})
	unlisted = dservice.WithWorkspaceDir(unlisted, project)
	for _, name := range []string{"read_file", "write_file", "web_search", "exec"} {
		if !restrictedToolAllowed(unlisted, mustSchema(t, name)) {
			t.Errorf("%s refused without the room allowlist", name)
		}
	}
	for _, name := range []string{"memory", "owner", "exec_session", "skill_manage", "browser_navigate"} {
		if restrictedToolAllowed(unlisted, mustSchema(t, name)) {
			t.Errorf("%s allowed without the room allowlist", name)
		}
	}
}

// A marked room's turn is confined end to end: file tools reach the
// project's folders only — a ".." segment or an absolute path outside
// them refuses — exec runs under the bound sandbox scope, and every tool
// outside the seven-name surface answers "tool not permitted" without
// its executor ever running.
func TestSandboxedRoomTurnIsConfined(t *testing.T) {
	project := t.TempDir()
	extra := t.TempDir()
	private := t.TempDir()
	outside := t.TempDir()
	// A symlink inside the project pointing out is the third escape
	// shape: the lexical roots admit it, and the workspace session's
	// os.Root is what refuses the resolution.
	if err := os.Symlink(outside, filepath.Join(project, "link")); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}

	store := repoworkspace.NewLocal()
	writeTool, err := toolfile.NewFileWriteTool(store, project)
	if err != nil {
		t.Fatal(err)
	}
	readTool, err := toolfile.NewFileReadTool(store, project, toolfile.MediaDeps{})
	if err != nil {
		t.Fatal(err)
	}
	execProbe := &scopeProbe{name: "exec"}
	memoryProbe := &scopeProbe{name: "memory"}
	driver := EnvironmentBundle{
		WorkspaceStore: store,
		DefaultRoot:    project,
		Tools: map[string]dservice.Tool{
			"write_file": writeTool,
			"read_file":  readTool,
			"exec":       execProbe,
			"memory":     memoryProbe,
		},
	}

	d := Deps{
		Credentials: testCredentials{},
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Config:      config.ConversationConfig{MaxTurnStep: 20},
		ToolAllowlist: func(conv *aggregate.Conversation) ([]string, bool) {
			if conv == nil || !conv.Sandboxed() {
				return nil, false
			}
			return dservice.SandboxedRoomTools, true
		},
		RoomScope: func(conv *aggregate.Conversation) (RoomScope, bool, error) {
			if conv == nil || !conv.Sandboxed() {
				return RoomScope{}, false, nil
			}
			return RoomScope{
				Rules: valueobject.AccessRules{
					Tools: []valueobject.AccessCategory{
						valueobject.AccessReadWorkspace,
						valueobject.AccessWriteWorkspace,
						valueobject.AccessNetwork,
					},
					Folders:     []string{project, extra},
					Runtimes:    []enum.Runtime{enum.RuntimeHarness},
					MemoryScope: valueobject.MemoryScopeNone,
					Guard:       valueobject.GuardRules{GuardCheckpoints: valueobject.NoGuardCheckpoints},
				},
				Sandbox: &dservice.SandboxScope{
					ReadOnly:  []string{outside},
					ReadWrite: []string{private, project, extra},
				},
			}, true, nil
		},
	}

	conv := seedRoom(t, d.Convs, "marked", "summarize the project")
	if err := conv.SetProject("p_work"); err != nil {
		t.Fatal(err)
	}
	if err := conv.SetSandboxed(); err != nil {
		t.Fatal(err)
	}
	conv.SetWorkspace(project)

	svc := &buildScriptSvc{calls: []struct{ name, input string }{
		{"write_file", `{"path":"out.txt","content":"hello"}`},
		{"write_file", `{"path":"` + filepath.Join(extra, "extra.txt") + `","content":"x"}`},
		{"write_file", `{"path":"../escape.txt","content":"x"}`},
		{"write_file", `{"path":"` + filepath.Join(outside, "pwned.txt") + `","content":"x"}`},
		{"write_file", `{"path":"link/evil.txt","content":"x"}`},
		{"read_file", `{"path":"` + secret + `"}`},
		{"exec", `{"command":"cat ` + secret + `"}`},
		{"memory", `{"action":"list"}`},
	}}
	ctx := dservice.WithExtraFolders(t.Context(), []string{extra})
	if err := d.runTurn(ctx, "marked", conv, driver, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}

	// The primary and the extra project folder both took writes.
	for _, p := range []string{filepath.Join(project, "out.txt"), filepath.Join(extra, "extra.txt")} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s was not written: %v", p, err)
		}
	}
	// The ".." escape, the absolute outside path, and the symlinked
	// directory wrote nothing.
	for _, p := range []string{
		filepath.Join(filepath.Dir(project), "escape.txt"),
		filepath.Join(outside, "pwned.txt"),
		filepath.Join(outside, "evil.txt"),
	} {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("%s escaped the project folders", p)
		}
	}

	outputs := toolOutputs(conv)
	for name, out := range outputs {
		if strings.Contains(out, "s3cret") {
			t.Fatalf("%s leaked the outside file: %q", name, out)
		}
	}
	// exec ran under the bound sandbox — confinement is the scope's job,
	// the fake runner records it the way the builder test does.
	if !execProbe.ran.Load() || !execProbe.sandboxed.Load() {
		t.Fatal("exec did not run under a bound SandboxScope")
	}
	scope, _ := execProbe.scope.Load().(dservice.SandboxScope)
	if !slices.Equal(scope.ReadWrite, []string{private, project, extra}) {
		t.Fatalf("sandbox ReadWrite = %v", scope.ReadWrite)
	}
	if execProbe.workspace.Load() != project {
		t.Fatalf("exec workspace = %v, want %s", execProbe.workspace.Load(), project)
	}
	// memory is outside the seven-name surface: refused before its
	// executor ran.
	if memoryProbe.ran.Load() {
		t.Fatal("memory executor ran inside a marked room")
	}
	if !strings.Contains(outputs["memory"], "tool not permitted") {
		t.Fatalf("memory output = %q, want the policy refusal", outputs["memory"])
	}
}

// A sandboxed automation's kept thread stays confined on every later
// path that re-enters the room: the mark hydrates from meta.json, a fork
// copies it, and the move operations the owner can reach — agent,
// fusion, project — all refuse with ErrRoomSandboxed.
func TestSandboxedRoomSurvivesAndRefusesMoves(t *testing.T) {
	repo := repoconversation.NewConversationRepository(t.TempDir())
	conv := seedRoom(t, repo, "marked", "run")
	if err := conv.SetProject("p_work"); err != nil {
		t.Fatal(err)
	}
	if err := conv.SetSandboxed(); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	loaded, err := repo.Load(t.Context(), "marked")
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.Sandboxed() {
		t.Fatal("Load lost the sandbox mark")
	}

	fork, err := loaded.Fork()
	if err != nil {
		t.Fatal(err)
	}
	if !fork.Sandboxed() {
		t.Fatal("Fork dropped the sandbox mark")
	}
	if fork.ProjectID() != "p_work" {
		t.Fatalf("Fork ProjectID = %q", fork.ProjectID())
	}
	// The stored fork keeps it too: repo.Fork writes the new room's meta
	// from the aggregate, mark included.
	if err := repo.Fork(t.Context(), "marked", fork); err != nil {
		t.Fatal(err)
	}
	storedFork, err := repo.Load(t.Context(), fork.ID())
	if err != nil {
		t.Fatal(err)
	}
	if !storedFork.Sandboxed() {
		t.Fatal("the stored fork lost the sandbox mark")
	}

	for name, move := range map[string]func() error{
		"agent":   func() error { return loaded.BindAgent("claude") },
		"fusion":  func() error { return loaded.SetFusion("fus_1") },
		"project": func() error { return loaded.SetProject("p_other") },
	} {
		if err := move(); err == nil {
			t.Fatalf("%s move on a marked room succeeded", name)
		} else if !strings.Contains(err.Error(), "sandboxed room keeps") {
			t.Fatalf("%s move error = %v, want the sandbox refusal", name, err)
		}
	}
	// Leaving the project is refused the same way — the mark pins the
	// binding the confinement was resolved from.
	if err := loaded.SetProject(""); err == nil {
		t.Fatal("unbinding the project on a marked room succeeded")
	}
}

// A sandboxed send may only continue a marked room. An existing room
// without the mark — a restore that lost it, a race, an import from
// before the mark existed — refuses the send rather than running the
// confined turn's history unconfined (#395 review).
func TestSandboxedSendRefusesAnUnmarkedRoom(t *testing.T) {
	prov, err := aggregate.NewProvider("p1", "stub", "http://unused", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	m, err := entity.NewModel("m1")
	if err != nil {
		t.Fatal(err)
	}
	prov.SetModels([]entity.Model{m})
	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	d := Deps{
		Credentials: testCredentials{},
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(t.TempDir()),
		Providers:   providers,
		Environments: map[enum.Environment]EnvironmentDriver{
			enum.EnvironmentLocal: EnvironmentBundle{DefaultRoot: t.TempDir()},
		},
		Config: config.ConversationConfig{MaxTurnStep: 4},
	}
	seedRoom(t, d.Convs, "plain", "hello")

	send := func(convID string) error {
		j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(),
			ProviderID: "p1", ModelID: "m1", Message: "hi",
			Opts: SendOptions{Sandboxed: true}}
		j.Result = make(chan error, 1)
		j.Bind(convID, nil)
		_ = j.Execute(t.Context())
		return <-j.Result
	}

	err = send("plain")
	if err == nil || apperror.As(err).Code() != "room_sandboxed" {
		t.Fatalf("sandboxed send into an unmarked room = %v, want room_sandboxed", err)
	}

	// The same send into a marked room passes the guard — it fails
	// later on the missing provider, never on the mark.
	marked := seedRoom(t, d.Convs, "marked", "hello")
	if err := marked.SetSandboxed(); err != nil {
		t.Fatal(err)
	}
	if err := d.Convs.Save(t.Context(), marked); err != nil {
		t.Fatal(err)
	}
	if err := send("marked"); err != nil && apperror.As(err).Code() == "room_sandboxed" {
		t.Fatalf("sandboxed send into a marked room = %v, want past the mark guard", err)
	}
}
