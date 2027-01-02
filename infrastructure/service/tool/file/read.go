package toolfile

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/media"
)

// FileReadTool reads a text file under the turn's workspace, or one an
// absolute path names elsewhere — the constructor carries the schema and
// validates the default root; Execute resolves the call input through the
// injected workspace repository, whose local implementation confines
// symlink traversal from whatever folder the call opened.
type FileReadTool struct {
	dir    string
	store  drepo.Workspace
	route  mediaRoute
	schema valueobject.ToolSchema
}

// NewFileReadTool binds the tool's default root: a relative path resolves
// inside it, an absolute path anchors where it lives. A turn-scoped
// workspace dir overrides it per call. media is what a payload that turns out
// not to be text needs — read_file routes it exactly as read_media would.
func NewFileReadTool(store drepo.Workspace, root string, media MediaDeps) (service.Tool, error) {
	abs, err := checkDir(store, root)
	if err != nil {
		return nil, err
	}
	schema, err := valueobject.NewToolSchema(
		"read_file",
		"Read a UTF-8 text file relative to the workspace root. A file too long for one answer comes back a page at a time: the answer ends with the lines shown and the offset to continue from.",
		json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Path relative to the workspace root, an absolute path anywhere on disk, or ~/… for the owner's home"},"offset":{"type":"integer","description":"First line to read, 1-based (default 1)"},"limit":{"type":"integer","description":"Most lines to read (default: as many as fit)"}},"required":["path"]}`),
		true,
		enum.ToolPermissionAgent,
	)
	if err != nil {
		return nil, err
	}
	return &FileReadTool{dir: abs, store: store, route: mediaRoute{workspace: store, root: abs, media: media}, schema: schema}, nil
}

func (tool *FileReadTool) Schema() valueobject.ToolSchema {
	return tool.schema
}

// readFileMax bounds what one call loads to page through: a larger file
// is a job for exec (sed -n, head, tail).
const readFileMax = 16 << 20

func (tool *FileReadTool) Execute(ctx context.Context, call entity.ToolCall, _ service.ToolEmitter) (result service.ToolResult, retErr error) {
	if err := ctx.Err(); err != nil {
		return service.ToolResult{}, err
	}
	var input struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(call.Input()), &input); err != nil {
		return service.ToolResult{}, fmt.Errorf("invalid read_file input: %w", err)
	}
	// A room attachment the turn's reader recognizes answers from memory:
	// its bytes were verified by the provider, so no workspace session is
	// opened for them. An unmatched or relative path falls through to the
	// ordinary route unchanged.
	paths := tool.store.Paths()
	expanded, err := paths.Expand(ctx, input.Path)
	if err != nil {
		return service.ToolResult{}, err
	}
	var f io.Reader
	var size int64
	var uri string
	if paths.IsAbs(expanded) {
		if reader, ok := service.RoomAttachmentReaderFrom(ctx); ok {
			data, attachmentURI, matched, err := reader.ReadRoomAttachment(ctx, expanded)
			if err != nil {
				return service.ToolResult{}, err
			}
			if matched {
				f = bytes.NewReader(data)
				size = int64(len(data))
				uri = attachmentURI
			}
		}
	}
	if f == nil {
		// placeOf answers the folder and the relative name inside its root.
		_, rel, root, err := placeOf(ctx, tool.store, tool.dir, input.Path)
		if err != nil {
			return service.ToolResult{}, err
		}
		defer func() {
			if closeErr := root.Close(); retErr == nil {
				retErr = closeErr
			}
		}()
		opened, info, err := root.OpenRegular(rel)
		if err != nil {
			return service.ToolResult{}, err
		}
		defer func() {
			if closeErr := opened.Close(); retErr == nil {
				retErr = closeErr
			}
		}()
		f, size, uri = opened, info.Size(), root.AttachmentURI(rel)
	}
	// Sniff the same window read_media uses before loading the rest: a
	// payload that is not text belongs to the media route whatever its size
	// (its caps differ per modality), and read_file owes the caller the same
	// answer read_media would give instead of an error naming another tool.
	prefix := make([]byte, 512)
	n, err := io.ReadFull(f, prefix)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return service.ToolResult{}, err
	}
	prefix = prefix[:n]
	if top, _, _ := strings.Cut(media.SniffMediaType(prefix, input.Path), "/"); top != "text" {
		// The payload is routed from the handle already open and sniffed here:
		// one read decides and hands over, so a path is never resolved twice and
		// the bytes judged are the bytes served.
		return tool.route.attachOrReadOpen(ctx, call, input.Path, uri, f, size, prefix)
	}
	if size > readFileMax {
		return service.ToolResult{}, fmt.Errorf("%q is too large to page through (%d bytes > %d MiB) — read parts of it with exec (sed -n, head, tail)", input.Path, size, readFileMax>>20)
	}
	rest, err := io.ReadAll(io.LimitReader(f, readFileMax+1-int64(len(prefix))))
	if err != nil {
		return service.ToolResult{}, err
	}
	data := append(append([]byte{}, prefix...), rest...)
	if len(data) > readFileMax {
		return service.ToolResult{}, fmt.Errorf("%q is too large to page through (> %d MiB)", input.Path, readFileMax>>20)
	}
	// Text-sniffed but invalid UTF-8 (Latin-1, UTF-16 without BOM, …)
	// reaches the model as replacement characters — the provider JSON
	// encoder swaps bad bytes for U+FFFD without saying so.
	if !utf8.Valid(data) {
		return service.ToolResult{}, fmt.Errorf("%q is not valid UTF-8 — convert it first (e.g. iconv via exec)", input.Path)
	}
	text, err := readPage(string(data), max(input.Offset, 1), input.Limit, call.OutputBudget())
	if err != nil {
		return service.ToolResult{}, fmt.Errorf("%q: %w", input.Path, err)
	}
	return service.ToolResult{Text: text}, nil
}

// readPage answers lines offset… of text (1-based), at most limit of them
// when limit is positive, as many whole lines as fit budget bytes. A
// whole file answers as it is; a part ends with a note naming the lines
// shown and the offset to continue from, so the model pages instead of
// receiving a middle-truncated document. A single line longer than the
// budget is cut, and the note says so.
func readPage(text string, offset, limit, budget int) (string, error) {
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	total := len(lines)
	if offset == 1 && (limit <= 0 || limit >= total) && len(text) <= budget {
		return text, nil
	}
	if offset > total {
		return "", fmt.Errorf("offset %d is past the end (%d lines)", offset, total)
	}
	const noteRoom = 160
	room := max(budget-noteRoom, 1)
	var b strings.Builder
	end := offset - 1
	cut := false
	for end < total && (limit <= 0 || end-offset+1 < limit) {
		line := lines[end]
		if b.Len()+len(line) > room {
			if b.Len() == 0 {
				// Cut on a rune boundary.
				n := room
				for n > 0 && !utf8.RuneStart(line[n]) {
					n--
				}
				line = line[:n]
				cut = true
				b.WriteString(line)
				end++
			}
			break
		}
		b.WriteString(line)
		end++
	}
	out := b.String()
	if !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	note := fmt.Sprintf("\n[read_file: lines %d-%d of %d", offset, end, total)
	if cut {
		note += "; line " + fmt.Sprint(end) + " is cut — read it with exec"
	}
	if end < total {
		note += fmt.Sprintf(". Continue with offset=%d", end+1)
	}
	return out + note + "]", nil
}
