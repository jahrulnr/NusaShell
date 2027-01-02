package appconversation

import (
	"os"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
)

// InputRestore is what GET /inputs' input field carries: stored file://
// URIs resolve back to live upload refs, annotations become readable
// note lines with their screenshots as chips, and everything gone is
// named in missing — never silently dropped.
func TestInputRestoreResolvesUploadsNotesAndMissing(t *testing.T) {
	uploads, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app := &ConversationApp{}
	WithUploads(uploads, nil)(app)

	_, fileAtt, err := uploads.Save(t.Context(), "spec.txt", "text/plain", []byte("spec"))
	if err != nil {
		t.Fatal(err)
	}
	_, shotAtt, err := uploads.Save(t.Context(), "element-1.png", "image/png", []byte("\x89PNG"))
	if err != nil {
		t.Fatal(err)
	}
	goneID, goneAtt, err := uploads.Save(t.Context(), "gone.png", "image/png", []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if err := uploads.Delete(t.Context(), goneID); err != nil {
		t.Fatal(err)
	}

	doc := job.InputDoc{
		Kind: "send",
		Attachments: []job.InputAttachment{
			{URI: fileAtt.URI(), MediaType: fileAtt.MediaType(), Name: fileAtt.Name()},
			{URI: goneAtt.URI(), MediaType: goneAtt.MediaType(), Name: goneAtt.Name()},
			{URI: shotAtt.URI(), MediaType: shotAtt.MediaType(), Name: shotAtt.Name()},
		},
		Annotations: []valueobject.Annotation{
			{Marker: 1, Comment: "fix this", Screenshot: true, Descriptor: valueobject.AnnotationDescriptor{Kind: enum.AnnotationElement, Name: "Save"}},
			{Marker: 2, Comment: "and this"},
		},
	}

	out, err := app.InputRestore(t.Context(), "c_q", doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Attachments) != 1 || out.Attachments[0].ID == "" || out.Attachments[0].Name != "spec.txt" {
		t.Fatalf("attachments = %+v", out.Attachments)
	}
	if out.Attachments[0].Size == 0 {
		t.Fatalf("live upload lost its size: %+v", out.Attachments[0])
	}
	if len(out.Notes) != 2 {
		t.Fatalf("notes = %+v", out.Notes)
	}
	if out.Notes[0].Text != "[1] fix this — Save" {
		t.Fatalf("note text = %q", out.Notes[0].Text)
	}
	if out.Notes[0].Screenshot == nil || out.Notes[0].Screenshot.Name != "element-1.png" {
		t.Fatalf("note screenshot = %+v", out.Notes[0].Screenshot)
	}
	if out.Notes[1].Text != "[2] and this" || out.Notes[1].Screenshot != nil {
		t.Fatalf("plain note = %+v", out.Notes[1])
	}
	wantMissing := map[string]bool{"gone.png": true}
	if len(out.Missing) != len(wantMissing) {
		t.Fatalf("missing = %v", out.Missing)
	}
	for _, m := range out.Missing {
		if !wantMissing[m] {
			t.Fatalf("unexpected missing entry %q in %v", m, out.Missing)
		}
	}
}

// A stored upload whose payload no longer matches its recorded digest
// fails the same verified read the preview serves: it is named missing
// while a sibling upload that still verifies restores normally.
func TestInputRestoreSkipsTamperedUpload(t *testing.T) {
	uploads, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app := &ConversationApp{}
	WithUploads(uploads, nil)(app)

	_, goodAtt, err := uploads.Save(t.Context(), "good.png", "image/png", []byte("good bytes"))
	if err != nil {
		t.Fatal(err)
	}
	_, badAtt, err := uploads.Save(t.Context(), "bad.png", "image/png", []byte("original bytes"))
	if err != nil {
		t.Fatal(err)
	}
	badPath := strings.TrimPrefix(badAtt.URI(), "file://")
	if err := os.WriteFile(badPath, []byte("tampered bytes!"), 0o600); err != nil {
		t.Fatal(err)
	}

	doc := job.InputDoc{
		Kind: "send",
		Attachments: []job.InputAttachment{
			{URI: goodAtt.URI(), MediaType: goodAtt.MediaType(), Name: goodAtt.Name()},
			{URI: badAtt.URI(), MediaType: badAtt.MediaType(), Name: badAtt.Name()},
		},
	}
	out, err := app.InputRestore(t.Context(), "c_q", doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Attachments) != 1 || out.Attachments[0].Name != "good.png" {
		t.Fatalf("attachments = %+v", out.Attachments)
	}
	if len(out.Missing) != 1 || out.Missing[0] != "bad.png" {
		t.Fatalf("missing = %v", out.Missing)
	}
}

// A stored URI that is not this store's — an https link, a workspace
// file — cannot become a chip; it is named missing like a deleted
// upload.
func TestInputRestoreNamesNonUploadAttachmentsMissing(t *testing.T) {
	uploads, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app := &ConversationApp{}
	WithUploads(uploads, nil)(app)

	doc := job.InputDoc{
		Kind: "send",
		Attachments: []job.InputAttachment{
			{URI: "https://example.com/a.png", MediaType: "image/png", Name: "a.png"},
		},
	}
	out, err := app.InputRestore(t.Context(), "c_q", doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Attachments) != 0 {
		t.Fatalf("attachments = %+v", out.Attachments)
	}
	if len(out.Missing) != 1 || out.Missing[0] != "a.png" {
		t.Fatalf("missing = %v", out.Missing)
	}
}
