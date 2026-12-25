package appbrowser

import (
	"context"
	"strings"
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repopick "github.com/jahrulnr/nusashell/infrastructure/repository/pick"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
)

var pngBytes = []byte("\x89PNG\r\n\x1a\nfake")

func annotationStores(t *testing.T) (*App, drepo.Uploads, drepo.Picks) {
	t.Helper()
	uploads, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	picks, err := repopick.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app := New(nil, nil, nil, nil)
	app.UseAnnotations(uploads, picks)
	return app, uploads, picks
}

// A pick resolves only in its own thread; the descriptor rides with its
// screenshot, and a missing upload degrades to a note.
func TestAnnotation(t *testing.T) {
	ctx := context.Background()
	app, uploads, picks := annotationStores(t)
	upload, _, err := uploads.Save(ctx, "element-1.png", "image/png", pngBytes)
	if err != nil {
		t.Fatal(err)
	}
	pick, err := picks.Save(ctx, valueobject.Pick{ConversationID: "c_1", Marker: 1, Upload: upload,
		Descriptor: valueobject.AnnotationDescriptor{TagName: "button", Name: "Sign in"}})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := app.Annotation(ctx, "c_2", pick.ID); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("foreign pick err = %v, want 404", err)
	}
	if _, err := app.Annotation(ctx, "c_1", "pk_nope"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("unknown pick err = %v, want 404", err)
	}

	res, err := app.Annotation(ctx, "c_1", pick.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "Sign in") {
		t.Fatalf("descriptor text = %q", res.Text)
	}
	if string(res.Image) != string(pngBytes) || res.ImageType != "image/png" {
		t.Fatalf("image = %v %q", len(res.Image), res.ImageType)
	}

	// A pick whose upload is gone still resolves, noted.
	lost, err := picks.Save(ctx, valueobject.Pick{ConversationID: "c_1", Marker: 2, Upload: "u_gone",
		Descriptor: valueobject.AnnotationDescriptor{TagName: "a"}})
	if err != nil {
		t.Fatal(err)
	}
	res, err = app.Annotation(ctx, "c_1", lost.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Image) != 0 || !strings.Contains(res.Text, "screenshot unavailable") {
		t.Fatalf("missing upload = %+v", res)
	}
}

// annotateSession returns a fixed descriptor and PNG for every mark.
type annotateSession struct {
	dservice.BrowserSession
}

func (annotateSession) Profile() string { return "default" }

func (annotateSession) Annotate(context.Context, dservice.BrowserMark) (valueobject.AnnotationDescriptor, []byte, error) {
	return valueobject.AnnotationDescriptor{TagName: "button", Name: "Sign in"}, pngBytes, nil
}

type annotateBrowser struct {
	dservice.Browser
	session dservice.BrowserSession
}

func (b *annotateBrowser) Session(string) (dservice.BrowserSession, bool) {
	return b.session, b.session != nil
}

// A mark on the live page is kept as a pick of its own thread, with the
// marked screenshot as an upload.
func TestAnnotateKeepsThePick(t *testing.T) {
	ctx := context.Background()
	app, _, _ := annotationStores(t)
	app.browser = &annotateBrowser{session: annotateSession{}}

	pick, err := app.Annotate(ctx, "c_1", AnnotateInput{Kind: "element", X: 10, Y: 20, Marker: 3})
	if err != nil {
		t.Fatal(err)
	}
	if pick.PickID == "" || pick.Marker != 3 || pick.Descriptor.Name != "Sign in" || pick.Upload == "" {
		t.Fatalf("pick = %+v", pick)
	}
	res, err := app.Annotation(ctx, "c_1", pick.PickID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "Sign in") || string(res.Image) != string(pngBytes) {
		t.Fatalf("stored pick = %q, image %d bytes", res.Text, len(res.Image))
	}
}
