package whatsapp

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/encoding/protojson"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repochatindex "github.com/jahrulnr/nusashell/infrastructure/repository/chatindex"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func TestPollText(t *testing.T) {
	p := &waE2E.PollCreationMessage{Name: new("Lunch?"), SelectableOptionsCount: new(uint32(2)),
		Options: []*waE2E.PollCreationMessage_Option{{OptionName: new("Rice")}, {OptionName: new(" ")}, {OptionName: new("Noodles")}}}
	if got := pollText(p); got != "[Poll] Lunch?\n- Rice\n- Noodles\n(choose up to 2)" {
		t.Fatalf("pollText = %q", got)
	}
	wrapped := &waE2E.Message{PollCreationMessageV4: &waE2E.FutureProofMessage{Message: &waE2E.Message{PollCreationMessageV3: p}}}
	if pollCreation(wrapped) != p {
		t.Fatal("a wrapped poll must be found")
	}
}

// A poll's options are kept under the device-free chat JID too, so a vote
// whose key names another device still reads back; an added option joins.
func TestPollOptionsCache(t *testing.T) {
	c := New("", "test", nil, nil, FakeServer{}, nil)
	c.rememberPoll("628123:3@s.whatsapp.net", "P1", []string{"Yes", "No"})
	key := &waCommon.MessageKey{RemoteJID: new("628123@s.whatsapp.net"), ID: new("P1")}
	if got := c.pollOptions(key); len(got) != 2 || got[0] != "Yes" {
		t.Fatalf("options = %q", got)
	}
	add := &waE2E.PollAddOptionMessage{PollCreationMessageKey: key, AddOption: &waE2E.PollCreationMessage_Option{OptionName: new("Maybe")}}
	if got := c.rememberPollOption(add); got != "[Poll option added: Maybe]" {
		t.Fatalf("added = %q", got)
	}
	if got := c.pollOptions(key); len(got) != 3 || got[2] != "Maybe" {
		t.Fatalf("options after add = %q", got)
	}
	for i := range pollCacheLimit + 10 {
		c.rememberPoll("1@g.us", string(rune('a'+i%26))+string(rune(i)), []string{"x", "y"})
	}
	if len(c.polls) > pollCacheLimit {
		t.Fatalf("cache grew to %d", len(c.polls))
	}
}

func TestFileMessageKinds(t *testing.T) {
	up := whatsmeow.UploadResponse{URL: "u", DirectPath: "/d", FileLength: 4}
	if m := fileMessage(up, whatsmeow.MediaImage, "image/png", "a.png", "look"); m.GetImageMessage().GetMimetype() != "image/png" || m.GetImageMessage().GetCaption() != "look" {
		t.Fatalf("image = %v", m)
	}
	if m := fileMessage(up, whatsmeow.MediaAudio, "audio/ogg", "v.ogg", ""); !m.GetAudioMessage().GetPTT() {
		t.Fatal("ogg audio must be a voice note")
	}
	if m := fileMessage(up, whatsmeow.MediaAudio, "audio/mpeg", "s.mp3", ""); m.GetAudioMessage().GetPTT() {
		t.Fatal("mp3 audio is not a voice note")
	}
	if m := fileMessage(up, whatsmeow.MediaDocument, "application/pdf", "../x/report.pdf", ""); m.GetDocumentMessage().GetFileName() != "report.pdf" {
		t.Fatalf("document = %v", m)
	}
	if m := fileMessage(up, whatsmeow.MediaDocument, "text/plain", "", ""); m.GetDocumentMessage().GetFileName() != "file" {
		t.Fatalf("unnamed document = %v", m)
	}
	if extensionFor("audio/opus", ".ogg") != ".opus" || extensionFor("application/x-thing", ".bin") != ".bin" {
		t.Fatal("extensionFor")
	}
	if joinText("a", "a") != "a" || joinText("", " b ") != "b" || joinText("a", "b") != "a\n\nb" {
		t.Fatal("joinText")
	}
}

