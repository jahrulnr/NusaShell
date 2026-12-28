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

// Skill is the "skill" server: the read-only catalog of the builtin,
// learned, and plugin skills, scoped to the calling thread's workspace.
// The ACP harness already exposes the workspace and global roots itself,
// so the runtime projects the canonical catalog down to the entries
// NusaShell contributes rather than duplicating the harness's catalog.
// It exposes no proposal, ownership, move, delete, or write operation.
func Skill(runtime SkillRuntime) Catalog {
	return Catalog{
		Name:    SkillServer,
		Purpose: "Read this thread's built-in, learned, and plugin skills and their supporting text files",
		Tools: []mcp.Tool{
			{Name: "list", ReadOnly: true, Description: oneLine(`List the built-in, learned, and plugin skills this thread can read through
				NusaShell. The answer is catalog JSON: skill entries with name, description, path, source, and
				digest, plus diagnostics when discovery found malformed entries. Workspace and global skills
				belong to the agent harness's own catalog and are not listed. Use it for discovery before
				reading one skill.`),
				InputSchema: schema(map[string]any{})},
			{Name: "read", ReadOnly: true, Description: oneLine(`Read one named skill exactly as this catalog resolves it. The JSON answer
				carries name, path, directory, source, digest, python, and file — the full SKILL.md text with plugin
				variables expanded. python is the absolute path of NusaShell's own Python, kept for skills: run
				a skill's Python scripts, and Python you write for the skill, with it instead of the system's
				python3, whatever interpreter the skill text names. It carries python-docx, openpyxl,
				python-pptx, pypdf, reportlab, pypdfium2, lxml, and Pillow, and needs no permission to use. For
				another package, install it with -m pip install --target into a temporary folder and put that
				folder on PYTHONPATH; do not install into it. A workspace or global skill name answers as unknown; that is expected, not an
				error: such a skill lives in the agent harness's own catalog, so use the harness's own skill tool
				or carry on without it. Read only the skill you mean to apply.`),
				InputSchema: schema(map[string]any{
					"name": str("The skill name exactly as list shows it"),
				}, "name")},
			{Name: "read_resource", ReadOnly: true, Description: oneLine(`Read one UTF-8 supporting text file inside a named skill's directory.
				The skill must be one this server lists; any other name answers as unknown. The path is relative to
				that directory; traversal, absolute paths, symlink escapes, binary or oversized files are refused.
				Use the agent's filesystem tools instead for binaries or files the workspace roots already let it
				execute or inspect.`),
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
