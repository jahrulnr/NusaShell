package reposkill

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// draftTotalMax bounds everything ReadDraft reads out of one staged skill
// directory — SKILL.md plus every supporting file.
const draftTotalMax = 1 << 20

// ReadDraft implements drepo.SkillDrafts: a staged skill directory read the
// way the validator needs it, confined by os.OpenRoot so a symlink that
// resolves outside dir is skipped rather than followed. dir is made
// absolute and its own symlinks resolved first, so containment checks compare
// real paths.
func (s *Local) ReadDraft(ctx context.Context, dir string) (drepo.SkillDraftDir, error) {
	var out drepo.SkillDraftDir
	if err := ctx.Err(); err != nil {
		return out, err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return out, err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return out, err
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return out, err
	}
	defer root.Close()

	raw, err := readDraftFile(root, "SKILL.md", skillFileCap+1)
	if err != nil {
		if os.IsNotExist(err) {
			return out, fmt.Errorf("%s: missing SKILL.md", abs)
		}
		return out, fmt.Errorf("%s/SKILL.md: %w", abs, err)
	}
	if len(raw) > skillFileCap {
		return out, fmt.Errorf("SKILL.md is %d bytes; at most %d", len(raw), skillFileCap)
	}
	if !utf8.Valid(raw) {
		return out, fmt.Errorf("SKILL.md is not UTF-8")
	}
	name, description, body, _, err := frontmatterFile(raw)
	if err != nil {
		return out, fmt.Errorf("SKILL.md: %w", err)
	}
	keys, err := draftFrontmatterKeys(raw)
	if err != nil {
		return out, fmt.Errorf("SKILL.md: %w", err)
	}
	out.Name, out.Description, out.Body, out.FrontmatterKeys = name, description, body, keys
	total := len(raw)

	err = filepath.WalkDir(abs, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(abs, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "SKILL.md" {
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			target, terr := filepath.EvalSymlinks(path)
			if terr != nil {
				return nil // dangling link: nothing to read
			}
			inside, ierr := filepath.Rel(abs, target)
			if ierr != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(os.PathSeparator)) {
				return nil // resolves outside the draft: skipped
			}
		}
		content, n, regular, err := readDraftContent(root, rel, draftTotalMax+1-int64(total))
		if err != nil {
			return err
		}
		if !regular {
			return nil
		}
		total += n
		if total > draftTotalMax {
			return fmt.Errorf("the draft exceeds %d bytes in total", draftTotalMax)
		}
		if !utf8.ValidString(content) {
			return fmt.Errorf("%s is not UTF-8", rel)
		}
		out.Files = append(out.Files, valueobject.SkillFile{Path: rel, Content: content})
		return nil
	})
	if err != nil {
		return drepo.SkillDraftDir{}, err
	}
	return out, nil
}

// readDraftFile opens name inside root non-blocking — a FIFO or device parked
// at the path cannot stall the read — and returns its bytes, bounded by
// limit+1 so the caller can tell an over-cap file from a full one.
func readDraftFile(root *os.Root, name string, limit int64) ([]byte, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file")
	}
	return io.ReadAll(io.LimitReader(f, limit))
}

// readDraftContent reads one walked file through the root. regular is false
// for anything that is not a plain file on disk — a FIFO, a device, a
// symlinked directory — which the walk simply skips. A symlink that resolves
// outside was already skipped by the walk's own check; one the root still
// refuses fails the read rather than silently dropping a file.
func readDraftContent(root *os.Root, rel string, remaining int64) (content string, n int, regular bool, err error) {
	raw, err := readDraftFile(root, rel, remaining)
	if err != nil {
		if info, statErr := root.Stat(rel); statErr == nil && !info.Mode().IsRegular() {
			return "", 0, false, nil
		}
		return "", 0, false, err
	}
	return string(raw), len(raw), true, nil
}

// draftFrontmatterKeys lists the frontmatter's top-level keys in file order.
// frontmatterFile already proved the block parses; the MapSlice decode keeps
// the order a map would drop, for the file-frontmatter rule's report.
func draftFrontmatterKeys(raw []byte) ([]string, error) {
	block, _, err := splitFrontmatter(strings.ReplaceAll(string(raw), "\r\n", "\n"))
	if err != nil {
		return nil, err
	}
	var doc yaml.MapSlice
	if err := yaml.Unmarshal([]byte(block), &doc); err != nil {
		return nil, fmt.Errorf("invalid frontmatter: %w", err)
	}
	keys := make([]string, 0, len(doc))
	for _, item := range doc {
		keys = append(keys, fmt.Sprint(item.Key))
	}
	return keys, nil
}
