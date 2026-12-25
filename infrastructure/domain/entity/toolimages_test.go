package entity

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func mustAttachment(t *testing.T, uri, mediaType string) valueobject.Attachment {
	t.Helper()
	a, err := valueobject.NewAttachment(uri, mediaType)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

type toolCallSpec struct {
	id   string
	atts []valueobject.Attachment
}

// toolImageMsg builds an assistant message whose calls carry the given
// output attachments, in spec order.
func toolImageMsg(t *testing.T, specs ...toolCallSpec) Message {
	t.Helper()
	m, err := NewMessage(enum.RoleAssistant, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range specs {
		if err := m.AddToolCall(mustCall(t, s.id, "shot", `{}`, enum.TooltypeOrigin)); err != nil {
			t.Fatal(err)
		}
		if err := m.SetToolOutputAttachments(s.id, s.atts); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func wantKeys(t *testing.T, got map[string]bool, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("keep = %v, want %v", got, want)
	}
	for _, k := range want {
		if !got[k] {
			t.Fatalf("keep = %v, want %v", got, want)
		}
	}
}

func TestNewestToolImagesKeepsOnlyTheNewest(t *testing.T) {
	img := func() valueobject.Attachment { return mustAttachment(t, "file:///tmp/shot.png", "image/png") }
	history := []Message{
		toolImageMsg(t,
			toolCallSpec{"call_a", []valueobject.Attachment{img(), img()}},
			toolCallSpec{"call_b", []valueobject.Attachment{img()}}),
		toolImageMsg(t,
			toolCallSpec{"call_c", []valueobject.Attachment{img(), img()}}),
		toolImageMsg(t,
			toolCallSpec{"call_d", []valueobject.Attachment{img()}}),
	}
	// Five image outputs across four calls: the two newest by history
	// order are call_d's and call_c's last attachment.
	wantKeys(t, NewestToolImages(history), "call_d#0", "call_c#1")
}

func TestNewestToolImagesSkipsOtherModalities(t *testing.T) {
	img := mustAttachment(t, "file:///tmp/shot.png", "image/png")
	pdf := mustAttachment(t, "file:///tmp/doc.pdf", "application/pdf")
	audio := mustAttachment(t, "file:///tmp/voice.mp3", "audio/mpeg")
	history := []Message{toolImageMsg(t,
		toolCallSpec{"call_x", []valueobject.Attachment{img, pdf, img, audio}})}
	// The key indexes the attachment's slot in the call's outputs — the
	// second image sits at index 2, not 1, because the pdf does not count
	// but does occupy a slot.
	wantKeys(t, NewestToolImages(history), "call_x#0", "call_x#2")
}

func TestNewestToolImagesKeepsEverythingUnderTheCap(t *testing.T) {
	img := mustAttachment(t, "file:///tmp/shot.png", "image/png")
	pdf := mustAttachment(t, "file:///tmp/doc.pdf", "application/pdf")
	history := []Message{toolImageMsg(t,
		toolCallSpec{"call_a", []valueobject.Attachment{img}},
		toolCallSpec{"call_b", []valueobject.Attachment{pdf}})}
	wantKeys(t, NewestToolImages(history), "call_a#0")
}

func TestNewestToolImagesEmptyHistory(t *testing.T) {
	if got := NewestToolImages(nil); len(got) != 0 {
		t.Fatalf("keep = %v, want empty", got)
	}
	user, err := NewMessage(enum.RoleUser, "hi")
	if err != nil {
		t.Fatal(err)
	}
	if got := NewestToolImages([]Message{user}); len(got) != 0 {
		t.Fatalf("keep = %v, want empty", got)
	}
}
