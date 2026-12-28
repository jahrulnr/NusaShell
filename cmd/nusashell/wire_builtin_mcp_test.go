package main

import (
	"context"
	"encoding/json"
	"testing"

	appskill "github.com/jahrulnr/nusashell/application/skill"
	deliverymcp "github.com/jahrulnr/nusashell/infrastructure/delivery/mcp"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
	toolmcp "github.com/jahrulnr/nusashell/infrastructure/service/tool/mcp"
	toolskill "github.com/jahrulnr/nusashell/infrastructure/service/tool/skill"
)

type builtinSkillRuntime struct{}

func (builtinSkillRuntime) Catalog(context.Context, string) (repository.SkillCatalog, error) {
	return repository.SkillCatalog{}, nil
}
func (builtinSkillRuntime) Read(context.Context, string, string) (appskill.RuntimeRead, error) {
	return appskill.RuntimeRead{}, nil
}
func (builtinSkillRuntime) ReadResource(context.Context, string, string, string) (string, error) {
	return "", nil
}

func TestBuiltinServerNamesIncludeSkillAndKeepFusionConditional(t *testing.T) {
	names := builtinServerNames([]deliverymcp.Catalog{{Name: "memory"}, {Name: deliverymcp.SkillServer}, {Name: deliverymcp.MediaServer}, {Name: deliverymcp.FusionServer}})
	if len(names) != 3 || names[0] != "memory" || names[1] != deliverymcp.SkillServer || names[2] != deliverymcp.MediaServer {
		t.Fatalf("server names = %v", names)
	}
}

// API/provider rooms already carry the canonical skills and read_skill tools;
// the ACP-only skill server must not duplicate them as MCP wrappers.
func TestBuiltinMCPToolWrappingOmitsTheSkillServer(t *testing.T) {
	store := reposkill.NewLocal(t.TempDir(), t.TempDir(), t.TempDir(), nil)
	nativeCatalog, err := toolskill.NewSkillsTool(store)
	if err != nil {
		t.Fatal(err)
	}
	nativeRead, err := toolskill.NewReadSkillTool(store, "/data/runtimes/bin/nusashell-python")
	if err != nil {
		t.Fatal(err)
	}
	into := map[string]dservice.Tool{
		"skills":     nativeCatalog,
		"read_skill": nativeRead,
	}
	memoryLike := deliverymcp.Catalog{
		Name:  "memory",
		Tools: []mcp.Tool{{Name: "recall", InputSchema: json.RawMessage(`{"type":"object","properties":{}}`)}},
		Call: func(context.Context, string, string, json.RawMessage) (mcp.Result, error) {
			return mcp.TextResult(""), nil
		},
	}
	catalogs := []deliverymcp.Catalog{memoryLike, deliverymcp.Skill(builtinSkillRuntime{})}
	if err := registerBuiltinMCPTools(t.Context(), catalogs, toolmcp.NewPool(), nil, into); err != nil {
		t.Fatal(err)
	}
	if _, ok := into["memory_recall"]; !ok {
		t.Fatalf("memory wrapper missing: %v", into)
	}
	for _, name := range []string{"skill_list", "skill_read", "skill_read_resource", "list", "read", "read_resource"} {
		if _, ok := into[name]; ok {
			t.Fatalf("duplicate ACP skill wrapper %q registered", name)
		}
	}
	if into["skills"] != nativeCatalog || into["read_skill"] != nativeRead {
		t.Fatal("canonical native skill tools were replaced by MCP wrappers")
	}
	if got := into["skills"].Schema().Permission(); got != enum.ToolPermissionGeneral {
		t.Fatalf("skills permission = %v", got)
	}
	if got := into["read_skill"].Schema().Permission(); got != enum.ToolPermissionAgent {
		t.Fatalf("read_skill permission = %v", got)
	}
}

// nativeTool is a stand-in for the provider room's own media tool: only its
// schema matters — the media catalog must never wrap over it.
type nativeTool struct{ schema valueobject.ToolSchema }

func (t nativeTool) Schema() valueobject.ToolSchema { return t.schema }
func (t nativeTool) Execute(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
	return dservice.ToolResult{}, nil
}

func nativeMediaSchema(t *testing.T, name string) valueobject.ToolSchema {
	t.Helper()
	s, err := valueobject.NewToolSchema(name, "native "+name, json.RawMessage(`{"type":"object"}`), true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Provider rooms already carry the media role tools natively; the ACP-facing
// media catalog must not wrap them into the same unprefixed names and
// overwrite the native entries.
func TestBuiltinMCPToolWrappingOmitsTheMediaServer(t *testing.T) {
	into := map[string]dservice.Tool{}
	var natives []dservice.Tool
	for _, name := range []string{"media_models", "generate_image", "generate_video", "speak", "transcribe"} {
		tool := &nativeTool{schema: nativeMediaSchema(t, name)}
		natives = append(natives, tool)
		into[name] = tool
	}
	// The catalog is served the same tool instances provider rooms run;
	// registration must leave the native entries untouched.
	catalogs := []deliverymcp.Catalog{deliverymcp.Media(natives, func(context.Context, string) (string, error) { return "", nil })}
	if err := registerBuiltinMCPTools(t.Context(), catalogs, toolmcp.NewPool(), nil, into); err != nil {
		t.Fatal(err)
	}
	for _, want := range natives {
		name := want.Schema().Name()
		if into[name] != want {
			t.Fatalf("%s was replaced by an MCP wrapper", name)
		}
	}
}
