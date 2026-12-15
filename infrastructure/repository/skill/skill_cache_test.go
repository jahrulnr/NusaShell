package reposkill

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// skillScanCounts records how often each discovery hook ran while it was
// installed by countSkillScanHooks.
type skillScanCounts struct {
	parses, digests, manifests int
}

// countSkillScanHooks swaps the three discovery hooks for counters for the
// rest of the test, restoring the production functions on cleanup.
func countSkillScanHooks(t *testing.T) *skillScanCounts {
	t.Helper()
	c := &skillScanCounts{}
	parse, digest, manifest := parseSkillFile, digestSkillManifest, readSkillManifest
	parseSkillFile = func(raw []byte) (string, string, string, map[string]any, error) {
		c.parses++
		return parse(raw)
	}
	digestSkillManifest = func(skillMD string, files []valueobject.SkillFile) string {
		c.digests++
		return digest(skillMD, files)
	}
	readSkillManifest = func(dir string) (map[string]string, error) {
		c.manifests++
		return manifest(dir)
	}
	t.Cleanup(func() { parseSkillFile, digestSkillManifest, readSkillManifest = parse, digest, manifest })
	return c
}

// learnedScanFixture is a nusashell root holding three valid skills, one of
// them with a references/ supporting file, plus the other roots ListAcross
// still walks (all empty).
type learnedScanFixture struct {
	home, nusashell, builtin, focus string
	store                           *Local
}

func learnedScanWorld(t *testing.T) *learnedScanFixture {
	t.Helper()
	f := &learnedScanFixture{
		home:      t.TempDir(),
		nusashell: t.TempDir(),
		builtin:   t.TempDir(),
		focus:     t.TempDir(),
	}
	writeSkill(t, f.nusashell, "alpha", "---\nname: alpha\ndescription: First skill\n---\nbody")
	writeSkill(t, f.nusashell, "beta", "---\nname: beta\ndescription: Second skill\nextra: field\n---\nbody")
	writeSkill(t, f.nusashell, "gamma", "---\nname: gamma\ndescription: Third skill\n---\nbody")
	refDir := filepath.Join(f.nusashell, "beta", "references")
	if err := os.MkdirAll(refDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(refDir, "notes.md"), []byte("reference notes"), 0644); err != nil {
		t.Fatal(err)
	}
	f.store = NewLocal(f.home, f.nusashell, f.builtin, nil)
	return f
}

