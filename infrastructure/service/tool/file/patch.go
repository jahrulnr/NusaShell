package toolfile

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// FilePatchTool rewrites a text file under the turn's workspace, or one an
// absolute path names elsewhere, by literal search/replace — deliberately
// not unified diff: diff grammars are fragile for models, and exact-match
// anchoring either matches or fails, forcing a re-read instead of a fuzzy
// guess.
type FilePatchTool struct {
	dir    string
	store  drepo.Workspace
	schema valueobject.ToolSchema
}

// NewFilePatchTool binds the tool's default root: a relative path resolves
// inside it — os.Root confines traversal and symlink escapes alike — while
// an absolute path anchors where it lives. A turn-scoped workspace dir
// overrides it per call.
func NewFilePatchTool(store drepo.Workspace, root string) (service.Tool, error) {
	abs, err := checkDir(store, root)
	if err != nil {
		return nil, err
	}
	schema, err := valueobject.NewToolSchema(
		"apply_patch",
		"Replace an exact string in a UTF-8 text file relative to the workspace root.",
		json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Path relative to the workspace root, an absolute path anywhere on disk, or ~/… for the owner's home"},"old_string":{"type":"string","description":"Exact text to find; may span multiple lines"},"new_string":{"type":"string","description":"Replacement text; empty deletes old_string"},"replace_all":{"type":"boolean","description":"Replace every occurrence instead of requiring a unique match (default false)"}},"required":["path","old_string","new_string"]}`),
		true,
		enum.ToolPermissionAgent,
	)
	if err != nil {
		return nil, err
	}
	return &FilePatchTool{dir: abs, store: store, schema: schema}, nil
}

func (tool *FilePatchTool) Schema() valueobject.ToolSchema {
	return tool.schema
}

func (tool *FilePatchTool) Execute(ctx context.Context, call entity.ToolCall, _ service.ToolEmitter) (service.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return service.ToolResult{}, err
	}
	var input struct {
		Path       string `json:"path"`
		OldString  string `json:"old_string"`
		NewString  string `json:"new_string"`
		ReplaceAll bool   `json:"replace_all"`
	}
	if err := json.Unmarshal([]byte(call.Input()), &input); err != nil {
		return service.ToolResult{}, fmt.Errorf("invalid apply_patch input: %w", err)
	}
	// An empty anchor would match between every byte — nonsense, not a delete.
	if input.OldString == "" {
		return service.ToolResult{}, fmt.Errorf("old_string must not be empty")
	}
	root, rel, err := callRoot(ctx, tool.store, tool.dir, input.Path)
	if err != nil {
		return service.ToolResult{}, err
	}
	defer root.Close()
	f, info, err := root.OpenRegular(rel)
	if err != nil {
		return service.ToolResult{}, err
	}
	defer f.Close()
	// Patching loads the whole file into memory; files larger than 4 MiB
	// belong to exec/sed, not an in-memory edit tool.
	if info.Size() > 4<<20 {
		return service.ToolResult{}, fmt.Errorf("%q is too large to patch (%d bytes > 4 MiB)", input.Path, info.Size())
	}
	data, err := io.ReadAll(io.LimitReader(f, (4<<20)+1))
	if err != nil {
		return service.ToolResult{}, err
	}
	if len(data) > 4<<20 {
		return service.ToolResult{}, fmt.Errorf("%q is too large to patch (> 4 MiB)", input.Path)
	}
	if err := f.Close(); err != nil {
		return service.ToolResult{}, err
	}
	content := string(data)
	count := strings.Count(content, input.OldString)
	if count == 0 && strings.Contains(content, "\r\n") && strings.Contains(input.OldString, "\n") && !strings.Contains(input.OldString, "\r") {
		// A file with CRLF line endings reads back to the model as plain
		// lines, so its anchor carries LF. Match it in the file's own
		// endings and write the replacement in them too — the same text,
		// not a fuzzy guess.
		crlf := strings.NewReplacer("\r\n", "\r\n", "\n", "\r\n")
		if n := strings.Count(content, crlf.Replace(input.OldString)); n > 0 {
			input.OldString, input.NewString, count = crlf.Replace(input.OldString), crlf.Replace(input.NewString), n
		}
	}
	if count == 0 {
		// No fuzzy matching — the model must re-read and anchor on
		// text that is actually there.
		return service.ToolResult{}, fmt.Errorf("old_string not found in %q — read the file again and copy the text exactly, whitespace and indentation included", input.Path)
	}
	if count > 1 && !input.ReplaceAll {
		return service.ToolResult{}, fmt.Errorf("old_string matches %d places in %q; add surrounding context or set replace_all", count, input.Path)
	}
	if input.ReplaceAll {
		content = strings.ReplaceAll(content, input.OldString, input.NewString)
	} else {
		content = strings.Replace(content, input.OldString, input.NewString, 1)
	}
	// Write through the root with the recorded mode — WriteFile only
	// applies perm on create, so an existing file keeps its bits anyway.
	if err := root.WriteFile(rel, []byte(content), info.Mode().Perm()); err != nil {
		return service.ToolResult{}, err
	}
	// The page watch may open the file at turn's end.
	if w := service.AgentPageWatchFrom(ctx); w != nil {
		w.ReportFile(input.Path)
	}
	occurrence := "occurrences"
	if count == 1 {
		occurrence = "occurrence"
	}
	return service.ToolResult{Text: fmt.Sprintf("patched %s (%d %s)", input.Path, count, occurrence)}, nil
}
