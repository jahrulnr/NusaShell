package valueobject

import (
	"testing"
)

func TestSkillManifestDigestWithNoFilesIsTheFileDigest(t *testing.T) {
	md := "---\nname: x\n---\nbody"
	if got := SkillManifestDigest(md, nil); got != SkillDigest(md) {
		t.Fatalf("empty manifest digest %q, want the SKILL.md digest %q", got, SkillDigest(md))
	}
	if got := SkillManifestDigest(md, []SkillFile{}); got != SkillDigest(md) {
		t.Fatalf("empty slice digest %q, want the SKILL.md digest", got)
	}
}

func TestSkillManifestDigestIgnoresFileOrder(t *testing.T) {
	md := "skill bytes"
	a := SkillFile{Path: "references/a.md", Content: "one"}
	b := SkillFile{Path: "scripts/run.sh", Content: "two"}
	if SkillManifestDigest(md, []SkillFile{a, b}) != SkillManifestDigest(md, []SkillFile{b, a}) {
		t.Fatal("the manifest digest must not depend on the order files are listed")
	}
}

func TestSkillManifestDigestMovesWhenOnlyASupportingFileChanges(t *testing.T) {
	md := "skill bytes"
	before := []SkillFile{{Path: "references/a.md", Content: "one"}}
	after := []SkillFile{{Path: "references/a.md", Content: "two"}}
	if SkillManifestDigest(md, before) == SkillManifestDigest(md, after) {
		t.Fatal("a supporting-file-only change must move the manifest digest")
	}
	if SkillManifestDigest(md, before) == SkillManifestDigest(md, nil) {
		t.Fatal("adding a supporting file must move the manifest digest")
	}
	if SkillManifestDigest(md, before) == SkillManifestDigest("other bytes", before) {
		t.Fatal("a SKILL.md change must move the manifest digest")
	}
}

func TestManifestRemovalsIsTheRecordedDifference(t *testing.T) {
	previous := map[string]string{
		"references/a.md": "one",
		"references/b.md": "two",
		"scripts/run.sh":  "run",
	}
	next := map[string]string{
		"references/a.md": "one changed",
		"references/c.md": "three",
	}
	got := ManifestRemovals(previous, next)
	want := []string{"references/b.md", "scripts/run.sh"}
	if len(got) != len(want) {
		t.Fatalf("removals = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("removals = %v, want %v", got, want)
		}
	}
	// An empty previous removes nothing; an empty next removes everything
	// recorded — which is exactly what a revert to no supporting files does.
	if got := ManifestRemovals(nil, next); len(got) != 0 {
		t.Fatalf("empty previous = %v, want none", got)
	}
	if got := ManifestRemovals(previous, nil); len(got) != len(previous) {
		t.Fatalf("empty next = %v, want all %d recorded paths", got, len(previous))
	}
}
