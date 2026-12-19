package reposkill

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func manifestTestDoc(files ...valueobject.SkillFile) drepo.SkillDocument {
	return drepo.SkillDocument{
		Name:        "release-notes",
		Description: "Use when writing release notes",
		Body:        "## Steps\n1. read the log\n2. group by area",
		Files:       files,
	}
}

func manifestTestStore(t *testing.T) (*Local, string) {
	t.Helper()
	root := t.TempDir()
	return NewLocal("", root, "", nil), root
}

func readOut(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

func TestWriteManifestPublishesTheWholeSkill(t *testing.T) {
	store, root := manifestTestStore(t)
	doc := manifestTestDoc(
		valueobject.SkillFile{Path: "references/api.md", Content: "# API\nGET /v1"},
		valueobject.SkillFile{Path: "assets/style.css", Content: "body { margin: 0 }"},
		valueobject.SkillFile{Path: "scripts/deep/run.sh", Content: "#!/bin/sh\necho hi\n"},
	)
	written, err := store.WriteManifest(context.Background(), enum.SkillRootNusashell, doc, nil, "")
	if err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	dir := filepath.Join(root, "release-notes")
	for rel, want := range map[string]string{
		"SKILL.md":            readOut(t, written.Path),
		"references/api.md":   "# API\nGET /v1",
		"assets/style.css":    "body { margin: 0 }",
		"scripts/deep/run.sh": "#!/bin/sh\necho hi\n",
	} {
		if got := readOut(t, filepath.Join(dir, filepath.FromSlash(rel))); got != want {
			t.Errorf("%s = %q, want %q", rel, got, want)
		}
	}
	// Every manifest file is plain 0644 text.
	info, err := os.Stat(filepath.Join(dir, "references", "api.md"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0644 {
		t.Errorf("supporting file mode = %o, want 644", info.Mode().Perm())
	}
	// ReadFiles is the pre-image read: the same bytes, keyed by slash path.
	files, err := store.ReadFiles(context.Background(), enum.SkillRootNusashell, "release-notes")
	if err != nil {
		t.Fatalf("read files: %v", err)
	}
	if len(files) != 3 || files["references/api.md"] != "# API\nGET /v1" || files["assets/style.css"] != "body { margin: 0 }" || files["scripts/deep/run.sh"] != "#!/bin/sh\necho hi\n" {
		t.Fatalf("ReadFiles = %v", files)
	}
	// The recorded digest is the manifest digest — a supporting-file-only
	// change moves it.
	if written.Digest != valueobject.SkillManifestDigest(readOut(t, written.Path), doc.Files) {
		t.Errorf("written digest %q is not the manifest digest", written.Digest)
	}
	onDisk, _, err := manifestDigestOnDisk(dir, written.Path)
	if err != nil || onDisk != written.Digest {
		t.Fatalf("disk manifest digest = %q, %v; want %q", onDisk, err, written.Digest)
	}
	// And the catalog reports the same identity.
	catalog, err := store.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Skills) != 1 || catalog.Skills[0].Digest != written.Digest {
		t.Fatalf("catalog = %+v, want one skill at the manifest digest", catalog.Skills)
	}
}

func TestWriteManifestRewriteOverwritesAndSweeps(t *testing.T) {
	store, root := manifestTestStore(t)
	ctx := context.Background()
	v1 := manifestTestDoc(
		valueobject.SkillFile{Path: "references/api.md", Content: "one"},
		valueobject.SkillFile{Path: "templates/report.txt", Content: "template"},
	)
	first, err := store.WriteManifest(ctx, enum.SkillRootNusashell, v1, nil, "")
	if err != nil {
		t.Fatalf("write v1: %v", err)
	}
	// v2 keeps one file with new bytes, drops the other, and adds a script.
	// The drop is the recorded removal: only paths the caller names may go.
	v2 := manifestTestDoc(
		valueobject.SkillFile{Path: "references/api.md", Content: "two"},
		valueobject.SkillFile{Path: "scripts/run.sh", Content: "run"},
	)
	v2.Body = "## Steps\n1. changed"
	second, err := store.WriteManifest(ctx, enum.SkillRootNusashell, v2, map[string]string{"templates/report.txt": "template"}, first.Digest)
	if err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	dir := filepath.Join(root, "release-notes")
	if got := readOut(t, filepath.Join(dir, "references", "api.md")); got != "two" {
		t.Errorf("overwritten file = %q, want two", got)
	}
	if got := readOut(t, filepath.Join(dir, "scripts", "run.sh")); got != "run" {
		t.Errorf("new file = %q, want run", got)
	}
	// The file the new manifest does not name is gone, and so is its emptied
	// class directory.
	if _, err := os.Lstat(filepath.Join(dir, "templates", "report.txt")); !os.IsNotExist(err) {
		t.Errorf("dropped file survived: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "templates")); !os.IsNotExist(err) {
		t.Errorf("emptied class directory survived: %v", err)
	}
	files, err := store.ReadFiles(ctx, enum.SkillRootNusashell, "release-notes")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("ReadFiles after sweep = %v, want exactly the new manifest", files)
	}
	if second.Digest == first.Digest {
		t.Error("the rewrite must move the manifest digest")
	}
	// A stale expectDigest is still a conflict.
	if _, err := store.WriteManifest(ctx, enum.SkillRootNusashell, v1, nil, first.Digest); writeStatus(err) != 409 {
		t.Fatalf("stale rewrite = %v, want 409", err)
	}
}

func TestWriteManifestRefusesWhatTheDomainRefuses(t *testing.T) {
	store, _ := manifestTestStore(t)
	ctx := context.Background()
	for _, c := range []struct {
		name  string
		files []valueobject.SkillFile
	}{
		{"escape", []valueobject.SkillFile{{Path: "../outside.txt", Content: "x"}}},
		{"absolute", []valueobject.SkillFile{{Path: "/etc/passwd", Content: "x"}}},
		{"wrong class", []valueobject.SkillFile{{Path: "agents/openai.yaml", Content: "x"}}},
		{"dotfile", []valueobject.SkillFile{{Path: "references/.env", Content: "x"}}},
		{"unclean", []valueobject.SkillFile{{Path: "references//a.txt", Content: "x"}}},
		{"too big", []valueobject.SkillFile{{Path: "references/big.txt", Content: strings.Repeat("a", aggregate.SkillFileMaxBytes+1)}}},
		{"not utf8", []valueobject.SkillFile{{Path: "references/bad.txt", Content: "bad \xff bytes"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := manifestTestDoc(c.files...)
			doc.Name = "skill-" + strings.ReplaceAll(c.name, " ", "-")
			if _, err := store.WriteManifest(ctx, enum.SkillRootNusashell, doc, nil, ""); writeStatus(err) != 400 {
				t.Fatalf("%s manifest = %v, want 400", c.name, err)
			}
		})
	}
}

func TestWriteManifestRefusesASymlinkedClass(t *testing.T) {
	store, root := manifestTestStore(t)
	ctx := context.Background()
	outside := t.TempDir()
	dir := filepath.Join(root, "release-notes")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "references")); err != nil {
		t.Fatal(err)
	}
	doc := manifestTestDoc(valueobject.SkillFile{Path: "references/api.md", Content: "x"})
	if _, err := store.WriteManifest(ctx, enum.SkillRootNusashell, doc, nil, ""); err == nil {
		t.Fatal("a symlinked class directory must refuse the write")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("the write escaped through the symlink: %v", entries)
	}
}

func TestReadFilesRefusesSymlinksAndOversize(t *testing.T) {
	store, root := manifestTestStore(t)
	ctx := context.Background()
	doc := manifestTestDoc(valueobject.SkillFile{Path: "references/api.md", Content: "x"})
	if _, err := store.WriteManifest(ctx, enum.SkillRootNusashell, doc, nil, ""); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "release-notes")
	// A symlink inside a class makes the manifest unreadable rather than
	// silently skipped.
	if err := os.Symlink("api.md", filepath.Join(dir, "references", "link.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReadFiles(ctx, enum.SkillRootNusashell, "release-notes"); err == nil {
		t.Fatal("ReadFiles must refuse a symlinked manifest file")
	}
	if err := os.Remove(filepath.Join(dir, "references", "link.md")); err != nil {
		t.Fatal(err)
	}
	// And an over-cap file does the same.
	if err := os.WriteFile(filepath.Join(dir, "references", "big.md"), []byte(strings.Repeat("a", aggregate.SkillFileMaxBytes+1)), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReadFiles(ctx, enum.SkillRootNusashell, "release-notes"); err == nil {
		t.Fatal("ReadFiles must refuse an over-cap manifest file")
	}
}

func TestReadFilesLeavesNonManifestEntriesAlone(t *testing.T) {
	store, root := manifestTestStore(t)
	ctx := context.Background()
	doc := manifestTestDoc(valueobject.SkillFile{Path: "references/api.md", Content: "x"})
	if _, err := store.WriteManifest(ctx, enum.SkillRootNusashell, doc, nil, ""); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "release-notes")
	// The owner's own notes — outside the classes and dotfiles inside them —
	// are not manifest files: ReadFiles does not see them and the write
	// sweep does not take them.
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("owner"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "references", ".hidden"), []byte("owner"), 0644); err != nil {
		t.Fatal(err)
	}
	files, err := store.ReadFiles(ctx, enum.SkillRootNusashell, "release-notes")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("ReadFiles = %v, want only the manifest file", files)
	}
	v2 := manifestTestDoc()
	v2.Body = "## Steps\n1. no files now"
	if _, err := store.WriteManifest(ctx, enum.SkillRootNusashell, v2, nil, ""); writeStatus(err) != 409 {
		t.Fatalf("create-only rewrite = %v, want 409", err)
	}
	// The sweep of a real rewrite — the recorded removal of the manifest
	// file — keeps both owner files.
	catalog, err := store.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	digest := catalog.Skills[0].Digest
	if _, err := store.WriteManifest(ctx, enum.SkillRootNusashell, v2, map[string]string{"references/api.md": "x"}, digest); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "references", "api.md")); !os.IsNotExist(err) {
		t.Errorf("recorded removal left api.md: %v", err)
	}
	if got := readOut(t, filepath.Join(dir, "notes.txt")); got != "owner" {
		t.Errorf("owner notes.txt = %q, want it kept", got)
	}
	if got := readOut(t, filepath.Join(dir, "references", ".hidden")); got != "owner" {
		t.Errorf("owner .hidden = %q, want it kept", got)
	}
}

