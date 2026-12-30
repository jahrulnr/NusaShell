package valueobject

import (
	"crypto/sha256"
	"encoding/hex"
)

// SkillDigest is the sha256 of a skill's whole SKILL.md, frontmatter
// included. The file is what the owner reads and what a delete is
// compared against, so a digest of part of it would miss a change to the
// rest.
func SkillDigest(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}
