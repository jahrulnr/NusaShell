package aggregate

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func rewriteTestAttachment(t *testing.T, uri string) valueobject.Attachment {
	t.Helper()
	a, err := valueobject.NewAttachment(uri, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// RewriteFrom replaces the message's whole body — text, references, and
// attachments — while the marks, recording, and provenance the payload
// never carried stay exactly as stored, and the tail still drops.
func TestRewriteFromReplacesBodyKeepsMarksAndRecording(t *testing.T) {
	c := mustConv(t)
	m, err := entity.NewUserMessage(valueobject.UserInput{
		Text:        "old prompt",
		Attachments: []valueobject.Attachment{rewriteTestAttachment(t, "file:///a.png"), rewriteTestAttachment(t, "file:///shot.png")},
		Annotations: []valueobject.Annotation{{Marker: 1, Screenshot: true, Descriptor: valueobject.AnnotationDescriptor{Kind: enum.AnnotationPage}}},
		Recording:   &valueobject.RecordingRef{ID: "rec_1", Status: "stopped"},
	})
	if err != nil {
		t.Fatal(err)
	}
	m.SetID("m1")
	c.Append(m)
	reply, err := entity.NewMessage(enum.RoleAssistant, "answer")
	if err != nil {
		t.Fatal(err)
	}
	c.Append(reply)

	ref, err := valueobject.NewReference("file", "/p/file.go", "prompt", "", 4, 10)
	if err != nil {
		t.Fatal(err)
	}
	err = c.RewriteFrom("m1", valueobject.UserInput{
		Text:        "new prompt",
		References:  []valueobject.Reference{ref},
		Attachments: []valueobject.Attachment{rewriteTestAttachment(t, "file:///b.png"), rewriteTestAttachment(t, "file:///c.png")},
	})
	if err != nil {
		t.Fatal(err)
	}
	msgs := c.Messages()
	if len(msgs) != 1 {
		t.Fatalf("tail not dropped: %d messages", len(msgs))
	}
	got := msgs[0]
	if got.Content() != "new prompt" {
		t.Fatalf("content = %q", got.Content())
	}
	if len(got.References()) != 1 || got.References()[0].ID() != "/p/file.go" {
		t.Fatalf("references = %+v", got.References())
	}
	var uris []string
	for _, a := range got.Attachments() {
		uris = append(uris, a.URI())
	}
	if len(uris) != 2 || uris[0] != "file:///b.png" || uris[1] != "file:///c.png" {
		t.Fatalf("attachments = %v", uris)
	}
	if len(got.Annotations()) != 1 || !got.Annotations()[0].Screenshot {
		t.Fatalf("annotations changed: %+v", got.Annotations())
	}
	if got.Recording() == nil || got.Recording().ID != "rec_1" {
		t.Fatalf("recording changed: %+v", got.Recording())
	}
}

// References that do not fit the new text refuse the rewrite before
// anything mutates — the same rule SetReferences enforces on send.
func TestRewriteFromRejectsMismatchedReferences(t *testing.T) {
	c := mustConv(t)
	m, err := entity.NewMessage(enum.RoleUser, "old")
	if err != nil {
		t.Fatal(err)
	}
	m.SetID("m1")
	c.Append(m)
	ref, err := valueobject.NewReference("file", "/p/file.go", "prompt", "", 4, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.RewriteFrom("m1", valueobject.UserInput{Text: "new", References: []valueobject.Reference{ref}}); err == nil {
		t.Fatal("mismatched references accepted")
	}
	if got := c.Messages()[0]; got.Content() != "old" || len(got.References()) != 0 {
		t.Fatalf("refused rewrite mutated the message: %+v", got)
	}
}