func TestWriteManifestFileRestoresAStoredPreimage(t *testing.T) {
	store, root := manifestTestStore(t)
	ctx := context.Background()
	// The revert lane: exact SKILL.md bytes plus the stored supporting files,
	// restored verbatim — file-text rules do not re-judge the owner's own
	// earlier bytes, but path and size rules still hold.
	original := "---\nname: release-notes\ndescription: Use when writing release notes\n---\n\n## Steps\n1. old way\n2. older way\n"
	files := map[string]string{
		"references/old.md": "the pre-image",
		"scripts/old.sh":    "echo old",
	}
	written, err := store.WriteManifestFile(ctx, enum.SkillRootNusashell, original, files, nil, "")
	if err != nil {
		t.Fatalf("restore write: %v", err)
	}
	dir := filepath.Join(root, "release-notes")
	if got := readOut(t, filepath.Join(dir, "SKILL.md")); got != original {
		t.Errorf("SKILL.md = %q, want the exact pre-image bytes", got)
	}
	if got := readOut(t, filepath.Join(dir, "references", "old.md")); got != "the pre-image" {
		t.Errorf("supporting file = %q", got)
	}
	got, err := store.ReadFiles(ctx, enum.SkillRootNusashell, "release-notes")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["references/old.md"] != "the pre-image" || got["scripts/old.sh"] != "echo old" {
		t.Fatalf("ReadFiles = %v", got)
	}
	want := valueobject.SkillManifestDigest(original, manifestSlice(files))
	if written.Digest != want {
		t.Errorf("digest = %q, want %q", written.Digest, want)
	}
	// Path rules still apply on this lane.
	bad := map[string]string{"../escape.txt": "x"}
	if _, err := store.WriteManifestFile(ctx, enum.SkillRootNusashell, original, bad, nil, written.Digest); writeStatus(err) != 400 {
		t.Fatalf("bad-path restore = %v, want 400", err)
	}
}

