package toolfile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

// stubRoomReader is the turn-scoped RoomAttachmentReader a channel turn
// would bind: it records the paths it was asked about and answers from a
// script, so a test proves which bytes — and only those — reached the tool.
type stubRoomReader struct {
	data []byte
	uri  string
	ok   bool
	err  error
	seen []string
}

func (s *stubRoomReader) ReadRoomAttachment(_ context.Context, path string) ([]byte, string, bool, error) {
	s.seen = append(s.seen, path)
	return s.data, s.uri, s.ok, s.err
}

// A room attachment the reader matches is served from memory even though
// its path names nothing on disk: read_media attaches the verified bytes
// under the canonical URI the provider returned.
func TestRoomAttachmentReadMediaAttaches(t *testing.T) {
	h := newMediaHarness(t)
	path := filepath.Join(t.TempDir(), "u_1", "photo.png")
	uri := "file://" + filepath.Join(t.TempDir(), "uploads", "u_1", "photo.png")
	reader := &stubRoomReader{data: pngFixture, uri: uri, ok: true}
	ctx := service.WithRoomAttachmentReader(h.ctx("c1", enum.ModalityText, enum.ModalityImage), reader)

	res, err := runMedia(t, h.readMedia(t), ctx, `{"path":"`+path+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Attachments) != 1 || res.Attachments[0].Modality() != enum.ModalityImage {
		t.Fatalf("attachments = %+v, want the image", res.Attachments)
	}
	if res.Attachments[0].URI() != uri {
		t.Fatalf("attachment URI = %q, want the provider's canonical %q", res.Attachments[0].URI(), uri)
	}
	if len(reader.seen) != 1 || reader.seen[0] != path {
		t.Fatalf("reader saw %v, want the expanded path %q", reader.seen, path)
	}
}

// read_file routes a matched image through the same media path, so the
// model gets the attachment either name would have produced.
func TestRoomAttachmentReadFileAttachesImage(t *testing.T) {
	h := newMediaHarness(t)
	path := filepath.Join(t.TempDir(), "u_1", "photo.png")
	uri := "file://" + filepath.Join(t.TempDir(), "uploads", "u_1", "photo.png")
	reader := &stubRoomReader{data: pngFixture, uri: uri, ok: true}
	ctx := service.WithRoomAttachmentReader(h.ctx("c1", enum.ModalityText, enum.ModalityImage), reader)

	res, err := runMedia(t, h.readFileTool(t), ctx, `{"path":"`+path+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Attachments) != 1 || res.Attachments[0].URI() != uri {
		t.Fatalf("result = %+v, want the image under the canonical URI", res)
	}
}

