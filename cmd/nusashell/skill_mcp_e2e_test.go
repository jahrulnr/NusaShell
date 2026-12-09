package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	httpmcp "github.com/jahrulnr/nusashell/infrastructure/delivery/http/mcp"
	deliverymcp "github.com/jahrulnr/nusashell/infrastructure/delivery/mcp"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	serviceagent "github.com/jahrulnr/nusashell/infrastructure/service/agent"
)

var (
	skillE2EOnce sync.Once
	skillE2EBin  struct{ nusashell, fake string }
	skillE2EErr  error
)

func skillE2EBinaries(t *testing.T) (string, string) {
	t.Helper()
	skillE2EOnce.Do(func() {
		dir, err := os.MkdirTemp("", "skill-mcp-e2e-")
		if err != nil {
			skillE2EErr = err
			return
		}
		suffix := ""
		if goruntime.GOOS == "windows" {
			suffix = ".exe"
		}
		skillE2EBin.nusashell = filepath.Join(dir, "nusashell"+suffix)
		skillE2EBin.fake = filepath.Join(dir, "fake-acp"+suffix)
		repo, err := filepath.Abs("../..")
		if err != nil {
			skillE2EErr = err
			return
		}
		for _, build := range []struct{ out, pkg string }{{skillE2EBin.nusashell, "./cmd/nusashell"}, {skillE2EBin.fake, "./cmd/fake-acp-agent"}} {
			cmd := exec.Command("go", "build", "-o", build.out, build.pkg)
			cmd.Dir = repo
			if _, err := cmd.CombinedOutput(); err != nil {
				skillE2EErr = err
				return
			}
		}
	})
	if skillE2EErr != nil {
		t.Fatal(skillE2EErr)
	}
	return skillE2EBin.nusashell, skillE2EBin.fake
}