func TestWriteFileKeepsTheManifestItFound(t *testing.T) {
	store, root := manifestTestStore(t)
	ctx := context.Background()
	doc := manifestTestDoc(valueobject.SkillFile{Path: "references/api.md", Content: "x"})
	first, err := store.WriteManifest(ctx, enum.SkillRootNusashell, doc, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	// The owner edits SKILL.md by hand; WriteFile publishes exactly those
	// bytes and the supporting files stay — they count toward the identity.
	edited := readOut(t, first.Path) + "\nowner note\n"
	second, err := store.WriteFile(ctx, enum.SkillRootNusashell, edited, first.Digest)
	if err != nil {
		t.Fatalf("write file: %v", err)
	}
	dir := filepath.Join(root, "release-notes")
	if got := readOut(t, filepath.Join(dir, "references", "api.md")); got != "x" {
		t.Errorf("supporting file = %q, want it kept", got)
	}
	want := valueobject.SkillManifestDigest(edited, doc.Files)
	if second.Digest != want {
		t.Errorf("digest = %q, want %q", second.Digest, want)
	}
}

func TestPrepareDeleteQuarantinesTheWholeManifest(t *testing.T) {
	store, root := manifestTestStore(t)
	ctx := context.Background()
	doc := manifestTestDoc(
		valueobject.SkillFile{Path: "references/api.md", Content: "x"},
		valueobject.SkillFile{Path: "scripts/run.sh", Content: "run"},
	)
	written, err := store.WriteManifest(ctx, enum.SkillRootNusashell, doc, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	// A stale digest refuses before anything moves.
	if _, err := store.PrepareDelete(ctx, enum.SkillRootNusashell, "release-notes", "stale"); writeStatus(err) != 409 {
		t.Fatalf("stale delete = %v, want 409", err)
	}
	deletion, err := store.PrepareDelete(ctx, enum.SkillRootNusashell, "release-notes", written.Digest)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	dir := filepath.Join(root, "release-notes")
	// Nothing manifest-shaped is live any more.
	for _, rel := range []string{"SKILL.md", "references/api.md", "scripts/run.sh"} {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Errorf("%s still live during quarantine: %v", rel, err)
		}
	}
	// Finish removes the quarantine — no orphans. The directory itself goes
	// too once nothing remains in it.
	if err := deletion.Finish(ctx); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("skill directory after finish: %v", err)
	}
	for _, e := range entries {
		t.Errorf("orphan left behind: %s", e.Name())
	}
}

