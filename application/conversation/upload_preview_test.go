package appconversation

import (
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
)

func TestReadPreviewUploadServesTheStoreBytes(t *testing.T) {
	store, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app := &ConversationApp{}
	WithUploads(store, nil)(app)

	want := []byte("preview bytes")
	id, _, err := store.Save(t.Context(), "A B.png", "image/png", want)
	if err != nil {
		t.Fatal(err)
	}
	data, name, mediaType, err := app.ReadPreviewUpload(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(want) || name != "A B.png" || mediaType != "image/png" {
		t.Fatalf("ReadPreviewUpload = %d bytes, %q, %q", len(data), name, mediaType)
	}
	if _, _, _, err := app.ReadPreviewUpload(t.Context(), "u_missing"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("unknown id = %v, want not-found", err)
	}
}

// uploadOnly narrows the store to the Uploads port, hiding
// ReadPreviewUpload the way a store that predates it would.
type uploadOnly struct{ drepo.Uploads }

// A store without the preview port — or no store at all — answers 503,
// the same as an unwired upload.
func TestReadPreviewUploadWithoutThePortIsUnavailable(t *testing.T) {
	store, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app := &ConversationApp{}
	WithUploads(uploadOnly{Uploads: store}, nil)(app)
	if _, _, _, err := app.ReadPreviewUpload(t.Context(), "u_x"); apperror.As(err).StatusCode() != 503 {
		t.Fatalf("store without the port = %v, want 503", err)
	}

	bare := &ConversationApp{}
	WithUploads(nil, nil)(bare)
	if _, _, _, err := bare.ReadPreviewUpload(t.Context(), "u_x"); apperror.As(err).StatusCode() != 503 {
		t.Fatalf("no store = %v, want 503", err)
	}
}
