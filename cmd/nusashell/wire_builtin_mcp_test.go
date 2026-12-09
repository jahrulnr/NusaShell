package main

import (
	"context"
	"encoding/json"
	"testing"

	appskill "github.com/jahrulnr/nusashell/application/skill"
	deliverymcp "github.com/jahrulnr/nusashell/infrastructure/delivery/mcp"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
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
	names := builtinServerNames([]deliverymcp.Catalog{{Name: "memory"}, {Name: deliverymcp.SkillServer}, {Name: deliverymcp.FusionServer}})
	if len(names) != 2 || names[0] != "memory" || names[1] != deliverymcp.SkillServer {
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
	nativeRead, err := toolskill.NewReadSkillTool(store)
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
