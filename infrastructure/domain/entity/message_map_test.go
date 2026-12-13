package entity

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func mapTestAttachment(t *testing.T, uri string) valueobject.Attachment {
	t.Helper()
	a, err := valueobject.NewAttachment(uri, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	a.SetName("pic.png")
	return a
}

// Every attachment-bearing surface maps through the callback, the
// receiver is untouched, and ordering survives.
func TestMapAttachmentReferencesCoversAllSurfaces(t *testing.T) {
	m, err := NewMessage(enum.RoleAssistant, "reply")
	if err != nil {
		t.Fatal(err)
	}
	att := mapTestAttachment(t, "file:///src/a.png")
	m.AddAttachment(att)
	m.RecordDelivery([]valueobject.Attachment{mapTestAttachment(t, "file:///src/sent.png")}, "")

	tc, err := NewToolCall("call1", "shot", "{}", enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	tc.SetOutputAttachments([]valueobject.Attachment{mapTestAttachment(t, "file:///src/tool.png")})
	if err := m.AddToolCall(tc); err != nil {
		t.Fatal(err)
	}

	// Steer part carrying uploads, then a media part.
	steer := MessagePart{Kind: MessagePartSteer, Text: "go", SteerAttachments: []valueobject.Attachment{mapTestAttachment(t, "file:///src/steer.png")}}
	media := NewMediaPart(mapTestAttachment(t, "file:///src/media.png"))
	// Parts are appended through the exported field only inside the
	// package — assign directly.
	m2 := m
	m2.parts = append(append([]MessagePart{}, m.parts...), steer, media)

	calls := 0
	mapped := m2.MapAttachmentReferences(func(a valueobject.Attachment) valueobject.Attachment {
		calls++
		out, err := valueobject.NewAttachment("mapped://"+a.URI(), a.MediaType())
		if err != nil {
			t.Fatal(err)
		}
		out.SetName(a.Name())
		return out
	})

	if calls != 5 {
		t.Fatalf("callback saw %d attachments, want 5", calls)
	}
	if got := mapped.Attachments()[0].URI(); got != "mapped://file:///src/a.png" {
		t.Fatalf("attachment uri = %q", got)
	}
	if got := mapped.SentFiles()[0].URI(); got != "mapped://file:///src/sent.png" {
		t.Fatalf("sent file uri = %q", got)
	}
	if got := mapped.toolCalls[0].OutputAttachments()[0].URI(); got != "mapped://file:///src/tool.png" {
		t.Fatalf("tool output uri = %q", got)
	}
	var sawSteer, sawMedia bool
	for _, p := range mapped.parts {
		if p.Kind == MessagePartSteer && len(p.SteerAttachments) == 1 {
			sawSteer = p.SteerAttachments[0].URI() == "mapped://file:///src/steer.png"
		}
		if p.Kind == MessagePartMedia {
			if a, ok := p.Media(); ok {
				sawMedia = a.URI() == "mapped://file:///src/media.png" && a.Name() == "pic.png"
			}
		}
	}
	if !sawSteer || !sawMedia {
		t.Fatalf("parts not mapped: steer=%v media=%v", sawSteer, sawMedia)
	}

	// The receiver kept its original references.
	if m2.Attachments()[0].URI() != "file:///src/a.png" ||
		m2.SentFiles()[0].URI() != "file:///src/sent.png" ||
		m2.toolCalls[0].OutputAttachments()[0].URI() != "file:///src/tool.png" {
		t.Fatal("mapping mutated the receiver")
	}
	for _, p := range m2.parts {
		if p.Kind == MessagePartMedia {
			if a, ok := p.Media(); ok && a.URI() != "file:///src/media.png" {
				t.Fatal("media part mutated on the receiver")
			}
		}
	}
}

func TestMapAttachmentReferencesNilFnReturnsReceiver(t *testing.T) {
	m, err := NewMessage(enum.RoleUser, "hi")
	if err != nil {
		t.Fatal(err)
	}
	if got := m.MapAttachmentReferences(nil); got.Content() != "hi" {
		t.Fatal("nil mapper changed the message")
	}
}
