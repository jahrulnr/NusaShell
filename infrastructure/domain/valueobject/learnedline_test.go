package valueobject

import (
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestNewLearnedLine(t *testing.T) {
	now := time.Date(2026, 3, 10, 4, 0, 0, 0, time.UTC)
	l, err := NewLearnedLine("", enum.LearnedKindAbout, "  Writes in casual Indonesian.  ", "casual Indonesian", "m_1", now)
	if err != nil {
		t.Fatal(err)
	}
	if l.ID() == "" || !strings.HasPrefix(l.ID(), "ll_") {
		t.Fatalf("id %q", l.ID())
	}
	if l.Text() != "Writes in casual Indonesian." || l.Kind() != enum.LearnedKindAbout {
		t.Fatalf("line = %+v", l)
	}
	if l.Evidence() != "casual Indonesian" || l.EvidenceMessageID() != "m_1" {
		t.Fatalf("evidence = %q / %q", l.Evidence(), l.EvidenceMessageID())
	}
	if !l.CreatedAt().Equal(now) || !l.UpdatedAt().Equal(now) {
		t.Fatalf("times = %v / %v", l.CreatedAt(), l.UpdatedAt())
	}

	for _, bad := range []struct {
		name string
		kind enum.LearnedKind
		text string
	}{
		{"bad kind", enum.LearnedKind("bogus"), "text"},
		{"empty text", enum.LearnedKindAbout, "   "},
		{"overlong", enum.LearnedKindAbout, strings.Repeat("x", LearnedLineTextMax+1)},
	} {
		if _, err := NewLearnedLine("", bad.kind, bad.text, "ev", "", now); err == nil {
			t.Fatalf("%s: accepted", bad.name)
		}
	}
	// Exactly at the cap is fine.
	if _, err := NewLearnedLine("", enum.LearnedKindStyle, strings.Repeat("x", LearnedLineTextMax), "ev", "", now); err != nil {
		t.Fatalf("cap refused: %v", err)
	}
}

func TestLearnedLineUpdated(t *testing.T) {
	now := time.Date(2026, 3, 10, 4, 0, 0, 0, time.UTC)
	l, err := NewLearnedLine("ln_1", enum.LearnedKindStyle, "Keep it short.", "keep it short", "m_1", now)
	if err != nil {
		t.Fatal(err)
	}
	later := now.Add(time.Hour)
	u, err := l.Updated("Keep it very short.", "very short", "m_2", later)
	if err != nil {
		t.Fatal(err)
	}
	if u.ID() != "ln_1" || u.Kind() != enum.LearnedKindStyle || u.Text() != "Keep it very short." {
		t.Fatalf("updated = %+v", u)
	}
	if !u.CreatedAt().Equal(now) || !u.UpdatedAt().Equal(later) {
		t.Fatalf("times = %v / %v", u.CreatedAt(), u.UpdatedAt())
	}
	if _, err := l.Updated(strings.Repeat("x", LearnedLineTextMax+1), "ev", "", later); err == nil {
		t.Fatal("overlong update accepted")
	}
}
