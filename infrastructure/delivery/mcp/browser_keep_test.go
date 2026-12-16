package deliverymcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appbrowser "github.com/jahrulnr/nusashell/application/browser"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
	toolmcp "github.com/jahrulnr/nusashell/infrastructure/service/tool/mcp"
)

// shotBrowser is a dservice.Browser whose one session answers a fixed
// screenshot; Tabs stays empty so the catalog adds no tab line.
type shotBrowser struct {
	dservice.Browser
	session *shotSession
}

func (b shotBrowser) Open(context.Context, string) (dservice.BrowserSession, error) {
	return b.session, nil
}
func (shotBrowser) OnLogin(func(dservice.BrowserLoginCapture)) {}
func (shotBrowser) Tabs(string) []dservice.BrowserTab          { return nil }

// shotSession answers Screenshot/Snapshot/Page from its fields; every
// other session method stays unreachable through the embedded nil port.
type shotSession struct {
	dservice.BrowserSession
	shot    []byte
	shotErr error
	snap    string
}

func (s *shotSession) Screenshot(context.Context) ([]byte, error) { return s.shot, s.shotErr }
func (s *shotSession) Snapshot(context.Context) (string, error)   { return s.snap, nil }
func (s *shotSession) Page() dservice.BrowserPage {
	return dservice.BrowserPage{URL: "https://example.com/", Title: "Example", Width: 800, Height: 600}
}

// shotFixture wires the real tool-output repository under a temp storage
// root with one conversation directory, and the browser app on top of it.
func shotFixture(t *testing.T, shot []byte, shotErr error) (*appbrowser.App, drepo.ToolOutput, string, string) {
	t.Helper()
	root := t.TempDir()
	convID := "c_shot"
	if err := os.Mkdir(filepath.Join(root, convID), 0o700); err != nil {
		t.Fatal(err)
	}
	outputs, err := repoconversation.NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	app := appbrowser.New(shotBrowser{session: &shotSession{shot: shot, shotErr: shotErr, snap: "page tree"}}, nil, nil, nil, nil)
	app.UseToolOutputs(outputs)
	return app, outputs, root, convID
}

