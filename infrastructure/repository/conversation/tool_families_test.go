package repoconversation

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The active tool-family set is room state like its title: it lands in
// meta.json, hydrates back onto the aggregate, and — because the field is
// omitempty — never appears on a room that activated nothing.
func TestToolFamiliesRoundTrip(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)

	c := newConv(t, "c_fam")
	c.ActivateToolFamilies("browser", "memory")
	if err := repo.Save(t.Context(), c); err != nil {
		t.Fatal(err)
	}

	got, err := repo.Load(t.Context(), "c_fam")
	if err != nil {
		t.Fatal(err)
	}
	if fams := got.ToolFamilies(); !slices.Equal(fams, []string{"browser", "memory"}) {
		t.Fatalf("Load ToolFamilies = %v, want [browser memory]", fams)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "c_fam", metaFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"toolFamilies":["browser","memory"]`) {
		t.Fatalf("meta.json lacks the encoded set: %s", raw)
	}

	plain := newConv(t, "c_plain")
	if err := repo.Save(t.Context(), plain); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(filepath.Join(dir, "c_plain", metaFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "toolFamilies") {
		t.Fatalf("empty set must be omitted by omitempty: %s", raw)
	}
}