// A crash between "supporting files published" and "SKILL.md renamed"
// leaves debris no recorded manifest names: the next compare-and-swap
// refuses it, and the catalog reports a digest no change ever recorded —
// the half state is never served as the valid skill.
func TestCrashBeforeTheCommitPointIsNeverARecordedState(t *testing.T) {
	store, root := manifestTestStore(t)
	ctx := context.Background()
	v1 := manifestTestDoc(valueobject.SkillFile{Path: "references/old.md", Content: "old"})
	first, err := store.WriteManifest(ctx, enum.SkillRootNusashell, v1, nil, "")
	if err != nil {
		t.Fatalf("write v1: %v", err)
	}
	dir := filepath.Join(root, "release-notes")
	// The crash window: the new manifest's supporting file is published,
	// SKILL.md is not — publishManifestFile is the same primitive the write
	// uses, called directly to stand in for the dead process.
	if err := publishManifestFile(dir, "references/new.md", "new"); err != nil {
		t.Fatalf("simulate crash debris: %v", err)
	}

	// (a) The next write with the old expectDigest fails: the half state's
	// manifest digest is not the recorded one.
	v2 := manifestTestDoc(valueobject.SkillFile{Path: "references/new.md", Content: "new"})
	v2.Body = "## Steps\n1. changed"
	if _, err := store.WriteManifest(ctx, enum.SkillRootNusashell, v2, map[string]string{"references/old.md": "old"}, first.Digest); writeStatus(err) != 409 {
		t.Fatalf("CAS over crash debris = %v, want 409", err)
	}

	// (b) The catalog reports the half state's own digest — never the
	// recorded manifest's, and never the digest the intended write would
	// have recorded either.
	catalog, err := store.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Skills) != 1 {
		t.Fatalf("catalog = %+v", catalog.Skills)
	}
	half := catalog.Skills[0].Digest
	if half == first.Digest {
		t.Fatal("the half-written manifest was served as the recorded skill")
	}
	rendered, _, err := store.Render(v2)
	if err != nil {
		t.Fatal(err)
	}
	intended := valueobject.SkillManifestDigest(rendered, v2.Files)
	if half == intended {
		t.Fatal("the half-written manifest was served as the intended skill")
	}
	// Read still serves the committed SKILL.md — the old, valid one.
	_, content, err := store.Read(ctx, "", "release-notes")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content, "## Steps\n1. read the log") {
		t.Errorf("SKILL.md after crash = %q, want the committed bytes", content)
	}
}