// Inside a conversation the attachment is the conversation's own copy:
// KeepRead must store exactly the bytes the reader returned, so a later
// change or removal of the upload cannot rewrite what the model saw.
func TestRoomAttachmentKeepReadCopiesTheServedBytes(t *testing.T) {
	image := pngFixture
	store := t.TempDir()
	if err := os.Mkdir(filepath.Join(store, "c1"), 0o755); err != nil {
		t.Fatal(err)
	}
	outputs, err := repoconversation.NewToolOutputRepository(store)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	tool, err := NewReadMediaTool(repoworkspace.NewLocal(), root, MediaDeps{Outputs: outputs})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "u_1", "photo.png")
	uri := "file://" + filepath.Join(t.TempDir(), "uploads", "u_1", "photo.png")
	reader := &stubRoomReader{data: image, uri: uri, ok: true}
	ctx := service.WithRoomAttachmentReader(
		service.WithModelInputs(service.WithConversationID(service.WithWorkspaceDir(context.Background(), root), "c1"),
			entity.Model{}), reader)

	res, err := runMedia(t, tool, ctx, `{"path":"`+path+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Attachments) != 1 {
		t.Fatalf("attachments = %+v, want one", res.Attachments)
	}
	att := res.Attachments[0]
	if !strings.HasPrefix(att.URI(), "file://"+filepath.Join(store, "c1")) {
		t.Fatalf("attachment URI = %q, want the conversation's copy under %s", att.URI(), store)
	}
	var kept []byte
	keptPath := ""
	err = filepath.WalkDir(filepath.Join(store, "c1"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		keptPath = p
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if kept, err = os.ReadFile(keptPath); err != nil {
		t.Fatal(err)
	}
	if string(kept) != string(image) {
		t.Fatalf("kept %d bytes at %s, want the reader's %d bytes", len(kept), keptPath, len(image))
	}
}

// A matched text attachment pages through read_file exactly like a file:
// offset and limit apply to the served bytes.
func TestRoomAttachmentReadFilePagesText(t *testing.T) {
	tool := mustReadTool(t, t.TempDir())
	path := filepath.Join(t.TempDir(), "u_1", "notes.txt")
	reader := &stubRoomReader{
		data: []byte("alpha\nbeta\ngamma\ndelta\nepsilon\n"),
		uri:  "file://" + filepath.Join(t.TempDir(), "uploads", "u_1", "notes.txt"),
		ok:   true,
	}
	ctx := service.WithRoomAttachmentReader(context.Background(), reader)

	out, err := runReadCtx(t, ctx, tool, `{"path":"`+path+`","offset":2,"limit":2}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "beta\ngamma\n") || !strings.Contains(out, "lines 2-3 of 5") || !strings.Contains(out, "offset=4") {
		t.Fatalf("paged read = %q", out)
	}
	if strings.Contains(out, "alpha") || strings.Contains(out, "delta") {
		t.Fatalf("paged read leaked outside the window: %q", out)
	}
}

// read_media answers a matched text attachment the way read_file's first
// page would — no attachment, the text itself.
func TestRoomAttachmentReadMediaReturnsText(t *testing.T) {
	h := newMediaHarness(t)
	path := filepath.Join(t.TempDir(), "u_1", "notes.txt")
	reader := &stubRoomReader{
		data: []byte("alpha\nbeta\n"),
		uri:  "file://" + filepath.Join(t.TempDir(), "uploads", "u_1", "notes.txt"),
		ok:   true,
	}
	ctx := service.WithRoomAttachmentReader(h.ctx("c1", enum.ModalityText), reader)

	res, err := runMedia(t, h.readMedia(t), ctx, `{"path":"`+path+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "alpha") || !strings.Contains(res.Text, "beta") || len(res.Attachments) != 0 {
		t.Fatalf("result = %+v, want the text and no attachment", res)
	}
}

// The exception never widens the ordinary policy: a reader that matches
// nothing leaves a confined turn's denial exactly where it was.
func TestRoomAttachmentUnmatchedKeepsDenial(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	tool := mustReadTool(t, root)
	reader := &stubRoomReader{ok: false}
	ctx := service.WithRoomAttachmentReader(confinedCtx(t, root), reader)
	path := filepath.Join(outside, "secret.txt")

	_, err := runReadCtx(t, ctx, tool, `{"path":"`+path+`"}`)
	if err == nil || !strings.Contains(err.Error(), "outside this room's workspace") {
		t.Fatalf("unmatched confined read = %v, want the usual denial", err)
	}
	if len(reader.seen) != 1 || reader.seen[0] != path {
		t.Fatalf("reader saw %v, want it consulted once with %q", reader.seen, path)
	}
}

// A reader error aborts the call: no bytes are used and no fallback to the
// filesystem happens.
func TestRoomAttachmentErrorPropagates(t *testing.T) {
	tool := mustReadTool(t, t.TempDir())
	path := filepath.Join(t.TempDir(), "u_1", "notes.txt")
	reader := &stubRoomReader{err: errors.New("attachment store unavailable")}
	ctx := service.WithRoomAttachmentReader(context.Background(), reader)

	_, err := runReadCtx(t, ctx, tool, `{"path":"`+path+`"}`)
	if err == nil || !strings.Contains(err.Error(), "attachment store unavailable") {
		t.Fatalf("reader error = %v, want it propagated", err)
	}
}

// The reader is consulted only for absolute paths: a relative path inside
// the workspace never reaches it, and an unbound turn behaves as before.
func TestRoomAttachmentSkipsRelativePaths(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := mustReadTool(t, root)
	reader := &stubRoomReader{data: []byte("wrong"), uri: "file:///x", ok: true}
	ctx := service.WithRoomAttachmentReader(context.Background(), reader)

	got, err := runReadCtx(t, ctx, tool, `{"path":"a.txt"}`)
	if err != nil || got != "inside" {
		t.Fatalf("relative read = %q, %v", got, err)
	}
	if len(reader.seen) != 0 {
		t.Fatalf("reader consulted for a relative path: %v", reader.seen)
	}
}

// A blind model reading a matched image through read_file gets the same
// description read_media would produce — the exception changes where the
// bytes come from, not how they are routed.
func TestRoomAttachmentReadFileDescribesForABlindModel(t *testing.T) {
	h := newMediaHarness(t)
	path := filepath.Join(t.TempDir(), "u_1", "photo.png")
	uri := "file://" + filepath.Join(t.TempDir(), "uploads", "u_1", "photo.png")
	reader := &stubRoomReader{data: pngFixture, uri: uri, ok: true}
	ctx := service.WithRoomAttachmentReader(h.ctx("c1", enum.ModalityText), reader)

	res, err := runMedia(t, h.readFileTool(t), ctx, `{"path":"`+path+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != h.text.reply || len(res.Attachments) != 0 {
		t.Fatalf("result = %+v, want the vision description", res)
	}
}

// Audio takes the same road: a matched voice note reaches the
// transcription role as the reader's bytes.
func TestRoomAttachmentReadMediaTranscribes(t *testing.T) {
	h := newMediaHarness(t)
	path := filepath.Join(t.TempDir(), "u_1", "note.mp3")
	reader := &stubRoomReader{
		data: mp3Fixture,
		uri:  "file://" + filepath.Join(t.TempDir(), "uploads", "u_1", "note.mp3"),
		ok:   true,
	}
	ctx := service.WithRoomAttachmentReader(h.ctx("c1", enum.ModalityText), reader)

	res, err := runMedia(t, h.readMedia(t), ctx, `{"path":"`+path+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != h.transcriber.text {
		t.Fatalf("result = %q, want the transcript %q", res.Text, h.transcriber.text)
	}
	if h.transcriber.calls != 1 || len(h.transcriber.seen) != 1 || string(h.transcriber.seen[0].Audio.Data) != string(mp3Fixture) {
		t.Fatalf("transcriber saw %+v, want exactly the reader's audio bytes", h.transcriber.seen)
	}
}