func writeE2ESkill(t *testing.T, root, name, description, body string) {
	t.Helper()
	path := filepath.Join(root, name, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	text := "---\nname: " + name + "\ndescription: " + description + "\n---\n" + body
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func skillE2ETurn(t *testing.T, rt *serviceagent.Runtime, in *dservice.AgentPrompt, text string) string {
	t.Helper()
	user, err := entity.NewMessage(enum.RoleUser, text)
	if err != nil {
		t.Fatal(err)
	}
	in.Conversation.Append(user)
	in.Input = user
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, *in, nil, nil); err != nil {
		t.Fatal(err)
	}
	return in.Conversation.Last().Content()
}

func mcpPayload(t *testing.T, reply, prefix string) string {
	t.Helper()
	if !strings.HasPrefix(reply, prefix) || !strings.HasSuffix(reply, " (images: 0)") {
		t.Fatalf("reply = %q, want prefix %q", reply, prefix)
	}
	return strings.TrimSuffix(strings.TrimPrefix(reply, prefix), " (images: 0)")
}

// The full relay path: the fake ACP agent receives `skill` in session/new,
// starts the real nusashell binary as `mcp run skill`, and its calls cross
// the real HTTP grant boundary into the canonical workspace-scoped catalog.
func TestSkillMCPFakeACPEndToEnd(t *testing.T) {
	nusashellBin, fakeBin := skillE2EBinaries(t)
	base := t.TempDir()
	home, learned, builtin := filepath.Join(base, "home"), filepath.Join(base, "learned"), filepath.Join(base, "builtin")
	workspace := filepath.Join(base, "workspace")
	writeE2ESkill(t, builtin, "demo", "builtin demo", "builtin body")
	writeE2ESkill(t, filepath.Join(home, ".agents", "skills"), "demo", "global demo", "global body")
	writeE2ESkill(t, filepath.Join(workspace, ".agents", "skills"), "demo", "workspace demo", "workspace body")
	writeE2ESkill(t, learned, "learned-only", "learned demo", "learned body")
	note := filepath.Join(workspace, ".agents", "skills", "demo", "refs", "note.txt")
	if err := os.MkdirAll(filepath.Dir(note), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(note, []byte("workspace supporting text\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	pluginRoot := filepath.Join(base, "plugin")
	pluginSkill := filepath.Join(pluginRoot, "skills", "helper")
	if err := os.MkdirAll(pluginSkill, 0o755); err != nil {
		t.Fatal(err)
	}
	pluginRaw := "---\nname: helper\ndescription: plugin helper\n---\nRun ${CLAUDE_PLUGIN_ROOT}/bin/help and keep ${PLUGIN_DATA}/state.\n"
	if err := os.WriteFile(filepath.Join(pluginSkill, "SKILL.md"), []byte(pluginRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	vars := valueobject.PluginVars{Root: pluginRoot, Data: filepath.Join(base, "plugin-data")}
	store := reposkill.NewLocal(home, learned, builtin, func(context.Context) ([]drepo.PluginSkillDir, error) {
		return []drepo.PluginSkillDir{{Plugin: "demo", Dir: filepath.Join(pluginRoot, "skills"), Vars: vars}}, nil
	})

	conv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	conv.SetWorkspace(workspace)
	convs := repoconversation.NewConversationRepository(filepath.Join(base, "conversations"))
	if err := convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	fallback := filepath.Join(base, "fallback")
	app := appconversation.New(convs, nil, map[enum.Environment]appjob.EnvironmentDriver{
		enum.EnvironmentLocal: appjob.EnvironmentBundle{WorkspaceStore: repoworkspace.NewLocal(), DefaultRoot: fallback},
	}, config.Config{}, repoconfig.NewLocal(), filepath.Join(base, "config.json"), nil, nil)
	t.Cleanup(func() { app.Shutdown(context.Background()) })
	runtimeUse, err := appskill.NewRuntime(appskill.RuntimeDeps{Workspace: app, Catalog: store, Resources: store})
	if err != nil {
		t.Fatal(err)
	}
	catalog := deliverymcp.Skill(runtimeUse)
	grants := deliverymcp.NewGrants()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	httpmcp.Register(router.Group("/api"), httpmcp.Deps{Grants: grants, Catalogs: []deliverymcp.Catalog{catalog}})
	httpServer := httptest.NewServer(router)
	defer httpServer.Close()

	agent, err := aggregate.NewAgent("fake-skill-e2e", "Fake", fakeBin, nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	trace := filepath.Join(base, "fake-acp.trace")
	if err := agent.SetEnv(map[string]string{"FAKE_ACP_SYSTEM_PROMPT": "1", "FAKE_ACP_TRACE_SESSION_PROMPT": "1", "FAKE_ACP_TRACE": trace}); err != nil {
		t.Fatal(err)
	}
	if err := conv.BindAgent(agent.ID()); err != nil {
		t.Fatal(err)
	}
	rt := serviceagent.New(serviceagent.Options{ClientName: "nusashell-skill-e2e", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	launch := deliverymcp.Launch{Exec: nusashellBin, URL: httpServer.URL, Grants: grants, Servers: []string{"skill"}}
	in := dservice.AgentPrompt{Agent: &agent, Conversation: conv, Workspace: workspace, MCPServers: launch.For(conv.ID())}

	listReply := skillE2ETurn(t, rt, &in, "mcp-call skill list")
	listJSON := mcpPayload(t, listReply, "mcp result: ")
	var canonical drepo.SkillCatalog
	if err := json.Unmarshal([]byte(listJSON), &canonical); err != nil {
		t.Fatalf("list JSON: %v\n%s", err, listJSON)
	}
	byName := map[string]string{}
	for _, skill := range canonical.Skills {
		byName[skill.Name] = skill.Source
	}
	if byName["demo"] != "workspace" || byName["learned-only"] != "nusashell" || byName["demo:helper"] != "plugin" {
		t.Fatalf("effective catalog = %v in %s", byName, listJSON)
	}

	_, directPlugin, err := store.Read(t.Context(), workspace, "demo:helper")
	if err != nil {
		t.Fatal(err)
	}
	readReply := skillE2ETurn(t, rt, &in, `mcp-call skill read {"name":"demo:helper"}`)
	var readBody struct {
		Name, Path, Directory, Source, Digest, File string
	}
	if err := json.Unmarshal([]byte(mcpPayload(t, readReply, "mcp result: ")), &readBody); err != nil {
		t.Fatal(err)
	}
	if readBody.Name != "demo:helper" || readBody.File != directPlugin || strings.Contains(readBody.File, "${CLAUDE_PLUGIN_ROOT}") {
		t.Fatalf("plugin read = %+v, want exact expanded repository body", readBody)
	}

	resourceReply := skillE2ETurn(t, rt, &in, `mcp-call skill read_resource {"name":"demo","path":"refs/note.txt"}`)
	if got := mcpPayload(t, resourceReply, "mcp result: "); got != "workspace supporting text\n" {
		t.Fatalf("resource = %q", got)
	}
	traversalReply := skillE2ETurn(t, rt, &in, `mcp-call skill read_resource {"name":"demo","path":"../escape.txt"}`)
	if payload := mcpPayload(t, traversalReply, "mcp error: "); !strings.Contains(payload, "must not contain ..") {
		t.Fatalf("traversal payload = %q", payload)
	}

	rawTrace, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawTrace), "lifecycle session/new") || !strings.Contains(string(rawTrace), `"name":"skill"`) || !strings.Contains(string(rawTrace), `"mcp","run","skill"`) {
		t.Fatalf("session trace does not carry skill through the real launch: %s", rawTrace)
	}
	if dir := os.Getenv("SKILL_MCP_E2E_ARTIFACT_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		redactedTrace := strings.ReplaceAll(string(rawTrace), grants.Token(conv.ID()), "<redacted-thread-token>")
		artifact := "fake ACP trace\n================\n" + redactedTrace +
			"\nskill list through relay\n========================\n" + listJSON +
			"\n\nplugin read direct repository body\n==================================\n" + directPlugin +
			"\n\nread_resource success\n=====================\n" + mcpPayload(t, resourceReply, "mcp result: ") +
			"\n\nread_resource traversal rejection\n=================================\n" + mcpPayload(t, traversalReply, "mcp error: ") + "\n"
		if err := os.WriteFile(filepath.Join(dir, "skill-mcp-e2e-evidence.txt"), []byte(artifact), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("evidence artifact: %s", filepath.Join(dir, "skill-mcp-e2e-evidence.txt"))
	}
	t.Logf("fake ACP trace: %s", trace)
	t.Logf("catalog evidence: %s", listJSON)
}