func skillByName(t *testing.T, skills []drepo.Skill, name string) drepo.Skill {
	t.Helper()
	for _, s := range skills {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("skill %q not in catalog", name)
	return drepo.Skill{}
}

// Two scans of an unchanged learned root parse and digest each skill once:
// the second request still reads every byte live — the manifest reads prove
// it — but the parse and the manifest digest are reused because the bytes
// are identical.
func TestListAcrossReusesParseAndDigestForUnchangedLearnedSkills(t *testing.T) {
	f := learnedScanWorld(t)
	counts := countSkillScanHooks(t)

	first, _, err := f.store.ListAcross(t.Context(), f.focus, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := f.store.ListAcross(t.Context(), f.focus, nil)
	if err != nil {
		t.Fatal(err)
	}
	if counts.parses != 3 || counts.digests != 3 {
		t.Fatalf("unchanged rescan: parses=%d digests=%d, want 3 and 3", counts.parses, counts.digests)
	}
	if counts.manifests != 6 {
		t.Fatalf("manifest reads = %d, want 6 — supporting files are still read live", counts.manifests)
	}
	if !reflect.DeepEqual(first.Skills, second.Skills) || !reflect.DeepEqual(first.Diagnostics, second.Diagnostics) {
		t.Fatalf("second list differs from the first:\nfirst  %+v\nsecond %+v", first.Skills, second.Skills)
	}
}

// An edit made outside NusaShell is seen on the next request even when size
// and mtime are restored to their old values: only the bytes decide. The
// edited skill alone is parsed and digested again.
func TestListAcrossSeesAnEditWithRestoredMetadata(t *testing.T) {
	f := learnedScanWorld(t)
	counts := countSkillScanHooks(t)

	first, _, err := f.store.ListAcross(t.Context(), f.focus, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := skillByName(t, first.Skills, "beta")

	path := filepath.Join(f.nusashell, "beta", "SKILL.md")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	mtime := info.ModTime()
	edited := "---\nname: beta\ndescription: Second sk1ll\nextra: field\n---\nbody"
	if err := os.WriteFile(path, []byte(edited), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, time.Now(), mtime); err != nil {
		t.Fatal(err)
	}

	second, _, err := f.store.ListAcross(t.Context(), f.focus, nil)
	if err != nil {
		t.Fatal(err)
	}
	after := skillByName(t, second.Skills, "beta")
	if after.Description != "Second sk1ll" {
		t.Fatalf("edited description not seen: %q", after.Description)
	}
	if after.Digest == before.Digest {
		t.Fatal("edited SKILL.md kept the old digest")
	}
	for _, name := range []string{"alpha", "gamma"} {
		if skillByName(t, second.Skills, name).Digest != skillByName(t, first.Skills, name).Digest {
			t.Fatalf("unchanged skill %s moved digest", name)
		}
	}
	if counts.parses != 4 || counts.digests != 4 {
		t.Fatalf("after one edit: parses=%d digests=%d, want 4 and 4", counts.parses, counts.digests)
	}
}

// A change to a supporting file alone moves the learned skill's digest on
// the next request: the manifest is still read live, the parse is not
// repeated, and only that skill's digest is recomputed.
func TestListAcrossSeesASupportingFileEdit(t *testing.T) {
	f := learnedScanWorld(t)
	counts := countSkillScanHooks(t)

	first, _, err := f.store.ListAcross(t.Context(), f.focus, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := skillByName(t, first.Skills, "beta")

	ref := filepath.Join(f.nusashell, "beta", "references", "notes.md")
	if err := os.WriteFile(ref, []byte("edited reference notes"), 0644); err != nil {
		t.Fatal(err)
	}

	second, _, err := f.store.ListAcross(t.Context(), f.focus, nil)
	if err != nil {
		t.Fatal(err)
	}
	after := skillByName(t, second.Skills, "beta")
	if after.Digest == before.Digest {
		t.Fatal("edited supporting file kept the old digest")
	}
	if after.Description != before.Description {
		t.Fatalf("description changed without a SKILL.md edit: %q", after.Description)
	}
	if counts.parses != 3 {
		t.Fatalf("parses = %d, want 3 — SKILL.md bytes were unchanged", counts.parses)
	}
	if counts.digests != 4 {
		t.Fatalf("digests = %d, want 4 — only the edited manifest recomputes", counts.digests)
	}
}

// A skill deleted between requests drops out of the catalog and out of the
// root's cache table, so its entry cannot be reused by a later scan.
func TestListAcrossDropsADeletedSkillFromTheCache(t *testing.T) {
	f := learnedScanWorld(t)
	counts := countSkillScanHooks(t)

	if _, _, err := f.store.ListAcross(t.Context(), f.focus, nil); err != nil {
		t.Fatal(err)
	}
	abs, err := filepath.Abs(f.nusashell)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.store.skillScanSnapshot(abs); len(got) != 3 {
		t.Fatalf("cache holds %d entries after first scan, want 3", len(got))
	}

	if err := os.RemoveAll(filepath.Join(f.nusashell, "gamma")); err != nil {
		t.Fatal(err)
	}
	second, _, err := f.store.ListAcross(t.Context(), f.focus, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Skills) != 2 {
		t.Fatalf("catalog after delete = %d skills, want 2", len(second.Skills))
	}
	for _, s := range second.Skills {
		if s.Name == "gamma" {
			t.Fatal("deleted skill still catalogued")
		}
	}
	got := f.store.skillScanSnapshot(abs)
	if len(got) != 2 {
		t.Fatalf("cache holds %d entries after delete, want 2", len(got))
	}
	if _, ok := got[filepath.Join(abs, "gamma", "SKILL.md")]; ok {
		t.Fatal("deleted skill's cache entry survived")
	}
	if counts.parses != 3 || counts.digests != 3 {
		t.Fatalf("after delete: parses=%d digests=%d, want 3 and 3 — survivors reuse, the scan re-reads live", counts.parses, counts.digests)
	}
}

// The reset summary counts discoverable names only: malformed files and
// duplicate declarations collapse exactly as the catalog scan counts them,
// and no manifest read or digest runs for the count.
func TestResetSummaryCountsNamesWithoutManifestWork(t *testing.T) {
	f, d := resetWorld(t)
	f.learned(t, "alpha")
	f.learned(t, "beta")
	writeSkill(t, f.nusashell, "broken", "# plain markdown, no frontmatter\n")
	writeSkill(t, f.nusashell, "dup-a", "---\nname: dup\ndescription: first\n---\n")
	writeSkill(t, f.nusashell, "dup-b", "---\nname: dup\ndescription: second\n---\n")
	// The struct decode accepts this file, but the catalog's second decode
	// into a string-keyed map rejects the YAML-1.1 bool key — so the catalog
	// skips it, and the names-only count must skip it too.
	writeSkill(t, f.nusashell, "boolkey", "---\nname: boolkey\ndescription: bool key\ntrue: x\n---\n")
	counts := countSkillScanHooks(t)

	sum, err := d.ResetSummary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.LearnedSkills != 3 {
		t.Fatalf("LearnedSkills = %d, want 3 (2 valid + 1 duplicate name; malformed and bool-keyed skipped)", sum.LearnedSkills)
	}
	if counts.manifests != 0 || counts.digests != 0 || counts.parses != 0 {
		t.Fatalf("names-only count ran manifest=%d digest=%d parse=%d, want all 0", counts.manifests, counts.digests, counts.parses)
	}
}