// A file whose sender left the mimetype empty is typed by its bytes and its
// own name: an .m4a sent that way is audio, not an unreadable "file" — the
// same class as B-023, at the WhatsApp door.
func TestDeclaredMediaType(t *testing.T) {
	m4a := []byte("\x00\x00\x00\x18ftypM4A \x00\x00\x00\x00")
	mp4 := []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom")
	ogg := []byte("OggS\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00")
	cases := []struct {
		name     string
		declared string
		file     string
		data     []byte
		want     string
	}{
		{"empty mimetype, m4a name", "", "voice.m4a", m4a, "audio/mp4"},
		{"opaque mimetype, m4a name", "application/octet-stream", "voice.m4a", m4a, "audio/mp4"},
		{"declared wins", "audio/ogg; codecs=opus", "voice.m4a", m4a, "audio/ogg"},
		{"empty mimetype, mp4 name", "", "clip.mp4", mp4, "video/mp4"},
		{"empty mimetype, no name", "", "", ogg, "audio/ogg"},
		{"empty mimetype, unknown bytes", "", "", []byte{0x00, 0x01, 0x02}, "application/octet-stream"},
	}
	for _, tc := range cases {
		if got := declaredMediaType(tc.declared, tc.file, tc.data); got != tc.want {
			t.Errorf("%s: declaredMediaType = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestMediaPartsFromArchivedRaw(t *testing.T) {
	msg := &waE2E.Message{
		ImageMessage:    &waE2E.ImageMessage{Mimetype: new("image/png"), FileLength: new(uint64(12))},
		DocumentMessage: &waE2E.DocumentMessage{Mimetype: new("application/pdf"), FileName: new("../report.pdf"), FileLength: new(uint64(99))},
		AudioMessage:    &waE2E.AudioMessage{Mimetype: new("audio/ogg"), PTT: new(true), FileLength: new(uint64(7))},
	}
	raw, err := protojson.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	var archived waE2E.Message
	if err := protojson.Unmarshal(raw, &archived); err != nil {
		t.Fatal(err)
	}
	parts := mediaParts(&archived)
	if len(parts) != 3 {
		t.Fatalf("parts = %d, want image/document/audio", len(parts))
	}
	if parts[0].kind != "Image" || parts[0].stem != "image" || parts[0].mediaType != "image/png" || parts[0].size != 12 || parts[0].msg == nil {
		t.Fatalf("image part = %+v", parts[0])
	}
	if parts[1].kind != "Document" || parts[1].fileName != "../report.pdf" || parts[1].mediaType != "application/pdf" || parts[1].size != 99 || parts[1].msg == nil {
		t.Fatalf("document part = %+v", parts[1])
	}
	if parts[2].kind != "Voice note" || parts[2].stem != "audio" || parts[2].mediaType != "audio/ogg" || parts[2].size != 7 || parts[2].msg == nil {
		t.Fatalf("voice-note part = %+v", parts[2])
	}
	if got := mediaParts(&waE2E.Message{Conversation: new("plain text")}); len(got) != 0 {
		t.Fatalf("text media parts = %+v", got)
	}
}

func mediaArchiveChannel(t *testing.T) (*Channel, drepo.ChatIndex) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	index := repochatindex.New(db)
	return New("", "test", nil, index, FakeServer{}, nil), index
}

func keepMediaMessage(t *testing.T, index drepo.ChatIndex, id string, msg *waE2E.Message) {
	t.Helper()
	raw, err := protojson.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	if err := index.Save(context.Background(), drepo.ChatMessage{Channel: name, Chat: "6281@s.whatsapp.net", ID: id,
		At: time.Now(), Text: "[Image]", Raw: raw, Live: true}); err != nil {
		t.Fatal(err)
	}
}

func TestMediaFileArchiveAndValidationFailures(t *testing.T) {
	c, index := mediaArchiveChannel(t)
	ctx := context.Background()
	if _, err := c.MediaFile(ctx, "not-a-jid", "M0"); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("bad chat status = %d err = %v", apperror.As(err).StatusCode(), err)
	}
	if _, err := c.MediaFile(ctx, "6281@s.whatsapp.net", "M0"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing archive status = %d err = %v", apperror.As(err).StatusCode(), err)
	}

	keepMediaMessage(t, index, "TEXT", &waE2E.Message{Conversation: new("plain text")})
	if _, err := c.MediaFile(ctx, "6281@s.whatsapp.net", "TEXT"); apperror.As(err).StatusCode() != 404 || err.Error() != "that message has no media" {
		t.Fatalf("text status/error = %d %v", apperror.As(err).StatusCode(), err)
	}

	keepMediaMessage(t, index, "BIG", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Mimetype: new("image/jpeg"), FileLength: new(uint64(dservice.MaxChannelFile + 1))}})
	if _, err := c.MediaFile(ctx, "6281@s.whatsapp.net", "BIG"); apperror.As(err).StatusCode() != 413 {
		t.Fatalf("oversize status = %d err = %v", apperror.As(err).StatusCode(), err)
	}

	keepMediaMessage(t, index, "SMALL", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Mimetype: new("image/jpeg"), FileLength: new(uint64(4))}})
	if _, err := c.MediaFile(ctx, "6281@s.whatsapp.net", "SMALL"); apperror.As(err).StatusCode() != 503 || err.Error() != "WhatsApp is not connected" {
		t.Fatalf("not-connected status/error = %d %v", apperror.As(err).StatusCode(), err)
	}
}

