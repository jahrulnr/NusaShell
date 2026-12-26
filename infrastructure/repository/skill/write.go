package reposkill

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// writeNameClass is the filesystem boundary check: a learned skill's name
// becomes a directory, and only the class charset can never escape its root.
// It is boundary validation, not the domain rule — the domain owns what a
// skill name means; this check only protects the path join.
var writeNameClass = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// renderSkill is the one place a SKILL.md is born: YAML frontmatter carrying
// only name and description — the file stays portable, ownership lives in the
// database — then the body. frontmatter() parses it back, so writer and
// reader cannot drift apart.
func renderSkill(doc drepo.SkillDocument) (string, error) {
	meta := struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}{doc.Name, doc.Description}
	raw, err := yaml.Marshal(meta)
	if err != nil {
		return "", fmt.Errorf("render frontmatter: %w", err)
	}
	body := doc.Body
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	return "---\n" + string(raw) + "---\n\n" + body, nil
}

// Write renders the document and publishes its whole manifest atomically in
// the nusashell root: supporting files first, SKILL.md last — so a reader
// never sees a partial skill. It removes nothing: Write carries no recorded
// sweep set, so a file already in a class directory always survives it; the
// apply and revert lanes pass their recorded removals through
// WriteManifest/WriteManifestFile instead. The compare-and-swap contract is
// the port's, on the manifest digest: create-only on an empty
// expectDigest, replace only while the disk manifest still matches a
// non-empty one, and either way a manifest already holding exactly the
// written state is a successful no-op — the retry path of an accept whose
// commit failed.
//
// The digest check and the renames are not one filesystem transaction; a
// concurrent editor slipping into that gap is the race the design accepts,
// because the flip-to-user observation heals it on the next read.
func (s *Local) Write(ctx context.Context, root enum.SkillRoot, doc drepo.SkillDocument, expectDigest string) (drepo.SkillWritten, error) {
	return s.WriteManifest(ctx, root, doc, nil, expectDigest)
}

// Render is the exact SKILL.md Write would publish, and the digest of those
// bytes. It writes nothing.
func (s *Local) Render(doc drepo.SkillDocument) (string, string, error) {
	rendered, err := renderSkill(doc)
	if err != nil {
		return "", "", err
	}
	return rendered, valueobject.SkillDigest(rendered), nil
}

// Digest is the digest a document renders to: the value Write records for it,
// and the one a catalog read of the same file reports. It writes nothing.
func (s *Local) Digest(doc drepo.SkillDocument) (string, error) {
	_, digest, err := s.Render(doc)
	return digest, err
}

// ValidateFile parses exact SKILL.md bytes and applies the domain's skill-file
// rules. Op, kind, and evidence are proposal metadata, not file contents; the
// check supplies valid fixed values for them so only the file's own name,
// description, and body rules answer here.
func (s *Local) ValidateFile(file string) (drepo.SkillDocument, string, error) {
	if len(file) > aggregate.SkillBodyMax {
		return drepo.SkillDocument{}, "", apperror.New(400, fmt.Sprintf("the skill file is %d bytes; at most %d", len(file), aggregate.SkillBodyMax), nil)
	}
	name, description, body, fm, err := frontmatterFile([]byte(file))
	if err != nil {
		return drepo.SkillDocument{}, "", apperror.New(400, "the skill file cannot be parsed: "+err.Error(), nil)
	}
	if vs := aggregate.CheckSkillFileFrontmatter(frontmatterKeys(fm)); len(vs) > 0 {
		return drepo.SkillDocument{}, "", apperror.New(400, "the skill file is invalid: "+vs[0].Message, nil)
	}
	doc := drepo.SkillDocument{Name: name, Description: description, Body: body}
	vs := aggregate.CheckSkillDraft(aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: name, Description: description, Body: body,
		Evidence: "owner evidence", EvidenceKind: enum.SkillEvidenceRewrite,
	})
	if len(vs) > 0 {
		msgs := make([]string, len(vs))
		for i, v := range vs {
			msgs[i] = v.Message
		}
		return drepo.SkillDocument{}, "", apperror.New(400, "the skill file is invalid: "+strings.Join(msgs, "; "), nil)
	}
	return doc, valueobject.SkillDigest(file), nil
}

// DigestFile is the digest of exact file bytes.
func (s *Local) DigestFile(file string) string { return valueobject.SkillDigest(file) }

// WriteFile validates exact owner-edited SKILL.md bytes and publishes exactly
// those bytes. The supporting files already on disk are not this write's to
// touch: they stay, and the manifest digest the write records covers them.
func (s *Local) WriteFile(ctx context.Context, root enum.SkillRoot, file string, expectDigest string) (drepo.SkillWritten, error) {
	written := drepo.SkillWritten{}
	if root != enum.SkillRootNusashell {
		return written, apperror.New(400, "learned skills live in the nusashell root, not "+string(root), nil)
	}
	if s.nusashell == "" {
		return written, apperror.New(400, "no nusashell root is configured", nil)
	}
	doc, _, err := s.ValidateFile(file)
	if err != nil {
		return written, err
	}
	if !writeNameClass.MatchString(doc.Name) {
		return written, apperror.New(400, "the skill's name is not a class-level filesystem name", nil)
	}
	// The manifest this write leaves is the new SKILL.md plus whatever
	// supporting files the directory already holds — WriteFile edits one file,
	// it does not author the manifest.
	dir := filepath.Join(s.nusashell, doc.Name)
	files, err := readManifestFiles(dir)
	if err != nil {
		return written, apperror.New(500, "the skill's supporting files cannot be read, so the write cannot be compared", err)
	}
	list := manifestSlice(files)
	return s.writeManifestDoc(ctx, root, doc.Name, file, list, nil, expectDigest)
}

// Archive moves a skill's directory under .archive/ inside the same root,
// where List cannot see it: the .archive directory itself holds no SKILL.md,
// so discovery skips it. The archived directory keeps a timestamp suffix so
// one name can be archived more than once without losing either copy. The
// move is guarded by the digest the caller read: a file edited since is a 409
// and stays where it is, so an archive never takes bytes nobody decided on.
func (s *Local) Archive(ctx context.Context, root enum.SkillRoot, name, expectDigest string) error {
	if root != enum.SkillRootNusashell {
		return apperror.New(400, "learned skills live in the nusashell root, not "+string(root), nil)
	}
	if s.nusashell == "" {
		return apperror.New(400, "no nusashell root is configured", nil)
	}
	if !writeNameClass.MatchString(name) {
		return apperror.New(400, "the skill's name is not a class-level filesystem name", nil)
	}
	if expectDigest == "" {
		return apperror.New(400, "an archive names the digest of the file it archives", nil)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dir := filepath.Join(s.nusashell, name)
	live := filepath.Join(dir, "SKILL.md")
	current, exists, err := manifestDigestOnDisk(dir, live)
	if err != nil {
		return apperror.New(500, "the skill's manifest cannot be read, so it cannot be archived", err)
	}
	if !exists {
		return apperror.NewNotFoundError("the skill "+name, nil)
	}
	if current != expectDigest {
		return apperror.New(409, "the skill "+name+" changed since it was read, so nothing was archived", nil)
	}
	archive := filepath.Join(s.nusashell, ".archive")
	if err := os.MkdirAll(archive, 0755); err != nil {
		return err
	}
	dest := filepath.Join(archive, fmt.Sprintf("%s-%d", name, time.Now().UnixNano()))
	if err := os.Rename(dir, dest); err != nil {
		return err
	}
	s.changed("", false)
	return nil
}