func keptFiles(t *testing.T, root, convID string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, convID, "tool-output"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func imageBlocks(res mcp.Result) []mcp.Content {
	var out []mcp.Content
	for _, c := range res.Content {
		if c.Type == "image" {
			out = append(out, c)
		}
	}
	return out
}

func keptImageMeta(t *testing.T, res mcp.Result) *mcp.KeptImage {
	t.Helper()
	if res.Meta == nil || res.Meta.KeptImage == nil {
		t.Fatalf("result carries no kept-image metadata: %+v", res.Meta)
	}
	return res.Meta.KeptImage
}

func savedPathLine(t *testing.T, res mcp.Result) string {
	t.Helper()
	for line := range strings.SplitSeq(res.Text(), "\n") {
		if p, ok := strings.CutPrefix(line, "Saved image: "); ok {
			return p
		}
	}
	t.Fatalf("result text names no saved image: %q", res.Text())
	return ""
}

// A screenshot is kept once in the thread's tool output and pinned on the
// result: the catalog answer names the saved file and inlines the small
// image, and the provider wrapper — the same catalog through mcp.Local —
// attaches that file instead of keeping the inline copy again. One file
// per call, on both transports.
func TestBrowserScreenshotIsKeptOnceForCatalogAndProvider(t *testing.T) {
	shot := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte{7}, 4096)...)
	app, outputs, root, convID := shotFixture(t, shot, nil)
	cat := Browser(app)

	res, err := cat.Call(context.Background(), convID, "browser_take_screenshot", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("screenshot result = %+v", res)
	}
	kept := keptImageMeta(t, res)
	path := savedPathLine(t, res)
	if path != strings.TrimPrefix(kept.URI, "file://") {
		t.Fatalf("saved path %q does not match kept uri %q", path, kept.URI)
	}
	if !strings.HasPrefix(kept.URI, "file://") || !strings.Contains(path, filepath.Join(convID, "tool-output")+string(os.PathSeparator)) {
		t.Fatalf("kept uri %q is not a file inside the thread's tool output", kept.URI)
	}
	if kept.MediaType != "image/jpeg" || !strings.HasPrefix(kept.Name, "image-browser-") {
		t.Fatalf("kept identity = %+v", kept)
	}
	sum := sha256.Sum256(shot)
	if kept.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("kept sha256 = %q, want the shot's", kept.SHA256)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(raw, shot) {
		t.Fatalf("saved file = %d bytes, err %v; want the screenshot", len(raw), err)
	}
	blocks := imageBlocks(res)
	if len(blocks) != 1 || blocks[0].MimeType != "image/jpeg" {
		t.Fatalf("inline image blocks = %+v", blocks)
	}
	inlined, err := base64.StdEncoding.DecodeString(blocks[0].Data)
	if err != nil || !bytes.Equal(inlined, shot) {
		t.Fatalf("inline image bytes differ from the screenshot")
	}
	if files := keptFiles(t, root, convID); len(files) != 1 {
		t.Fatalf("tool output files after the catalog call = %v, want exactly one", files)
	}

	// The provider boundary: the same catalog through mcp.Local and the
	// model-runtime wrapper.
	pool := toolmcp.NewPool()
	defer pool.Close()
	tools, err := toolmcp.Tools(context.Background(), toolmcp.Server{
		Name: "browser",
		Connect: func(ctx context.Context, convID string) (*mcp.Client, error) {
			return mcp.Local(ctx, cat.Server(convID), "test", "1")
		},
	}, pool, outputs)
	if err != nil {
		t.Fatal(err)
	}
	var tool dservice.Tool
	for _, tl := range tools {
		if tl.Schema().Name() == "browser_take_screenshot" {
			tool = tl
		}
	}
	if tool == nil {
		t.Fatal("browser_take_screenshot not wrapped")
	}
	ctx := dservice.WithConversationID(context.Background(), convID)
	call, err := entity.NewToolCall("call_shot1", "browser_take_screenshot", `{}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	out, err := tool.Execute(ctx, call, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Attachments) != 1 {
		t.Fatalf("provider attachments = %+v, want the one kept file", out.Attachments)
	}
	att := out.Attachments[0]
	providerPath := strings.TrimPrefix(att.URI(), "file://")
	if providerPath == path {
		t.Fatalf("provider attached the first call's file %q; each call keeps its own", providerPath)
	}
	if !strings.Contains(out.Text, "Saved image: "+providerPath) {
		t.Fatalf("provider text does not name the kept file: %q", out.Text)
	}
	if att.MediaType() != "image/jpeg" || att.SHA256() != kept.SHA256 || !strings.HasPrefix(att.Name(), "image-browser-") {
		t.Fatalf("provider attachment = %+v", att)
	}
	if files := keptFiles(t, root, convID); len(files) != 2 {
		t.Fatalf("tool output files after both calls = %v, want one per call", files)
	}
}

// An image over the inline bound is kept and named but not inlined.
func TestBrowserScreenshotOverInlineLimitIsPathOnly(t *testing.T) {
	shot := make([]byte, maxInlineImage+1)
	copy(shot, []byte{0xFF, 0xD8, 0xFF})
	app, _, root, convID := shotFixture(t, shot, nil)

	res, err := Browser(app).Call(context.Background(), convID, "browser_take_screenshot", nil)
	if err != nil {
		t.Fatal(err)
	}
	kept := keptImageMeta(t, res)
	path := savedPathLine(t, res)
	if path != strings.TrimPrefix(kept.URI, "file://") {
		t.Fatalf("saved path %q does not match kept uri %q", path, kept.URI)
	}
	if blocks := imageBlocks(res); len(blocks) != 0 {
		t.Fatalf("an over-limit image must not inline: %+v", blocks)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(raw, shot) {
		t.Fatalf("saved file = %d bytes, err %v; want the whole screenshot", len(raw), err)
	}
	if files := keptFiles(t, root, convID); len(files) != 1 {
		t.Fatalf("tool output files = %v, want exactly one", files)
	}
}

// A text-only result keeps nothing and claims nothing.
func TestBrowserTextResultKeepsNoImage(t *testing.T) {
	app, _, root, convID := shotFixture(t, []byte{1, 2, 3}, nil)

	res, err := Browser(app).Call(context.Background(), convID, "browser_snapshot", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || !strings.Contains(res.Text(), "page tree") {
		t.Fatalf("snapshot result = %+v", res)
	}
	if res.Meta != nil {
		t.Fatalf("text result carries metadata: %+v", res.Meta)
	}
	if strings.Contains(res.Text(), "Saved image:") {
		t.Fatalf("text result claims a saved image: %q", res.Text())
	}
	if blocks := imageBlocks(res); len(blocks) != 0 {
		t.Fatalf("text result has image blocks: %+v", blocks)
	}
	if files := keptFiles(t, root, convID); len(files) != 0 {
		t.Fatalf("text result kept files: %v", files)
	}
}

// A failed capture is an error and keeps nothing.
func TestBrowserCaptureFailureKeepsNoImage(t *testing.T) {
	app, _, root, convID := shotFixture(t, nil, errors.New("no display"))

	_, err := Browser(app).Call(context.Background(), convID, "browser_take_screenshot", nil)
	if err == nil {
		t.Fatal("a failed capture must error")
	}
	if files := keptFiles(t, root, convID); len(files) != 0 {
		t.Fatalf("a failed capture kept files: %v", files)
	}
}

// A repository failure is an error that names no saved path.
func TestBrowserImageKeepFailureIsAnError(t *testing.T) {
	app, _, _, _ := shotFixture(t, []byte{1, 2, 3}, nil)

	// The conversation directory does not exist in the store, so Keep fails.
	_, err := Browser(app).Call(context.Background(), "c_missing", "browser_take_screenshot", nil)
	if err == nil {
		t.Fatal("a failed keep must error")
	}
	if !strings.Contains(err.Error(), "could not save the browser image") {
		t.Fatalf("keep failure text = %q", err.Error())
	}
	if strings.Contains(err.Error(), "Saved image:") {
		t.Fatalf("keep failure claims a saved path: %q", err.Error())
	}
}

// Without the tool-output store an imaged result is refused, not inlined
// into thin air.
func TestBrowserImageWithoutStoreIsUnavailable(t *testing.T) {
	app := appbrowser.New(shotBrowser{session: &shotSession{shot: []byte{1, 2, 3}}}, nil, nil, nil, nil)

	_, err := Browser(app).Call(context.Background(), "c_shot", "browser_take_screenshot", nil)
	if err == nil || !strings.Contains(err.Error(), "browser image storage is unavailable") {
		t.Fatalf("unwired keep = %v", err)
	}
}

// shotRecordings is a drepo.Recordings answering one reader whose artifact
// is a fixed image.
type shotRecordings struct {
	drepo.Recordings
	convID string
	data   []byte
	mime   string
}

func (f shotRecordings) List(string) []drepo.RecordingMeta {
	return []drepo.RecordingMeta{{ID: "rec_1"}}
}
func (f shotRecordings) Get(string) (drepo.RecordingReader, error) {
	return shotReader{convID: f.convID, data: f.data, mime: f.mime}, nil
}

type shotReader struct {
	drepo.RecordingReader
	convID string
	data   []byte
	mime   string
}

func (f shotReader) Meta() drepo.RecordingMeta {
	return drepo.RecordingMeta{ID: "rec_1", ConversationID: f.convID}
}
func (f shotReader) Artifact(string) ([]byte, string, error) { return f.data, f.mime, nil }

// An image artifact — a recording's screenshot — is kept through the same
// success boundary as a viewport screenshot.
func TestBrowserArtifactImageIsKept(t *testing.T) {
	root := t.TempDir()
	convID := "c_shot"
	if err := os.Mkdir(filepath.Join(root, convID), 0o700); err != nil {
		t.Fatal(err)
	}
	outputs, err := repoconversation.NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	shot := []byte{0x89, 0x50, 0x4E, 0x47, 9, 9, 9}
	app := appbrowser.New(shotBrowser{session: &shotSession{}}, nil, nil,
		shotRecordings{convID: convID, data: shot, mime: "image/png"}, nil)
	app.UseToolOutputs(outputs)

	res, err := Browser(app).Call(context.Background(), convID, "browser_get_artifact",
		json.RawMessage(`{"name":"downloads/shot.png"}`))
	if err != nil {
		t.Fatal(err)
	}
	kept := keptImageMeta(t, res)
	if kept.MediaType != "image/png" || !strings.HasPrefix(kept.Name, "image-browser-") {
		t.Fatalf("kept identity = %+v", kept)
	}
	path := savedPathLine(t, res)
	raw, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(raw, shot) {
		t.Fatalf("saved artifact = %d bytes, err %v", len(raw), err)
	}
	blocks := imageBlocks(res)
	if len(blocks) != 1 || blocks[0].MimeType != "image/png" {
		t.Fatalf("inline blocks = %+v", blocks)
	}
	if files := keptFiles(t, root, convID); len(files) != 1 {
		t.Fatalf("tool output files = %v, want exactly one", files)
	}
}