// A crash between "SKILL.md renamed" and "recorded removals swept" leaves
// the new commit point with the old manifest's files still on disk: again
// no recorded digest, again a refused CAS — the state the recovery pass
// finishes.
func TestCrashAfterTheCommitPointIsNeverARecordedState(t *testing.T) {
	store, root := manifestTestStore(t)
	ctx := context.Background()
	v1 := manifestTestDoc(valueobject.SkillFile{Path: "references/old.md", Content: "old"})
	first, err := store.WriteManifest(ctx, enum.SkillRootNusashell, v1, nil, "")
	if err != nil {
		t.Fatalf("write v1: %v", err)
	}
	v2 := manifestTestDoc(valueobject.SkillFile{Path: "references/new.md", Content: "new"})
	v2.Body = "## Steps\n1. changed"
	// The write commits SKILL.md but dies before sweeping old.md: publish
	// the new SKILL.md and supporting file by hand, leave the dropped file.
	dir := filepath.Join(root, "release-notes")
	rendered, _, err := store.Render(v2)
	if err != nil {
		t.Fatal(err)
	}
	if err := publishManifestFile(dir, "references/new.md", "new"); err != nil {
		t.Fatal(err)
	}
	if err := publishManifestFile(dir, "SKILL.md", rendered); err != nil {
		t.Fatal(err)
	}
	// old.md is still on disk — the sweep never ran.
	if _, err := os.Lstat(filepath.Join(dir, "references", "old.md")); err != nil {
		t.Fatalf("fixture: old.md missing: %v", err)
	}

	// The digest the committed change recorded covers only its own
	// manifest; disk holds one file more, so the next CAS with that digest
	// refuses.
	committed := valueobject.SkillManifestDigest(rendered, v2.Files)
	if _, err := store.WriteManifest(ctx, enum.SkillRootNusashell, v2, map[string]string{"references/old.md": "old"}, committed); writeStatus(err) != 409 {
		t.Fatalf("CAS over unswept debris = %v, want 409", err)
	}
	catalog, err := store.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if catalog.Skills[0].Digest == committed || catalog.Skills[0].Digest == first.Digest {
		t.Fatal("the unswept state was served as a recorded manifest")
	}
}

