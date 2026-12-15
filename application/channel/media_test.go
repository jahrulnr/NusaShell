package appchannel

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// mediaChannel is a channel that can download archived media and records
// the lookup it was asked for.
type mediaChannel struct {
	fakeChannel
	file dservice.ChannelFile
	err  error
	chat string
	id   string
}

func (c *mediaChannel) Name() string { return "whatsapp" }

func (c *mediaChannel) MediaFile(_ context.Context, chat, id string) (dservice.ChannelFile, error) {
	c.chat, c.id = chat, id
	return c.file, c.err
}

// MediaFile answers only for a registered channel that offers the media
// capability; everything else is the app's own refusal.
func TestMediaFileNeedsAKnownChannelWithMediaDownload(t *testing.T) {
	app, _, _, _, _ := setup(t)
	ctx := context.Background()

	if _, err := app.MediaFile(ctx, "nope", "c", "m1"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("unknown channel: %v", err)
	}
	// The registered fake channel has no MediaFile, so the app refuses it.
	if _, err := app.MediaFile(ctx, "telegram", "c", "m1"); apperror.As(err).StatusCode() != 404 || err.Error() != "this channel has no media download" {
		t.Fatalf("no media download: %v", err)
	}

	ch := &mediaChannel{file: dservice.ChannelFile{Name: "photo.jpg", MediaType: "image/jpeg", Data: []byte("jpeg-bytes")}}
	app.Register(ch)
	got, err := app.MediaFile(ctx, "whatsapp", "6281@s.whatsapp.net", "M1")
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Data) != "jpeg-bytes" || got.MediaType != "image/jpeg" || ch.chat != "6281@s.whatsapp.net" || ch.id != "M1" {
		t.Fatalf("file = %+v, lookup = %q %q", got, ch.chat, ch.id)
	}
}

// SaveMedia keeps the file through the uploads store and answers the
// absolute path the stored copy lives at.
func TestSaveMediaStoresTheFileAndAnswersItsPath(t *testing.T) {
	app, _, _, _, _ := setup(t)
	ctx := context.Background()
	data := []byte("png-bytes")
	path, err := app.SaveMedia(ctx, dservice.ChannelFile{Name: "shot.png", MediaType: "image/png", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(path) {
		t.Fatalf("path %q is not absolute", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != string(data) {
		t.Fatalf("stored file = %q, %v", raw, err)
	}
}
