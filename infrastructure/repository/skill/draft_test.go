package reposkill

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// skillDraftFile is a minimal valid SKILL.md for ReadDraft tests.
const skillDraftFile = "---\n" +
	"name: release-notes\n" +
	"description: Use when writing release notes\n" +
	"---\n" +
	"\n" +
	"## Steps\n" +
	"1. read `git log`\n" +
	"2. group by area\n" +
	"\n" +
	"## Verify\n" +
	"`git log --oneline` matches\n" +
	"\n" +
	"## Verified\n" +
	"- verified once\n"

func writeDraftFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadDraftReadsSkillAndFiles(t *testing.T) {
	dir := t.TempDir()
	writeDraftFile(t, dir, "SKILL.md", skillDraftFile)
	writeDraftFile(t, dir, "references/a.md", "# notes\n")

	store := NewLocal("", t.TempDir(), "", nil)
	draft, err := store.ReadDraft(context.Background(), dir)
	if err != nil {
		t.Fatalf("ReadDraft: %v", err)
	}
	if draft.Name != "release-notes" || draft.Description != "Use when writing release notes" {
		t.Fatalf("name/description = %q/%q", draft.Name, draft.Description)
	}
	if !slices.Equal(draft.FrontmatterKeys, []string{"name", "description"}) {
		t.Fatalf("frontmatter keys = %v", draft.FrontmatterKeys)
	}
	if !strings.HasPrefix(draft.Body, "## Steps") || strings.Contains(draft.Body, "---") {
		t.Fatalf("body = %q", draft.Body)
	}
	if len(draft.Files) != 1 || draft.Files[0].Path != "references/a.md" || draft.Files[0].Content != "# notes\n" {
		t.Fatalf("files = %+v", draft.Files)
	}
	if draft.Files[0].Evidence != nil {
		t.Fatal("a draft file must carry no evidence")
	}
}

func TestReadDraftMissingSkillMD(t *testing.T) {
	dir := t.TempDir()
	store := NewLocal("", t.TempDir(), "", nil)
	if _, err := store.ReadDraft(context.Background(), dir); err == nil {
		t.Fatal("a directory without SKILL.md was read")
	}
}

func TestReadDraftRefusesNonUTF8(t *testing.T) {
	dir := t.TempDir()
	writeDraftFile(t, dir, "SKILL.md", skillDraftFile)
	writeDraftFile(t, dir, "scripts/x.bin", "\xff\xfe\x00binary")

	store := NewLocal("", t.TempDir(), "", nil)
	if _, err := store.ReadDraft(context.Background(), dir); err == nil {
		t.Fatal("a non-UTF-8 file was read")
	}
}

func TestReadDraftSkipsSymlinkOutside(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("outside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeDraftFile(t, dir, "SKILL.md", skillDraftFile)
	writeDraftFile(t, dir, "references/keep.md", "kept\n")
	if err := os.Symlink(outside, filepath.Join(dir, "references", "out.md")); err != nil {
		t.Fatal(err)
	}

	store := NewLocal("", t.TempDir(), "", nil)
	draft, err := store.ReadDraft(context.Background(), dir)
	if err != nil {
		t.Fatalf("ReadDraft: %v", err)
	}
	if len(draft.Files) != 1 || draft.Files[0].Path != "references/keep.md" {
		t.Fatalf("files = %+v, want only references/keep.md", draft.Files)
	}
}

func TestReadDraftRefusesOverTotalCap(t *testing.T) {
	dir := t.TempDir()
	writeDraftFile(t, dir, "SKILL.md", skillDraftFile)
	writeDraftFile(t, dir, "references/big.txt", strings.Repeat("x", draftTotalMax))

	store := NewLocal("", t.TempDir(), "", nil)
	if _, err := store.ReadDraft(context.Background(), dir); err == nil {
		t.Fatal("a draft over 1 MiB in total was read")
	}
}