// The remove list is the whole sweep contract: only the recorded paths go,
// missing and invalid entries are ignored, a directory is never removed, and
// a class directory is cleaned only when the removals actually emptied it.
func TestWriteManifestRemovalsAreRecordedOnly(t *testing.T) {
	store, root := manifestTestStore(t)
	ctx := context.Background()
	doc := manifestTestDoc(
		valueobject.SkillFile{Path: "references/api.md", Content: "api"},
		valueobject.SkillFile{Path: "references/old.md", Content: "old"},
		valueobject.SkillFile{Path: "templates/tmpl.txt", Content: "tmpl"},
	)
	_, err := store.WriteManifest(ctx, enum.SkillRootNusashell, doc, nil, "")
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	dir := filepath.Join(root, "release-notes")
	// The owner's own file inside a class directory — in no manifest.
	if err := os.WriteFile(filepath.Join(dir, "references", "keep.md"), []byte("owner"), 0644); err != nil {
		t.Fatal(err)
	}
	// And a directory with content sitting where a recorded path might point.
	if err := os.MkdirAll(filepath.Join(dir, "scripts", "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scripts", "nested", "keep.txt"), []byte("owner"), 0644); err != nil {
		t.Fatal(err)
	}
	catalog, err := store.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	// Drop old.md and templates/tmpl.txt by record — each with the bytes the
	// record holds, since the sweep takes a path only while disk still matches;
	// keep.md, the scripts directory, and anything unlisted must survive.
	// Invalid and missing entries are ignored.
	remove := map[string]string{
		"references/old.md":     "old",
		"templates/tmpl.txt":    "tmpl",
		"references/missing.md": "nothing",
		"../escape.txt":         "x",
		"assets/x.txt":          "x",
		"scripts/nested":        "x",
	}
	next := manifestTestDoc(valueobject.SkillFile{Path: "references/api.md", Content: "api v2"})
	if _, err := store.WriteManifest(ctx, enum.SkillRootNusashell, next, remove, catalog.Skills[0].Digest); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	for _, rel := range []string{"references/old.md", "templates/tmpl.txt"} {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Errorf("recorded removal left %s: %v", rel, err)
		}
	}
	// templates emptied completely → the class directory goes.
	if _, err := os.Lstat(filepath.Join(dir, "templates")); !os.IsNotExist(err) {
		t.Errorf("emptied class directory survived: %v", err)
	}
	// references still holds api.md + keep.md → stays; scripts/nested is a
	// directory → untouched.
	for _, rel := range []string{"references/keep.md", "references/api.md", "scripts/nested"} {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Errorf("%s did not survive: %v", rel, err)
		}
	}
	files, err := store.ReadFiles(ctx, enum.SkillRootNusashell, "release-notes")
	if err != nil {
		t.Fatal(err)
	}
	// ReadFiles sees every class file — the owner file is part of the
	// manifest the digest covers, which is exactly why the digest stays
	// honest without deleting it.
	if files["references/keep.md"] != "owner" || files["references/api.md"] != "api v2" || len(files) != 3 {
		t.Fatalf("ReadFiles after removals = %v", files)
	}
}

func TestPrepareDeleteRestorePutsTheManifestBack(t *testing.T) {
	store, root := manifestTestStore(t)
	ctx := context.Background()
	doc := manifestTestDoc(
		valueobject.SkillFile{Path: "references/api.md", Content: "the bytes"},
	)
	written, err := store.WriteManifest(ctx, enum.SkillRootNusashell, doc, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	deletion, err := store.PrepareDelete(ctx, enum.SkillRootNusashell, "release-notes", written.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := deletion.Restore(ctx); err != nil {
		t.Fatalf("restore: %v", err)
	}
	dir := filepath.Join(root, "release-notes")
	if got := readOut(t, filepath.Join(dir, "SKILL.md")); got != readOut(t, written.Path) {
		t.Error("SKILL.md was not restored byte-identically")
	}
	files, err := store.ReadFiles(ctx, enum.SkillRootNusashell, "release-notes")
	if err != nil {
		t.Fatal(err)
	}
	if files["references/api.md"] != "the bytes" || len(files) != 1 {
		t.Fatalf("manifest files after restore = %v", files)
	}
	onDisk, exists, err := manifestDigestOnDisk(dir, filepath.Join(dir, "SKILL.md"))
	if err != nil || !exists || onDisk != written.Digest {
		t.Fatalf("restored manifest digest = %q exists=%v err=%v, want %q", onDisk, exists, err, written.Digest)
	}
}
