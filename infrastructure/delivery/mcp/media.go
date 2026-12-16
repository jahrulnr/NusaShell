package deliverymcp

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

// MediaServer is the built-in media generation server's name.
const MediaServer = "media"

// mediaModelsTool is the catalog's one read-only tool: it only reports
// which media model each role runs. The five generating tools are not
// read-only, so a worker room's read envelope excludes them.
const mediaModelsTool = "media_models"

// maxInlineImage bounds the raw bytes of one image a result inlines as an
// MCP image block (1 MiB). A larger image — and every video and audio file —
// answers with its saved path only, because the protocol carries text and
// images and nothing else.
const maxInlineImage = 1 << 20

// Media is the "media" server: the media roles' tools — media_models,
// generate_image, generate_video, speak, transcribe, and generate_music —
// for ACP rooms,
// which have no provider tool map of their own. The tools are the same
// dservice.Tool instances provider rooms run, injected by the composition
// root; this catalog only binds the call to the thread: the conversation id
// and the room's workspace directory ride the context, exactly as a
// provider turn sets them. room answers that directory for convID through
// the application's own workspace rule.
//
// A call's result is the tool's text plus one line per attachment naming
// its absolute saved path; an image/* attachment of at most 1 MiB also
// comes back inline as an image block. Any tool failure — an unassigned
// role's readable refusal included — is an error result, never a protocol
// error; only an unknown tool name is one.
func Media(tools []dservice.Tool, room func(ctx context.Context, convID string) (string, error)) Catalog {
	entries := make([]mediaEntry, 0, len(tools))
	listed := make([]mcp.Tool, 0, len(tools))
	for _, t := range tools {
		sch := t.Schema()
		mt := mcp.Tool{
			Name:        sch.Name(),
			Description: sch.Description(),
			InputSchema: sch.Parameters(),
			ReadOnly:    sch.Name() == mediaModelsTool,
		}
		entries = append(entries, mediaEntry{tool: t, mcp: mt})
		listed = append(listed, mt)
	}
	return Catalog{
		Name:    MediaServer,
		Purpose: "Generate images, video, speech, and music, and transcribe audio, on the media models assigned in Settings → Models",
		Tools:   listed,
		Call: func(ctx context.Context, convID, name string, args json.RawMessage) (mcp.Result, error) {
			var tool dservice.Tool
			for _, e := range entries {
				if e.mcp.Name == name {
					tool = e.tool
					break
				}
			}
			if tool == nil {
				return mcp.Result{}, fmt.Errorf("unknown tool %q", name)
			}
			// An ACP agent reaches the media tools through this server, never through
			// a provider turn, so the call is checked against the tool's declared
			// schema here — the same check and text a native turn gets before execution.
			if verr := tool.Schema().ValidateArguments(args); verr != nil {
				return mcp.ErrorResult(fmt.Sprintf("error: invalid %s input: %v", name, verr)), nil
			}
			dir, err := room(ctx, convID)
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			ctx = dservice.WithConversationID(ctx, convID)
			ctx = dservice.WithWorkspaceDir(ctx, dir)
			input := strings.TrimSpace(string(args))
			if input == "" {
				input = "{}"
			}
			call, err := entity.NewToolCall("call_"+rand.Text()[:12], name, input, enum.TooltypeOrigin)
			if err != nil {
				return mcp.Result{}, err
			}
			res, err := tool.Execute(ctx, call, func(string) {})
			if err != nil {
				return mcp.ErrorResult(err.Error()), nil
			}
			return mediaResult(res), nil
		},
	}
}

// mediaEntry is one injected tool beside the MCP listing built from its
// schema.
type mediaEntry struct {
	tool dservice.Tool
	mcp  mcp.Tool
}

// mediaResult renders one tool result for the wire: the tool's text, then a
// path line per attachment, then an inline image block for each small
// enough image. Progress the tool emitted is dropped — the MCP result is
// the whole answer.
func mediaResult(res dservice.ToolResult) mcp.Result {
	var text strings.Builder
	text.WriteString(res.Text)
	out := mcp.Result{Content: []mcp.Content{}}
	for _, att := range res.Attachments {
		path := savedPath(att.URI())
		if text.Len() > 0 {
			text.WriteByte('\n')
		}
		fmt.Fprintf(&text, "- %s (%s)", path, att.MediaType())
		if block, ok := inlineImage(att.MediaType(), path); ok {
			out.Content = append(out.Content, block)
		}
	}
	if text.Len() == 0 {
		text.WriteString("ok")
	}
	out.Content = append([]mcp.Content{{Type: "text", Text: text.String()}}, out.Content...)
	return out
}

// savedPath names the local file behind a file:// attachment URI; any
// other reference answers as itself, since there is no local copy to name.
func savedPath(uri string) string {
	if !strings.HasPrefix(uri, "file://") {
		return uri
	}
	return filepath.Clean(strings.TrimPrefix(uri, "file://"))
}

// inlineImage reads back a just-saved image for an inline block. Only
// image/* media at or under maxInlineImage qualifies, and only a readable
// regular file does — anything else stays path-only in the text.
func inlineImage(mediaType, path string) (mcp.Content, bool) {
	if !strings.HasPrefix(mediaType, "image/") {
		return mcp.Content{}, false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxInlineImage {
		return mcp.Content{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > maxInlineImage {
		return mcp.Content{}, false
	}
	return mcp.Content{Type: "image", Data: base64.StdEncoding.EncodeToString(raw), MimeType: mediaType}, true
}
