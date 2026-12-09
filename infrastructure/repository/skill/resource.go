package reposkill

import (
	"bytes"
	"context"
	"fmt"
	"io"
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
// loading an unbounded file into memory.
const skillResourceCap = 256 << 10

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
