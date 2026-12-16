package deliverymcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
	toolmcp "github.com/jahrulnr/nusashell/infrastructure/service/tool/mcp"
)

// fakeMediaTool is a dservice.Tool whose Execute records what the catalog
// bound and answers from fn.
type fakeMediaTool struct {
	schema valueobject.ToolSchema
	fn     func(ctx context.Context, call entity.ToolCall, emit dservice.ToolEmitter) (dservice.ToolResult, error)
}

func (f *fakeMediaTool) Schema() valueobject.ToolSchema { return f.schema }

func (f *fakeMediaTool) Execute(ctx context.Context, call entity.ToolCall, emit dservice.ToolEmitter) (dservice.ToolResult, error) {
	return f.fn(ctx, call, emit)
}

func mediaSchema(t *testing.T, name string) valueobject.ToolSchema {
	t.Helper()
	s, err := valueobject.NewToolSchema(name, "the "+name+" tool", json.RawMessage(`{"type":"object","properties":{}}`), true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mediaFixture(t *testing.T) ([]dservice.Tool, *map[string]any) {
	t.Helper()
	seen := map[string]any{}
	tools := []dservice.Tool{}
	for _, name := range []string{"media_models", "generate_image", "generate_video", "speak", "transcribe", "generate_music"} {
		name := name
		tools = append(tools, &fakeMediaTool{
			schema: mediaSchema(t, name),
			fn: func(ctx context.Context, call entity.ToolCall, emit dservice.ToolEmitter) (dservice.ToolResult, error) {
				seen["conv"] = dservice.ConversationID(ctx)
				seen["dir"] = dservice.WorkspaceDir(ctx)
				seen["name"] = call.Name()
				seen["input"] = call.Input()
				seen["type"] = call.Type()
				emit("progress")
				return dservice.ToolResult{Text: "ran " + name}, nil
			},
		})
	}
	return tools, &seen
}

func TestMediaCatalogListsExactlyTheProviderTools(t *testing.T) {
	tools, _ := mediaFixture(t)
	cat := Media(tools, func(context.Context, string) (string, error) { return t.TempDir(), nil })
	if cat.Name != MediaServer {
		t.Fatalf("catalog name = %q", cat.Name)
	}
	want := []string{"media_models", "generate_image", "generate_video", "speak", "transcribe", "generate_music"}
	if len(cat.Tools) != len(want) {
		t.Fatalf("tools = %v", cat.Tools)
	}
	for i, name := range want {
		mt := cat.Tools[i]
		if mt.Name != name {
			t.Fatalf("tool %d = %q, want %q", i, mt.Name, name)
		}
		if mt.Description != "the "+name+" tool" {
			t.Fatalf("%s description = %q", name, mt.Description)
		}
		if string(mt.InputSchema) != `{"type":"object","properties":{}}` {
			t.Fatalf("%s schema = %s", name, mt.InputSchema)
		}
		if got := mt.ReadOnly; got != (name == "media_models") {
			t.Fatalf("%s ReadOnly = %v", name, got)
		}
	}
}

func TestMediaCallBindsThreadAndWorkspace(t *testing.T) {
	tools, seen := mediaFixture(t)
	dir := filepath.Join(t.TempDir(), "room")
	cat := Media(tools, func(_ context.Context, convID string) (string, error) {
		if convID != "conv-1" {
			t.Fatalf("room convID = %q", convID)
		}
		return dir, nil
	})
	res, err := cat.Call(t.Context(), "conv-1", "generate_image", json.RawMessage(`{"prompt":"a cat"}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("call isError: %s", res.Text())
	}
	if (*seen)["conv"] != "conv-1" || (*seen)["dir"] != dir {
		t.Fatalf("ctx bindings = conv %v dir %v, want conv-1 %s", (*seen)["conv"], (*seen)["dir"], dir)
	}
	if (*seen)["name"] != "generate_image" || (*seen)["input"] != `{"prompt":"a cat"}` {
		t.Fatalf("call = %v %v", (*seen)["name"], (*seen)["input"])
	}
	if (*seen)["type"] != enum.TooltypeOrigin {
		t.Fatalf("call type = %v, want origin", (*seen)["type"])
	}
	if !strings.Contains(res.Text(), "ran generate_image") {
		t.Fatalf("result = %q", res.Text())
	}
}

func TestMediaCallEmptyArgumentsBecomeAnEmptyObject(t *testing.T) {
	tools, seen := mediaFixture(t)
	cat := Media(tools, func(context.Context, string) (string, error) { return t.TempDir(), nil })
	if _, err := cat.Call(t.Context(), "conv-1", "media_models", nil); err != nil {
		t.Fatal(err)
	}
	if (*seen)["input"] != "{}" {
		t.Fatalf("input = %v, want {}", (*seen)["input"])
	}
}

func TestMediaCallRoomErrorIsAnErrorResult(t *testing.T) {
	tools, _ := mediaFixture(t)
	cat := Media(tools, func(context.Context, string) (string, error) {
		return "", errors.New("conversation environment unavailable")
	})
	res, err := cat.Call(t.Context(), "conv-gone", "media_models", nil)
	if err != nil {
		t.Fatalf("room failure must not be a protocol error: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Text(), "environment unavailable") {
		t.Fatalf("result = %+v", res)
	}
}

func TestMediaCallExecuteErrorIsAnErrorResult(t *testing.T) {
	tools := []dservice.Tool{&fakeMediaTool{
		schema: mediaSchema(t, "generate_image"),
		fn: func(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
			return dservice.ToolResult{}, errors.New("no image model is set — the owner chooses one in Settings → Models")
		},
	}}
	cat := Media(tools, func(context.Context, string) (string, error) { return t.TempDir(), nil })
	res, err := cat.Call(t.Context(), "conv-1", "generate_image", json.RawMessage(`{"prompt":"x"}`))
	if err != nil {
		t.Fatalf("tool failure must not be a protocol error: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Text(), "no image model is set") {
		t.Fatalf("result = %+v", res)
	}
}

func TestMediaCallUnknownToolIsAProtocolError(t *testing.T) {
	tools, _ := mediaFixture(t)
	cat := Media(tools, func(context.Context, string) (string, error) { return t.TempDir(), nil })
	if _, err := cat.Call(t.Context(), "conv-1", "generate_hologram", nil); err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Fatalf("unknown tool = %v", err)
	}
}

// A result carries the tool's text, one saved-path line per attachment,
// and an inline image block only for an image/* file at or under 1 MiB —
// video and audio never inline, and an oversized image stays path-only.
func TestMediaResultInlinesOnlySmallImages(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, size int) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	small := write("small.png", 1024)
	big := write("big.png", maxInlineImage+1)
	video := write("clip.mp4", 2048)
	audio := write("voice.mp3", 2048)
	att := func(uri, mediaType string) valueobject.Attachment {
		a, err := valueobject.NewAttachment(uri, mediaType)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	tools := []dservice.Tool{&fakeMediaTool{
		schema: mediaSchema(t, "generate_image"),
		fn: func(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
			return dservice.ToolResult{
				Text: "made 1 image",
				Attachments: []valueobject.Attachment{
					att("file://"+small, "image/png"),
					att("file://"+big, "image/png"),
					att("file://"+video, "video/mp4"),
					att("file://"+audio, "audio/mpeg"),
				},
			}, nil
		},
	}}
	cat := Media(tools, func(context.Context, string) (string, error) { return dir, nil })
	res, err := cat.Call(t.Context(), "conv-1", "generate_image", nil)
	if err != nil || res.IsError {
		t.Fatalf("call = %+v %v", res, err)
	}
	if len(res.Content) != 2 {
		t.Fatalf("content blocks = %d, want text + one image: %+v", len(res.Content), res.Content)
	}
	text := res.Content[0]
	if text.Type != "text" {
		t.Fatalf("first block = %+v", text)
	}
	for _, p := range []string{small, big, video, audio} {
		if !strings.Contains(text.Text, "- "+p+" (") {
			t.Fatalf("text lacks saved path %s:\n%s", p, text.Text)
		}
	}
	img := res.Content[1]
	if img.Type != "image" || img.MimeType != "image/png" || img.Data == "" {
		t.Fatalf("image block = %+v", img)
	}
	raw, err := base64.StdEncoding.DecodeString(img.Data)
	if err != nil || len(raw) != 1024 {
		t.Fatalf("image bytes = %d %v", len(raw), err)
	}
}

// toolmcpTools wraps a catalog the way the model runtime does, over the
// in-process MCP connection, so a test sees the schemas a room's tool gate
// would classify.
func toolmcpTools(t *testing.T, cat Catalog) ([]dservice.Tool, error) {
	t.Helper()
	pool := toolmcp.NewPool()
	t.Cleanup(pool.Close)
	return toolmcp.Tools(t.Context(), toolmcp.Server{
		Name: cat.Name,
		Connect: func(ctx context.Context, convID string) (*mcp.Client, error) {
			return mcp.Local(ctx, cat.Server(convID), "test", "0")
		},
	}, pool, nil)
}

// The read-only declaration is what a worker room's read envelope filters
// on: wrapped into a tool schema it must mark media_models read-only and
// leave the four generating tools mutating.
func TestMediaCatalogReadOnlySurvivesTheToolWrap(t *testing.T) {
	tools, _ := mediaFixture(t)
	cat := Media(tools, func(context.Context, string) (string, error) { return t.TempDir(), nil })
	wrapped, err := toolmcpTools(t, cat)
	if err != nil {
		t.Fatal(err)
	}
	readOnly := map[string]bool{}
	for _, tool := range wrapped {
		readOnly[tool.Schema().Name()] = tool.Schema().ReadOnly()
	}
	for _, name := range []string{"media_models", "generate_image", "generate_video", "speak", "transcribe", "generate_music"} {
		if got, ok := readOnly[name]; !ok || got != (name == "media_models") {
			t.Fatalf("wrapped %s readOnly = %v (present %v)", name, got, ok)
		}
	}
}
