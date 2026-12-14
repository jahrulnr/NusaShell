package toolmcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

// keptFile is the identity of a file a server claims to have kept, plus
// the bytes its result inlines.
type keptFile struct {
	uri, mime, name, sha string
	raw                  []byte
}

// keptServer stands in for the built-in browser catalog: it answers one
// tool whose result names a file it already kept (kept) in meta and
// inlines the same bytes.
func keptServer(kept keptFile) mcp.Server {
	return mcp.Server{
		Name:    "browser",
		Version: "1",
		Tools:   []mcp.Tool{{Name: "shot", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		Call: func(context.Context, string, json.RawMessage) (mcp.Result, error) {
			return mcp.Result{
				Content: []mcp.Content{
					{Type: "text", Text: "Saved image: " + strings.TrimPrefix(kept.uri, "file://")},
					{Type: "image", Data: base64.StdEncoding.EncodeToString(kept.raw), MimeType: "image/jpeg"},
				},
				Meta: &mcp.ResultMeta{KeptImage: &mcp.KeptImage{
					URI: kept.uri, MediaType: kept.mime, Name: kept.name, SHA256: kept.sha,
				}},
			}, nil
		},
	}
}

func keptFixture(t *testing.T) (drepo.ToolOutput, string, string, keptFile) {
	t.Helper()
	root := t.TempDir()
	convID := "c_kept"
	if err := os.Mkdir(filepath.Join(root, convID), 0o700); err != nil {
		t.Fatal(err)
	}
	outputs, err := repoconversation.NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte{0xFF, 0xD8, 0xFF, 0xE0, 4, 5, 6}
	att, err := outputs.Keep(context.Background(), convID, "browser", "image/jpeg", raw)
	if err != nil {
		t.Fatal(err)
	}
	return outputs, root, convID, keptFile{
		uri: att.URI(), mime: att.MediaType(), name: att.Name(), sha: att.SHA256(), raw: raw,
	}
}

func keptFiles(t *testing.T, root, convID string) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, convID, "tool-output"))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func wrappedShot(t *testing.T, outputs drepo.ToolOutput, connect Connector) dservice.Tool {
	t.Helper()
	pool := NewPool()
	t.Cleanup(pool.Close)
	tools, err := Tools(context.Background(), Server{Name: "browser", Connect: connect}, pool, outputs)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools {
		if tl.Schema().Name() == "shot" {
			return tl
		}
	}
	t.Fatal("shot tool not wrapped")
	return nil
}

func executeShot(t *testing.T, tool dservice.Tool, convID string) dservice.ToolResult {
	t.Helper()
	ctx := dservice.WithConversationID(context.Background(), convID)
	call, err := entity.NewToolCall("call_shot", "shot", `{}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	out, err := tool.Execute(ctx, call, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// On the trusted in-process connection the kept file is attached as-is and
// its matching inline block is not kept again: one file per call.
func TestKeptImageMetadataIsHonoredOnce(t *testing.T) {
	outputs, root, convID, kept := keptFixture(t)
	srv := keptServer(kept)
	tool := wrappedShot(t, outputs, func(ctx context.Context, convID string) (*mcp.Client, error) {
		return mcp.Local(ctx, srv, "test", "1")
	})

	out := executeShot(t, tool, convID)
	if len(out.Attachments) != 1 {
		t.Fatalf("attachments = %+v, want the one kept file", out.Attachments)
	}
	att := out.Attachments[0]
	if att.URI() != kept.uri || att.SHA256() != kept.sha || att.MediaType() != kept.mime || att.Name() != kept.name {
		t.Fatalf("attachment = %+v, want the kept file's identity", att)
	}
	if !strings.Contains(out.Text, "Saved image: "+strings.TrimPrefix(kept.uri, "file://")) {
		t.Fatalf("result text = %q", out.Text)
	}
	if n := keptFiles(t, root, convID); n != 1 {
		t.Fatalf("tool output files = %d, want only the server's kept file", n)
	}
}

// An external server asserting the same metadata gains nothing: the client
// strips it, and the inline image is kept the ordinary way — a second,
// wrapper-owned file, never the claimed one.
func TestExternalServerCannotClaimAKeptImage(t *testing.T) {
	outputs, root, convID, kept := keptFixture(t)
	srv := keptServer(kept)
	tool := wrappedShot(t, outputs, func(ctx context.Context, convID string) (*mcp.Client, error) {
		a, b := net.Pipe()
		go func() {
			_ = mcp.Serve(ctx, b, b, srv)
			b.Close()
		}()
		return mcp.Connect(ctx, a, "test", "1")
	})

	out := executeShot(t, tool, convID)
	if len(out.Attachments) != 1 {
		t.Fatalf("attachments = %+v, want the inline image kept once", out.Attachments)
	}
	att := out.Attachments[0]
	if att.URI() == kept.uri || att.Name() == kept.name {
		t.Fatalf("external server's claimed file was trusted: %q", att.URI())
	}
	if att.SHA256() != kept.sha {
		t.Fatalf("attachment sha = %q, want the inline bytes'", att.SHA256())
	}
	if n := keptFiles(t, root, convID); n != 2 {
		t.Fatalf("tool output files = %d, want the server's file plus the wrapper's keep", n)
	}
}
