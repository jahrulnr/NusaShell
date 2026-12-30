package reposkill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const learnedSkillDoc = `---
name: demo
description: a demo skill
---

body
`

// learnedFixture builds a Local over a fresh learned root and returns the
// store and the root's path.
func learnedFixture(t *testing.T) (*Local, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "skills")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return NewLocal("", root, "", nil), root
}

func writeLearnedSkill(t *testing.T, root, dir, doc string) string {
	t.Helper()
	path := filepath.Join(root, dir)
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "SKILL.md"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(path, "SKILL.md")
}

func learnedSkill(t *testing.T, store *Local, name string) drepo.Skill {
	t.Helper()
	catalog, err := store.List(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, skill := range catalog.Skills {
		if skill.Name == name {
			return skill
		}
	}
	t.Fatalf("skill %q not listed: %+v", name, catalog.Skills)
	return drepo.Skill{}
}

// A learned skill is an ordinary file root: supporting files — binary,
// oversized, or numerous — are never read during discovery, so a folder
// carrying them beside a valid SKILL.md is still listed.
func TestLearnedRootListsSkillsWithHeavySupportFiles(t *testing.T) {
	store, root := learnedFixture(t)
	dir := filepath.Join(root, "demo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeLearnedSkill(t, root, "demo", learnedSkillDoc)
	if err := os.WriteFile(filepath.Join(dir, "logo.png"), []byte("\x89PNG\r\n\x1a\n"+strings.Repeat("x", 4096)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "big.bin"), make([]byte, 3<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		name := "ref" + strings.Repeat("x", 3) + string(rune('a'+i/26)) + string(rune('a'+i%26)) + ".txt"
		if err := os.WriteFile(filepath.Join(dir, name), []byte("note"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	skill := learnedSkill(t, store, "demo")
	if skill.Source != "nusashell" {
		t.Fatalf("source = %q, want nusashell", skill.Source)
	}
	if skill.Digest != valueobject.SkillDigest(learnedSkillDoc) {
		t.Fatal("digest is not the SKILL.md digest")
	}
}

// A folder whose frontmatter does not parse earns a diagnostic and does
// not hide the skills beside it.
func TestLearnedRootBrokenFrontmatterIsADiagnostic(t *testing.T) {
	store, root := learnedFixture(t)
	writeLearnedSkill(t, root, "good", learnedSkillDoc)
	writeLearnedSkill(t, root, "bad", "no frontmatter at all\n")

	catalog, err := store.List(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Skills) != 1 || catalog.Skills[0].Name != "demo" {
		t.Fatalf("skills = %+v, want only demo", catalog.Skills)
	}
	if len(catalog.Diagnostics) == 0 {
		t.Fatal("broken frontmatter produced no diagnostic")
	}
}

// Delete removes the folder the catalog row points at and reports the
// change; the digest the caller read is rechecked right before the move,
// so a file that changed since answers a conflict.
func TestLearnedDelete(t *testing.T) {
	store, root := learnedFixture(t)
	writeLearnedSkill(t, root, "demo", learnedSkillDoc)
	skill := learnedSkill(t, store, "demo")

	if err := store.Delete(t.Context(), skill, "stale-digest"); err == nil {
		t.Fatal("a changed digest must conflict")
	}
	if _, err := os.Stat(filepath.Join(root, "demo")); err != nil {
		t.Fatal("a refused delete removed the folder")
	}

	if err := store.Delete(t.Context(), skill, skill.Digest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "demo")); !os.IsNotExist(err) {
		t.Fatalf("deleted folder still present: %v", err)
	}
	catalog, err := store.List(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, skill := range catalog.Skills {
		if skill.Name == "demo" {
			t.Fatal("deleted skill still listed")
		}
	}
}

// The folder name need not match the frontmatter name: delete acts on the
// folder the catalog row's path resolves to.
func TestLearnedDeleteFolderNameDiffersFromSkillName(t *testing.T) {
	store, root := learnedFixture(t)
	writeLearnedSkill(t, root, "folder-x", `---
name: real-name
description: renamed folder
---
`)
	skill := learnedSkill(t, store, "real-name")
	if err := store.Delete(t.Context(), skill, skill.Digest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "folder-x")); !os.IsNotExist(err) {
		t.Fatalf("folder-x still present: %v", err)
	}
}

// A skill folder that is a symlink loses the link, never its target:
// delete renames the link itself and the folder it points at survives.
func TestLearnedDeleteSymlinkKeepsItsTarget(t *testing.T) {
	store, root := learnedFixture(t)
	target := t.TempDir()
	writeLearnedSkill(t, target, "real", learnedSkillDoc)
	link := filepath.Join(root, "linked")
	// The scanner follows the link for SKILL.md; make the link point at a
	// folder that holds one.
	if err := os.Symlink(filepath.Join(target, "real"), link); err != nil {
		t.Fatal(err)
	}
	skill := learnedSkill(t, store, "demo")
	if skill.Path == "" {
		t.Fatal("symlinked skill not discovered")
	}
	if err := store.Delete(t.Context(), skill, skill.Digest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(target, "real", "SKILL.md")); err != nil {
		t.Fatalf("the symlink's target was removed: %v", err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("the symlink itself survived: %v", err)
	}
}

// A path that is not a direct child of the learned root — including one
// that reaches outside through ".." — is refused rather than followed.
func TestLearnedDeleteRefusesPathsOutsideTheRoot(t *testing.T) {
	store, _ := learnedFixture(t)
	outside := t.TempDir()
	writeLearnedSkill(t, outside, "escape", learnedSkillDoc)
	catalog, err := store.List(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Skills) != 0 {
		t.Fatalf("outside root leaked into the catalog: %+v", catalog.Skills)
	}
	foreign := drepo.Skill{
		Name: "escape",
		Path: filepath.Join(outside, "escape", "SKILL.md"),
	}
	if err := store.Delete(t.Context(), foreign, ""); err == nil {
		t.Fatal("a path outside the learned root must be refused")
	}
	if _, err := os.Stat(filepath.Join(outside, "escape")); err != nil {
		t.Fatal("the refused delete touched the outside folder")
	}
}

// Reset removes every learned skill and answers the count; an empty
// library answers zero, and a leftover quarantine or hidden delete folder
// is cleared before the wipe.
func TestLearnedReset(t *testing.T) {
	store, root := learnedFixture(t)
	writeLearnedSkill(t, root, "one", learnedSkillDoc)
	writeLearnedSkill(t, root, "two", strings.Replace(learnedSkillDoc, "demo", "two", 1))
	// Debris an interrupted delete or reset leaves: a hidden folder inside
	// the root and the quarantine beside it.
	if err := os.MkdirAll(filepath.Join(root, ".delete-old"), 0o755); err != nil {
		t.Fatal(err)
	}
	quarantine := filepath.Join(filepath.Dir(root), resetQuarantineName)
	if err := os.MkdirAll(quarantine, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(quarantine, "leftover.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	removed, err := store.Reset(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if removed != 2 {
		t.Fatalf("removed = %d, want 2", removed)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("root not empty after reset: %v", entries)
	}
	if _, err := os.Lstat(quarantine); !os.IsNotExist(err) {
		t.Fatalf("quarantine survived: %v", err)
	}

	// An empty library answers zero and still leaves a real root.
	again, err := store.Reset(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if again != 0 {
		t.Fatalf("empty reset removed = %d, want 0", again)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		t.Fatalf("root missing after empty reset: %v", err)
	}
}

// NewLocal sweeps what an interrupted delete or reset left: the
// quarantine beside the root and hidden delete folders inside it.
func TestNewLocalSweepsLeftovers(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "skills")
	if err := os.MkdirAll(filepath.Join(root, ".delete-half"), 0o755); err != nil {
		t.Fatal(err)
	}
	quarantine := filepath.Join(base, resetQuarantineName)
	if err := os.MkdirAll(quarantine, 0o755); err != nil {
		t.Fatal(err)
	}
	NewLocal("", root, "", nil)
	if _, err := os.Lstat(filepath.Join(root, ".delete-half")); !os.IsNotExist(err) {
		t.Fatalf("hidden delete folder survived the sweep: %v", err)
	}
	if _, err := os.Lstat(quarantine); !os.IsNotExist(err) {
		t.Fatalf("quarantine survived the sweep: %v", err)
	}
}

// Delete and reset publish the same change notice a write does.
func TestLearnedWritesPublishOnChange(t *testing.T) {
	store, root := learnedFixture(t)
	var notices []string
	store.OnChange(func(id string, deleted bool) {
		notices = append(notices, id)
	})
	writeLearnedSkill(t, root, "demo", learnedSkillDoc)
	skill := learnedSkill(t, store, "demo")
	if err := store.Delete(t.Context(), skill, skill.Digest); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Reset(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(notices) != 2 {
		t.Fatalf("notices = %v, want delete + reset", notices)
	}
}
