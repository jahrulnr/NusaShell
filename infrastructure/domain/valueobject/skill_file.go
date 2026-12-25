package valueobject

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
)

// SkillFile is one supporting file of a learned skill: a text file living
// under the skill's directory beside SKILL.md — references/, templates/,
// assets/, or scripts/. Path is relative to the skill directory and uses slash
// separators; Content is the exact text the file carries. Evidence is the
// citation the change that wrote the file rests on — provenance recorded
// with the proposal, never part of the file's identity: the manifest digest
// covers path and content only, so two identical files with different
// citations are the same file.
type SkillFile struct {
	Path     string             `json:"path"`
	Content  string             `json:"content"`
	Evidence *SkillFileEvidence `json:"evidence,omitempty"`
}

// SkillFileEvidence is the citation one supporting file carries: the same
// kinds a skill-level citation proves — the owner's words, a rewrite, two
// owner turns, or a call that ran — judged against the same turn facts. A
// scripts/ file rests on a call that executed; references/, templates/, and
// assets/ rest on the owner's own words, never raw tool output.
type SkillFileEvidence struct {
	Kind  string   `json:"kind"`
	Quote string   `json:"quote,omitempty"`
	Call  string   `json:"call,omitempty"`
	Tool  string   `json:"tool,omitempty"`
	Turns []string `json:"turns,omitempty"`
}

// manifestFile is the digest's view of one supporting file: path and
// content only. Evidence is admission provenance, not file identity, so it
// stays out of the hash — and out of the JSON shape every stored digest was
// computed over.
type manifestFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// SkillManifestDigest is the identity of a whole skill manifest: the exact
// SKILL.md bytes plus the supporting files, canonically ordered. A change to
// one supporting file moves it, which is what lets a patch be read against
// and a revert verified by the manifest rather than SKILL.md alone. A skill
// with no supporting files keeps the plain SKILL.md digest, so every digest
// stored before manifests existed still names the same file.
func SkillManifestDigest(skillMD string, files []SkillFile) string {
	if len(files) == 0 {
		return SkillDigest(skillMD)
	}
	sorted := slices.Clone(files)
	slices.SortFunc(sorted, func(a, b SkillFile) int { return strings.Compare(a.Path, b.Path) })
	manifest := make([]manifestFile, len(sorted))
	for i, f := range sorted {
		manifest[i] = manifestFile{Path: f.Path, Content: f.Content}
	}
	raw, err := json.Marshal(struct {
		Skill string         `json:"skill"`
		Files []manifestFile `json:"files"`
	}{skillMD, manifest})
	if err != nil {
		// SkillFile is two strings; marshaling cannot fail. Fall back to the
		// file digest rather than inventing a second identity scheme.
		return SkillDigest(skillMD)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ManifestRemovals is the sweep set a manifest write may delete: the paths
// the previous manifest recorded that the next one does not, sorted. It is
// computed from recorded manifests only — never from a directory walk — so a
// file the owner keeps inside a class directory, which no change ever
// recorded, is never on the list.
func ManifestRemovals(previous, next map[string]string) []string {
	var out []string
	for p := range previous {
		if _, kept := next[p]; !kept {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}
