package reposkill

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// skillResourceCap bounds one supporting text file read through
// ReadResource. A skill's supporting prose past a quarter megabyte is
// misconfigured, not documentation, so the read refuses it rather than
// loading an unbounded file into memory. The tree's preview class uses the
// same bound: a file past it is metadata only.
const skillResourceCap = 256 << 10

// skillTreeCap bounds one ListResources answer: a skill directory holding
// more entries lists the first cap in path order and reports Truncated.
const skillTreeCap = 500

// skillPreviewSample is how much of a file's head the preview class reads:
// enough for a NUL byte or a broken UTF-8 sequence to show, bounded so a
// listing never pulls file bodies into memory.
const skillPreviewSample = 8 << 10

var _ drepo.SkillResources = (*Local)(nil)

// ReadResource reads one UTF-8 supporting text file from the selected
// skill's directory. The skill is selected through Read, so precedence and
// plugin expansion stay canonical and a plugin command entry has no skill
// directory to confine to. The path is confined to that directory by an
// os.Root, which also refuses symlink escapes.
func (s *Local) ReadResource(ctx context.Context, workspace, name, path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("skill resource path is empty")
	}
	if strings.ContainsRune(path, '\x00') {
		return "", fmt.Errorf("skill resource path contains NUL")
	}
	// Both separators are separators for validation: a backslash traversal
	// must not slip past on a slash-only check and then be reinterpreted
	// by a later layer.
	if strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`) || filepath.IsAbs(path) || (len(path) >= 2 && path[1] == ':') {
		return "", fmt.Errorf("skill resource path %q must be relative", path)
	}
	for _, seg := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return "", fmt.Errorf("skill resource path %q must not contain ..", path)
		}
	}
	skill, _, err := s.Read(ctx, workspace, name)
	if err != nil {
		return "", err
	}
	if skill.Command || filepath.Base(skill.Path) != "SKILL.md" {
		return "", fmt.Errorf("skill %q has no skill directory to read resources from", name)
	}
	rel := filepath.FromSlash(strings.ReplaceAll(path, `\`, "/"))
	if rel == "." || filepath.IsAbs(rel) {
		return "", fmt.Errorf("skill resource path %q is not a file", path)
	}
	root, err := os.OpenRoot(filepath.Dir(skill.Path))
	if err != nil {
		return "", err
	}
	defer root.Close()
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("skill resource %q is not a regular file", path)
	}
	if info.Size() > skillResourceCap {
		return "", fmt.Errorf("skill resource %q exceeds %d bytes", path, skillResourceCap)
	}
	raw, err := io.ReadAll(io.LimitReader(f, skillResourceCap+1))
	if err != nil {
		return "", err
	}
	if len(raw) > skillResourceCap {
		return "", fmt.Errorf("skill resource %q exceeds %d bytes", path, skillResourceCap)
	}
	if bytes.Contains(raw, []byte{0}) || !utf8.Valid(raw) {
		return "", fmt.Errorf("skill resource %q is not UTF-8 text", path)
	}
	return string(raw), nil
}

// ListResources lists the resolved skill's directory as tree metadata. The
// skill resolves through Read, so the tree is the one the effective catalog
// picked — a shadowed skill's directory is never walked. A plugin command
// row is a file, not a directory: its tree is the one file itself. The walk
// never follows a symlink out of the directory — os.Root refuses the escape
// and the entry is simply not listed — and it reads only each file's head
// sample for the preview class, never a body.
func (s *Local) ListResources(ctx context.Context, workspace, name string) (drepo.SkillResourceList, error) {
	skill, _, err := s.Read(ctx, workspace, name)
	if err != nil {
		return drepo.SkillResourceList{}, err
	}
	out := drepo.SkillResourceList{Resources: []drepo.SkillResource{}}
	if skill.Command || filepath.Base(skill.Path) != "SKILL.md" {
		node, err := s.resourceNode(skill.Path, filepath.Base(skill.Path))
		if err != nil {
			return drepo.SkillResourceList{}, err
		}
		out.Resources = append(out.Resources, node)
		return out, nil
	}
	dir := filepath.Dir(skill.Path)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return drepo.SkillResourceList{}, err
	}
	defer root.Close()
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		relOS, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if relOS == "." {
			return nil
		}
		if len(out.Resources) >= skillTreeCap {
			out.Truncated = true
			return fs.SkipAll
		}
		rel := filepath.ToSlash(relOS)
		if d.IsDir() {
			out.Resources = append(out.Resources, drepo.SkillResource{Path: rel, Kind: drepo.SkillResourceDir})
			return nil
		}
		// Regular files and contained symlinks both resolve through the
		// root: a link whose target escapes is refused there and never
		// listed, and a link to a directory has no children this walk
		// would reach, so only regular files become nodes.
		node, err := resourceNodeThrough(root, relOS, rel)
		if err != nil {
			return err
		}
		if node != nil {
			out.Resources = append(out.Resources, *node)
		}
		return nil
	})
	if err != nil {
		return drepo.SkillResourceList{}, err
	}
	return out, nil
}

// resourceNode is one command row's whole tree: the file itself, classified
// like any other.
func (s *Local) resourceNode(path, name string) (drepo.SkillResource, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return drepo.SkillResource{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return drepo.SkillResource{}, err
	}
	if !info.Mode().IsRegular() {
		return drepo.SkillResource{}, fmt.Errorf("skill resource %q is not a regular file", name)
	}
	return classifyResource(name, info.Size(), f)
}

// resourceNodeThrough opens rel inside root — refusing symlink escapes —
// and classifies it. A nil node means the entry is not a regular file (a
// symlink to a directory, say) and is not listed.
func resourceNodeThrough(root *os.Root, relOS, rel string) (*drepo.SkillResource, error) {
	f, err := root.OpenFile(relOS, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		// A symlink escape or an unreadable entry is not listed; the tree
		// stays honest about what it can show.
		return nil, nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	node, err := classifyResource(rel, info.Size(), f)
	if err != nil {
		return nil, err
	}
	return &node, nil
}

// classifyResource reads the file's head sample and names its preview
// class: binary when the sample holds a NUL byte or is not UTF-8, oversize
// past the preview bound, markdown for *.md, text for the rest. The sample
// may end mid-rune; up to four trailing bytes are backed off before the
// UTF-8 check so a cut multibyte character is not misread as binary.
func classifyResource(name string, size int64, f *os.File) (drepo.SkillResource, error) {
	head := make([]byte, skillPreviewSample)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	for i := 0; i < 4 && !utf8.Valid(head) && len(head) > 0; i++ {
		head = head[:len(head)-1]
	}
	preview := drepo.SkillPreviewText
	switch {
	case bytes.Contains(head, []byte{0}) || !utf8.Valid(head):
		preview = drepo.SkillPreviewBinary
	case size > skillResourceCap:
		preview = drepo.SkillPreviewOversize
	case strings.HasSuffix(strings.ToLower(name), ".md"):
		preview = drepo.SkillPreviewMarkdown
	}
	return drepo.SkillResource{Path: name, Kind: drepo.SkillResourceFile, Size: size, Preview: preview}, nil
}
