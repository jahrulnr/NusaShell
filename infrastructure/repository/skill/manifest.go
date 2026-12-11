package reposkill

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// manifestClasses are the only directory classes a skill manifest's
// supporting files may live under, directly inside the skill directory.
var manifestClasses = []string{"references", "templates", "scripts"}

// manifestFile reports whether a slash-separated skill-relative path sits in
// a manifest class with no dotfile component — the same shape the domain's
// path rule demands, read back from disk where the writer and the sweeper
// both need it.
func manifestFileOK(p string) bool {
	parts := strings.Split(p, "/")
	if len(parts) < 2 {
		return false
	}
	cls := false
	for _, c := range manifestClasses {
		if parts[0] == c {
			cls = true
			break
		}
	}
	if !cls {
		return false
	}
	for _, part := range parts {
		if part == "" || strings.HasPrefix(part, ".") {
			return false
		}
	}
	return true
}

// manifestSlice converts the path-keyed map the ports carry into the sorted
// slice the digest and the checker consume.
func manifestSlice(files map[string]string) []valueobject.SkillFile {
	out := make([]valueobject.SkillFile, 0, len(files))
	for p, c := range files {
		out = append(out, valueobject.SkillFile{Path: p, Content: c})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// manifestMap is manifestSlice's inverse.
func manifestMap(files []valueobject.SkillFile) map[string]string {
	out := make(map[string]string, len(files))
	for _, f := range files {
		out[f.Path] = f.Content
	}
	return out
}

// readManifestFiles reads every manifest-eligible supporting file under dir:
// regular files inside the three classes whose every component is a non-dot
// name. Dotfiles — including the writer's own temp files — are invisible to
// the manifest, so the owner's hidden notes are never swept. A symlink or
// other non-regular entry, an over-cap file, or a class entry that is not a
// real directory refuses the whole read: a manifest that cannot be read
// honestly cannot be compared or restored.
func readManifestFiles(dir string) (map[string]string, error) {
	return readManifestFilesHidden(dir, false)
}

// readQuarantinedFiles reads the same manifest out of a prepared delete's
// hiding places: the .delete-<class> directories PrepareDelete renamed aside,
// reported under their live class names.
func readQuarantinedFiles(dir string) (map[string]string, error) {
	return readManifestFilesHidden(dir, true)
}

func readManifestFilesHidden(dir string, hidden bool) (map[string]string, error) {
	out := map[string]string{}
	total := 0
	for _, class := range manifestClasses {
		base := filepath.Join(dir, class)
		if hidden {
			base = filepath.Join(dir, ".delete-"+class)
		}
		info, err := os.Lstat(base)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, fmt.Errorf("%s is not a real directory", class)
		}
		err = filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if hidden {
				rel = strings.TrimPrefix(rel, ".delete-")
			}
			if entry.IsDir() {
				if !manifestFileOK(rel + "/x") {
					return filepath.SkipDir
				}
				return nil
			}
			if !manifestFileOK(rel) {
				return nil
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("%s is a symlink; a manifest file must be a real file", rel)
			}
			if !entry.Type().IsRegular() {
				return fmt.Errorf("%s is not a regular file", rel)
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if info.Size() > aggregate.SkillFileMaxBytes {
				return fmt.Errorf("%s is %d bytes; at most %d", rel, info.Size(), aggregate.SkillFileMaxBytes)
			}
			total += int(info.Size())
			if total > aggregate.SkillFilesMaxBytes {
				return fmt.Errorf("the supporting files exceed %d bytes", aggregate.SkillFilesMaxBytes)
			}
			raw, err := readSkillFile(path)
			if err != nil {
				return err
			}
			out[rel] = string(raw)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// manifestStateOnDisk is the manifest digest of what the skill directory
// currently holds — the live SKILL.md bytes plus every manifest file — with
// the file map it was computed over. exists reports whether SKILL.md is
// present at all.
func manifestStateOnDisk(dir, live string) (digest string, files map[string]string, exists bool, err error) {
	files, err = readManifestFiles(dir)
	if err != nil {
		return "", nil, false, err
	}
	raw, readErr := readSkillFile(live)
	if readErr != nil {
		if os.IsNotExist(readErr) {
			return "", files, false, nil
		}
		return "", nil, false, readErr
	}
	return valueobject.SkillManifestDigest(string(raw), manifestSlice(files)), files, true, nil
}

// manifestDigestOnDisk is manifestStateOnDisk's digest alone.
func manifestDigestOnDisk(dir, live string) (digest string, exists bool, err error) {
	digest, _, exists, err = manifestStateOnDisk(dir, live)
	return digest, exists, err
}

// checkManifestFiles applies the domain's manifest rules before anything
// touches disk. WriteManifest enforces every rule; WriteManifestFile — the
// exact-bytes lane a revert restores a stored pre-image through — enforces
// all but file-text, because a pre-image is the owner's own earlier bytes,
// restored verbatim rather than re-judged as new content.
func checkManifestFiles(files []valueobject.SkillFile, text bool) error {
	var msgs []string
	for _, v := range aggregate.CheckSkillFiles(files) {
		if v.Rule == aggregate.SkillRuleFileText && !text {
			continue
		}
		msgs = append(msgs, v.Message)
	}
	if len(msgs) > 0 {
		return apperror.New(400, "the skill manifest is invalid: "+strings.Join(msgs, "; "), nil)
	}
	return nil
}

// manifestPathClear refuses the write or removal of rel inside dir when any
// directory between them is a symlink or not a directory: a class the owner
// linked elsewhere would carry the operation outside the skill's
// confinement. Missing components are fine — the caller creates them.
func manifestPathClear(dir, dest string) error {
	for p := filepath.Dir(dest); p != dir && strings.HasPrefix(p, dir+string(os.PathSeparator)); p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err != nil {
			if os.IsNotExist(err) {
				break
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s sits under a symlink; a manifest file must stay inside the skill directory", dest)
		}
		if !info.IsDir() {
			return fmt.Errorf("%s sits under %s, which is not a directory", dest, p)
		}
	}
	return nil
}

// publishManifestFile writes one supporting file atomically inside the skill
// directory: a temp file beside it, fsync, chmod 0644, rename — the same
// discipline SKILL.md gets, so a reader never sees a partial file.
func publishManifestFile(dir, rel, content string) error {
	dest := filepath.Join(dir, filepath.FromSlash(rel))
	if err := manifestPathClear(dir, dest); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".skill-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dest)
}

// applyManifestRemovals deletes exactly the recorded paths in remove whose
// bytes on disk still equal the content the map records — each validated like
// a manifest path, missing or moved ones left alone, directories and anything
// the new manifest names never touched — then drops the class directories the
// removals actually emptied, deepest first. The content check is what makes a
// recorded path safe to name forever: a file the owner edited, or recreated
// at a path automation once used, no longer holds the recorded bytes and
// survives every sweep.
func applyManifestRemovals(dir string, keep map[string]bool, remove map[string]string) error {
	for rel, want := range remove {
		if keep[rel] || !manifestFileOK(rel) {
			continue
		}
		dest := filepath.Join(dir, filepath.FromSlash(rel))
		if err := manifestPathClear(dir, dest); err != nil {
			return err
		}
		info, err := os.Lstat(dest)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if !info.Mode().IsRegular() || info.Size() != int64(len(want)) {
			continue
		}
		raw, err := readSkillFile(dest)
		if err != nil {
			return err
		}
		if string(raw) != want {
			continue
		}
		if err := os.Remove(dest); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	for _, class := range manifestClasses {
		base := filepath.Join(dir, class)
		var dirs []string
		err := filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				dirs = append(dirs, path)
			}
			return nil
		})
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		for i := len(dirs) - 1; i >= 0; i-- {
			if entries, err := os.ReadDir(dirs[i]); err == nil && len(entries) == 0 {
				_ = os.Remove(dirs[i])
			}
		}
		// The class directory itself goes only when nothing remains — the
		// manifest never names it, but an emptied class is debris.
		if entries, err := os.ReadDir(base); err == nil && len(entries) == 0 {
			_ = os.Remove(base)
		}
	}
	return nil
}

// writeManifestCAS is the filesystem compare-and-swap every manifest write
// shares. The caller has already validated name, files, and rendered or exact
// SKILL.md bytes; this decides against what is on disk, publishes the
// supporting files first and SKILL.md last, then removes the recorded paths
// in remove. The digest it reports is the manifest the write leaves on disk:
// the named files plus whatever class files the remove list did not take —
// owner files included — so the recorded digest always names disk truth.
func (s *Local) writeManifestCAS(ctx context.Context, name, skillMD string, files []valueobject.SkillFile, remove map[string]string, expectDigest string) (drepo.SkillWritten, error) {
	written := drepo.SkillWritten{}
	if err := ctx.Err(); err != nil {
		return written, err
	}
	dir := filepath.Join(s.nusashell, name)
	live := filepath.Join(dir, "SKILL.md")
	written.Path = live
	if _, err := os.Lstat(filepath.Join(dir, deleteMark)); err == nil {
		return written, apperror.New(409, "an interrupted delete of "+name+" needs recovery before the skill can be written again", nil)
	} else if !os.IsNotExist(err) {
		return written, err
	}

	current, diskFiles, exists, err := manifestStateOnDisk(dir, live)
	if err != nil {
		return written, apperror.New(500, "the skill's manifest cannot be read, so it cannot be compared", err)
	}
	keep := map[string]bool{}
	result := make(map[string]string, len(diskFiles)+len(files))
	for p, c := range diskFiles {
		result[p] = c
	}
	for _, f := range files {
		keep[f.Path] = true
		result[f.Path] = f.Content
	}
	for rel, want := range remove {
		if !keep[rel] && manifestFileOK(rel) && diskFiles[rel] == want {
			delete(result, rel)
		}
	}
	written.Digest = valueobject.SkillManifestDigest(skillMD, manifestSlice(result))
	if exists && current == written.Digest {
		// The whole manifest already holds exactly the post-write state —
		// the retry of an accept whose commit failed. A successful no-op.
		return written, nil
	}
	if expectDigest == "" {
		if exists {
			return written, apperror.New(409, "the skill "+name+" already exists on disk", nil)
		}
	} else if !exists {
		return written, apperror.New(409, "the skill "+name+" is no longer on disk", nil)
	} else if current != expectDigest {
		return written, apperror.New(409, "the skill "+name+" changed since it was read", nil)
	}

	if err := os.MkdirAll(dir, 0755); err != nil {
		return written, err
	}
	for _, f := range files {
		if err := publishManifestFile(dir, f.Path, f.Content); err != nil {
			return written, err
		}
	}
	if err := publishManifestFile(dir, "SKILL.md", skillMD); err != nil {
		return written, err
	}
	// SKILL.md is the commit point: once it holds the new bytes, the recorded
	// removals are debris of the old manifest.
	if err := applyManifestRemovals(dir, keep, remove); err != nil {
		return written, err
	}
	return written, nil
}

// WriteManifest publishes the document's whole manifest under the port's
// compare-and-swap contract.
func (s *Local) WriteManifest(ctx context.Context, root enum.SkillRoot, doc drepo.SkillDocument, remove map[string]string, expectDigest string) (drepo.SkillWritten, error) {
	if err := checkManifestFiles(doc.Files, true); err != nil {
		return drepo.SkillWritten{}, err
	}
	rendered, _, err := s.Render(doc)
	if err != nil {
		return drepo.SkillWritten{}, err
	}
	return s.writeManifestDoc(ctx, root, doc.Name, rendered, doc.Files, remove, expectDigest)
}

// writeManifestDoc validates the name boundary and delegates to the CAS.
func (s *Local) writeManifestDoc(ctx context.Context, root enum.SkillRoot, name, skillMD string, files []valueobject.SkillFile, remove map[string]string, expectDigest string) (drepo.SkillWritten, error) {
	written := drepo.SkillWritten{}
	if root != enum.SkillRootNusashell {
		return written, apperror.New(400, "learned skills live in the nusashell root, not "+string(root), nil)
	}
	if s.nusashell == "" {
		return written, apperror.New(400, "no nusashell root is configured", nil)
	}
	if !writeNameClass.MatchString(name) {
		return written, apperror.New(400, "the skill's name is not a class-level filesystem name", nil)
	}
	return s.writeManifestCAS(ctx, name, skillMD, files, remove, expectDigest)
}

// WriteManifestFile publishes exact SKILL.md bytes plus the supporting files
// map. The name comes from the file's own frontmatter, as WriteFile parses
// it, so a stored pre-image lands under the name it always had.
func (s *Local) WriteManifestFile(ctx context.Context, root enum.SkillRoot, file string, files map[string]string, remove map[string]string, expectDigest string) (drepo.SkillWritten, error) {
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
	list := manifestSlice(files)
	if err := checkManifestFiles(list, false); err != nil {
		return written, err
	}
	return s.writeManifestDoc(ctx, root, doc.Name, file, list, remove, expectDigest)
}

// ReadFiles is the port's pre-image read: the manifest files under the named
// skill's directory, or an empty map when the skill or its classes are absent.
func (s *Local) ReadFiles(ctx context.Context, root enum.SkillRoot, name string) (map[string]string, error) {
	if root != enum.SkillRootNusashell {
		return nil, apperror.New(400, "learned skills live in the nusashell root, not "+string(root), nil)
	}
	if s.nusashell == "" {
		return nil, apperror.New(400, "no nusashell root is configured", nil)
	}
	if !writeNameClass.MatchString(name) {
		return nil, apperror.New(400, "the skill's name is not a class-level filesystem name", nil)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir := filepath.Join(s.nusashell, name)
	if _, err := os.Lstat(dir); err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	return readManifestFiles(dir)
}

// RemoveManifestFiles is the port's content-checked removal: exactly the
// recorded paths whose bytes still match, inside the named skill's directory.
// It never writes SKILL.md and removes the directory only when nothing —
// including files outside the manifest classes — remains.
func (s *Local) RemoveManifestFiles(ctx context.Context, root enum.SkillRoot, name string, remove map[string]string) error {
	if root != enum.SkillRootNusashell {
		return apperror.New(400, "learned skills live in the nusashell root, not "+string(root), nil)
	}
	if s.nusashell == "" {
		return apperror.New(400, "no nusashell root is configured", nil)
	}
	if !writeNameClass.MatchString(name) {
		return apperror.New(400, "the skill's name is not a class-level filesystem name", nil)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dir := filepath.Join(s.nusashell, name)
	if _, err := os.Lstat(dir); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := applyManifestRemovals(dir, nil, remove); err != nil {
		return err
	}
	// The class directories are already gone when emptied; the skill
	// directory itself goes only when the owner left nothing in it.
	if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
		_ = os.Remove(dir)
	}
	return nil
}

// DigestManifest is the manifest digest of the document WriteManifest would
// publish: the rendered SKILL.md plus its files.
func (s *Local) DigestManifest(doc drepo.SkillDocument) (string, error) {
	rendered, _, err := s.Render(doc)
	if err != nil {
		return "", err
	}
	return valueobject.SkillManifestDigest(rendered, doc.Files), nil
}
