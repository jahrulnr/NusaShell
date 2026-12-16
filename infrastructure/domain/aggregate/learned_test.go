package aggregate

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

var learnNow = time.Date(2026, 3, 10, 4, 0, 0, 0, time.UTC)

func learnAdd(t *testing.T, p *LearnedProfile, kind enum.LearnedKind, text string) {
	t.Helper()
	if err := p.Add(kind, text, "evidence for "+text, "m_1", learnNow); err != nil {
		t.Fatal(err)
	}
}

func TestLearnedProfileAddUpdateDrop(t *testing.T) {
	p := NewLearnedProfile()
	learnAdd(t, p, enum.LearnedKindAbout, "Writes in casual Indonesian.")
	learnAdd(t, p, enum.LearnedKindStyle, "Keep answers short.")
	if got := len(p.Lines()); got != 2 {
		t.Fatalf("lines = %d", got)
	}
	id := p.Lines()[0].ID()

	// Update keeps id and kind, replaces text and evidence.
	if err := p.Update(id, "Writes mostly in Indonesian.", "mostly Indonesian", "m_2", learnNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	l := p.Lines()[0]
	if l.Text() != "Writes mostly in Indonesian." || l.Kind() != enum.LearnedKindAbout || l.EvidenceMessageID() != "m_2" {
		t.Fatalf("updated = %+v", l)
	}
	if !l.CreatedAt().Equal(learnNow) {
		t.Fatalf("createdAt moved: %v", l.CreatedAt())
	}

	// Drop removes; a second drop reports false.
	if !p.Drop(id) || p.Drop(id) {
		t.Fatal("drop did not report existence")
	}
	if got := len(p.Lines()); got != 1 {
		t.Fatalf("lines after drop = %d", got)
	}
}

func TestLearnedProfileCapsPerKind(t *testing.T) {
	p := NewLearnedProfile()
	for i := 0; i < LearnedProfileMaxPerKind; i++ {
		learnAdd(t, p, enum.LearnedKindAbout, fmt.Sprintf("about fact %d", i))
	}
	if err := p.Add(enum.LearnedKindAbout, "one more about", "ev", "", learnNow); !errors.Is(err, ErrLearnedFull) {
		t.Fatalf("13th about: %v", err)
	}
	// The other kind has its own cap.
	learnAdd(t, p, enum.LearnedKindStyle, "a style line")
	if got := p.count(enum.LearnedKindAbout); got != LearnedProfileMaxPerKind {
		t.Fatalf("about count = %d", got)
	}
}

func TestLearnedProfileDedupesNormalizedText(t *testing.T) {
	p := NewLearnedProfile()
	learnAdd(t, p, enum.LearnedKindAbout, "Writes in casual Indonesian.")
	for _, dup := range []string{
		"writes in casual indonesian.",     // case
		"  Writes   in casual Indonesian.", // whitespace
		"WRITES IN CASUAL INDONESIAN.",
	} {
		if err := p.Add(enum.LearnedKindAbout, dup, "ev", "", learnNow); !errors.Is(err, ErrLearnedDuplicate) {
			t.Fatalf("%q: %v", dup, err)
		}
	}
	// Same text under the other kind is a different line.
	learnAdd(t, p, enum.LearnedKindStyle, "Writes in casual Indonesian.")
	// Update into a duplicate inside the same kind is refused.
	learnAdd(t, p, enum.LearnedKindAbout, "Researches before fixing.")
	if err := p.Update(p.Lines()[2].ID(), "writes   in CASUAL indonesian.", "ev", "", learnNow); !errors.Is(err, ErrLearnedDuplicate) {
		t.Fatalf("update to duplicate: %v", err)
	}
	// Updating to its own text is not a self-collision.
	if err := p.Update(p.Lines()[0].ID(), "Writes in casual Indonesian.", "ev", "", learnNow); err != nil {
		t.Fatalf("self update refused: %v", err)
	}
}

func TestLearnedProfileRejectsBadInput(t *testing.T) {
	p := NewLearnedProfile()
	if err := p.Add(enum.LearnedKind("bogus"), "text", "ev", "", learnNow); err == nil {
		t.Fatal("bad kind accepted")
	}
	if err := p.Add(enum.LearnedKindAbout, strings.Repeat("x", 201), "ev", "", learnNow); err == nil {
		t.Fatal("overlong text accepted")
	}
	if err := p.Add(enum.LearnedKindAbout, "   ", "ev", "", learnNow); err == nil {
		t.Fatal("empty text accepted")
	}
	if err := p.Update("ll_missing", "text", "ev", "", learnNow); !errors.Is(err, ErrLearnedNotFound) {
		t.Fatalf("unknown update: %v", err)
	}
	if p.Drop("ll_missing") {
		t.Fatal("drop of a missing line reported true")
	}
}

func TestLearnedBlocksRender(t *testing.T) {
	p := NewLearnedProfile()
	learnAdd(t, p, enum.LearnedKindAbout, "Writes in casual Indonesian.")
	learnAdd(t, p, enum.LearnedKindStyle, "Keep answers short.")
	learnAdd(t, p, enum.LearnedKindAbout, "Researches before fixing.")
	lines := p.Lines()

	about := LearnedAboutBlock(lines)
	wantAbout := "## Learned about the owner\n" +
		"Taken from the owner's own messages. The owner's user.md and soul.md above win where they say something different. Check a note before you rely on it.\n" +
		"- Writes in casual Indonesian.\n- Researches before fixing."
	if about != wantAbout {
		t.Fatalf("about block:\n%s", about)
	}
	style := LearnedStyleBlock(lines)
	wantStyle := "## Learned style\n" +
		"How the owner likes to be answered, taken from the owner's own messages. This persona's own instructions win where they speak to the same thing.\n" +
		"- Keep answers short."
	if style != wantStyle {
		t.Fatalf("style block:\n%s", style)
	}
	// Empty kinds render nothing.
	if got := LearnedStyleBlock(lines[:1]); got != "" {
		t.Fatalf("style block with no style lines = %q", got)
	}
	if got := LearnedAboutBlock(nil); got != "" {
		t.Fatalf("about block with no lines = %q", got)
	}
}
