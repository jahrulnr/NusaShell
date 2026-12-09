package deliverymcp

import (
	"context"
	"encoding/json"
	"fmt"

	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

// SkillServer is the built-in read-only skill catalog server.
const SkillServer = "skill"

// SkillRuntime is the read-only skill query use case this server exposes.
type SkillRuntime interface {
	Catalog(ctx context.Context, convID string) (repository.SkillCatalog, error)
	Read(ctx context.Context, convID, name string) (appskill.RuntimeRead, error)
	ReadResource(ctx context.Context, convID, name, path string) (string, error)
}

// Skill is the "skill" server: the same effective, read-only skill catalog
// the model runtime's native skill tools serve, scoped to the calling
// thread's workspace. It exposes no proposal, ownership, move, delete, or
// write operation.
func Skill(runtime SkillRuntime) Catalog {
	return Catalog{
		Name:    SkillServer,
		Purpose: "Read this thread's effective skills and their supporting text files",
		Tools: []mcp.Tool{
			{Name: "list", Description: oneLine(`List this thread's effective skill catalog. The answer is the canonical
				catalog JSON: skill entries with name, description, path, source, and digest, plus diagnostics when
				discovery found malformed entries. Use it for discovery before reading one skill.`),
				InputSchema: schema(map[string]any{})},
			{Name: "read", Description: oneLine(`Read one named skill exactly as the effective catalog resolves it. The JSON answer
				carries name, path, directory, source, digest, and file — the full SKILL.md text, including expansion
				for a plugin skill. Read only the skill you mean to apply.`),
				InputSchema: schema(map[string]any{
					"name": str("The skill name exactly as list shows it"),
				}, "name")},
			{Name: "read_resource", Description: oneLine(`Read one UTF-8 supporting text file inside a named skill's directory.
				The path is relative to that directory; traversal, absolute paths, symlink escapes, binary files, and
				plugin command entries are refused. Use the agent's filesystem tools instead for binaries or files the
				workspace roots already let it execute or inspect.`),
				InputSchema: schema(map[string]any{
					"name": str("The skill name exactly as list shows it"),
					"path": str("Supporting file path relative to the skill directory"),
				}, "name", "path")},
		},
		Call: func(ctx context.Context, self, tool string, args json.RawMessage) (mcp.Result, error) {
			switch tool {
			case "list":
				return jsonResult(runtime.Catalog(ctx, self))
			case "read":
				var in struct {
					Name string `json:"name"`
				}
				if err := decode(args, &in); err != nil {
					return mcp.Result{}, err
				}
				return jsonResult(runtime.Read(ctx, self, in.Name))
			case "read_resource":
				var in struct {
					Name string `json:"name"`
					Path string `json:"path"`
				}
				if err := decode(args, &in); err != nil {
					return mcp.Result{}, err
				}
				text, err := runtime.ReadResource(ctx, self, in.Name, in.Path)
				if err != nil {
					return mcp.Result{}, err
				}
				return mcp.TextResult(text), nil
			}
			return mcp.Result{}, fmt.Errorf("unknown tool %q", tool)
		},
	}
}
