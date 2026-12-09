package main

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/cli/admin"
	deliverymcp "github.com/jahrulnr/nusashell/infrastructure/delivery/mcp"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
	toolmcp "github.com/jahrulnr/nusashell/infrastructure/service/tool/mcp"
)

// builtinServerNames are the built-in servers every agent session gets;
// the fusion server joins only a thread that leads a fusion.
func builtinServerNames(catalogs []deliverymcp.Catalog) []string {
	names := make([]string, 0, len(catalogs))
	for _, cat := range catalogs {
		if cat.Name != deliverymcp.FusionServer {
			names = append(names, cat.Name)
		}
	}
	return names
}

// registerBuiltinMCPTools exposes built-in MCP tools to the model runtime,
// except the skill server: that server is the ACP-facing form of a catalog
// API/provider rooms already have natively as skills and read_skill. Wrapping
// it here would duplicate the same capability under skill_* names.
func registerBuiltinMCPTools(ctx context.Context, catalogs []deliverymcp.Catalog, pool *toolmcp.Pool, outputs drepo.ToolOutput, into map[string]dservice.Tool) error {
	for _, cat := range catalogs {
		if cat.Name == deliverymcp.SkillServer {
			continue
		}
		prefix := ""
		if cat.Name == "conversation" || cat.Name == "memory" || cat.Name == "chat" || cat.Name == "board" {
			prefix = cat.Name + "_"
		}
		tools, err := toolmcp.Tools(ctx, toolmcp.Server{Name: cat.Name, Prefix: prefix,
			Connect: func(ctx context.Context, convID string) (*mcp.Client, error) {
				return mcp.Local(ctx, cat.Server(convID), admin.CLIName, version)
			}}, pool, outputs)
		if err != nil {
			return err
		}
		for _, t := range tools {
			into[t.Schema().Name()] = t
		}
	}
	return nil
}
