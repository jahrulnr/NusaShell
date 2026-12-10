package aggregate

import (
	"strings"
	"testing"
	"time"
)

// A project's instructions are plain owner text with a byte cap: exactly
// the cap is stored as written, one byte more is refused instead of
// truncated, and whitespace-only text is no instructions at all.
func TestProjectInstructionsCapAndBlank(t *testing.T) {
	p, err := NewProject("p_1", "Site", []string{"/srv/app"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if p.Instructions() != "" {
		t.Fatalf("a new project carries instructions %q", p.Instructions())
	}
	atCap := strings.Repeat("x", ProjectInstructionsMax)
	if err := p.SetInstructions(atCap); err != nil {
		t.Fatalf("text at the cap was refused: %v", err)
	}
	if p.Instructions() != atCap {
		t.Fatalf("text at the cap was altered: stored %d bytes, want %d", len(p.Instructions()), len(atCap))
	}
	if err := p.SetInstructions(atCap + "x"); err == nil || !strings.Contains(err.Error(), "exceed 16 KiB") {
		t.Fatalf("over-cap error = %v, want the cap message", err)
	}
	if p.Instructions() != atCap {
		t.Fatal("a refused write replaced the stored instructions")
	}
	if err := p.SetInstructions("  \n\t "); err != nil {
		t.Fatal(err)
	}
	if p.Instructions() != "" {
		t.Fatalf("whitespace-only text stored %q, want empty", p.Instructions())
	}
	// Text is kept as written — the leading and trailing bytes the owner
	// typed stay, so an instruction's own layout survives a save.
	const written = "  Run go test ./... first.\n\nThen report.  "
	if err := p.SetInstructions(written); err != nil {
		t.Fatal(err)
	}
	if p.Instructions() != written {
		t.Fatalf("instructions = %q, want them as written", p.Instructions())
	}
}