// The media kind the archive projects from a message's raw payload is the
// kind mediaParts gives the same payload: a video note is a video and a
// sticker is an image.
func TestMediaKindParityWithMediaParts(t *testing.T) {
	_, index := mediaArchiveChannel(t)
	ctx := context.Background()
	stemKind := map[string]valueobject.ChatMediaKind{
		"image":      valueobject.ChatMediaImage,
		"document":   valueobject.ChatMediaDocument,
		"video":      valueobject.ChatMediaVideo,
		"video-note": valueobject.ChatMediaVideo,
		"audio":      valueobject.ChatMediaAudio,
		"sticker":    valueobject.ChatMediaImage,
	}
	for _, tc := range []struct {
		name string
		msg  *waE2E.Message
	}{
		{"image", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Mimetype: new("image/jpeg")}}},
		{"document", &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{Mimetype: new("application/pdf"), FileName: new("a.pdf")}}},
		{"video", &waE2E.Message{VideoMessage: &waE2E.VideoMessage{Mimetype: new("video/mp4")}}},
		{"video note", &waE2E.Message{PtvMessage: &waE2E.VideoMessage{Mimetype: new("video/mp4")}}},
		{"audio", &waE2E.Message{AudioMessage: &waE2E.AudioMessage{Mimetype: new("audio/ogg")}}},
		{"sticker", &waE2E.Message{StickerMessage: &waE2E.StickerMessage{Mimetype: new("image/webp")}}},
	} {
		parts := mediaParts(tc.msg)
		if len(parts) != 1 {
			t.Fatalf("%s: mediaParts = %d parts, want 1", tc.name, len(parts))
		}
		want, ok := stemKind[parts[0].stem]
		if !ok {
			t.Fatalf("%s: mediaParts stem %q has no media kind", tc.name, parts[0].stem)
		}
		raw, err := protojson.Marshal(tc.msg)
		if err != nil {
			t.Fatal(err)
		}
		if err := index.Save(ctx, drepo.ChatMessage{Channel: name, Chat: "6281@s.whatsapp.net", ID: tc.name,
			At: time.Now(), Text: "[media]", Raw: raw, Live: true}); err != nil {
			t.Fatal(err)
		}
		m, err := index.Get(ctx, name, "6281@s.whatsapp.net", tc.name)
		if err != nil {
			t.Fatal(err)
		}
		if len(m.Media) != 1 {
			t.Fatalf("%s: media = %+v, want one entry", tc.name, m.Media)
		}
		got := m.Media[0]
		if got.ID != tc.name || got.Kind != want || got.MediaType != parts[0].mediaType || got.Quoted {
			t.Fatalf("%s: media = %+v, want {ID %s Kind %s MediaType %s Quoted false}",
				tc.name, got, tc.name, want, parts[0].mediaType)
		}
	}
}

func TestDownloadFailureMapping(t *testing.T) {
	for _, err := range []error{whatsmeow.ErrMediaDownloadFailedWith404, whatsmeow.ErrMediaDownloadFailedWith410, whatsmeow.ErrMediaDownloadFailedWith403} {
		mapped := downloadFailure(err)
		if apperror.As(mapped).StatusCode() != 410 || mapped.Error() != "the media has expired on WhatsApp's servers" {
			t.Fatalf("%v mapped to %d %v", err, apperror.As(mapped).StatusCode(), mapped)
		}
	}
	mapped := downloadFailure(errors.New("network reset"))
	if apperror.As(mapped).StatusCode() != 502 {
		t.Fatalf("generic error status = %d", apperror.As(mapped).StatusCode())
	}
}
