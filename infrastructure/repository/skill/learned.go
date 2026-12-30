package reposkill

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// resetQuarantineName is the reserved hidden sibling the whole learned root
// is renamed to when a reset begins. It is deterministic: a crash between the
// rename and the permanent removal leaves exactly this marker, which the next
// reset or start knows how to finish. It lives beside the root, never inside
// it, so nothing that scans the root ever sees it.
const resetQuarantineName = ".skills-reset-quarantine"

// learnedDeletePrefix marks the hidden name a deleted skill's folder is
// renamed to inside the learned root before it is removed. The prefix keeps
// the folder out of the learned count and makes an interrupted delete
// recognizable at the next start.
const learnedDeletePrefix = ".delete-"

var _ drepo.LearnedSkills = (*Local)(nil)

// Dir is the learned root's absolute path.
func (s *Local) Dir() string {
	if s.nusashell == "" {
		return ""
	}
	abs, err := filepath.Abs(s.nusashell)
	if err != nil {
		return s.nusashell
	}
	return abs
}

// learnedFolderCount answers how many non-hidden folders dir holds; a
// missing dir counts as zero. The page's learned count and the reset's
// removed count are this one rule, so they can never disagree.
func learnedFolderCount(dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			n++
		}
	}
	return n, nil
}

// Count answers how many learned skill folders the root holds, hidden ones
// excluded; a missing root counts as zero.
func (s *Local) Count(ctx context.Context) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	root := s.Dir()
	if root == "" {
		return 0, nil
	}
	return learnedFolderCount(root)
}

// sweepLeftovers removes what an interrupted delete or reset left behind:
// the reset quarantine beside the root and every hidden delete folder inside
// it. It runs once at start; a failure leaves the debris for the next start
// or the next reset, neither of which can mistake it for a live skill.
func (s *Local) sweepLeftovers() {
	root := s.Dir()
	if root == "" {
		return
	}
	_ = os.RemoveAll(filepath.Join(filepath.Dir(root), resetQuarantineName))
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), learnedDeletePrefix) {
			_ = os.RemoveAll(filepath.Join(root, entry.Name()))
		}
	}
}

// Delete removes the folder that holds skill. digest is the one the caller
// read: the file is read again right before the folder moves, and a changed
// file answers a conflict. The folder must be a direct child of the learned
// root — a path that resolves anywhere else is refused rather than followed.
// The folder is renamed to a hidden name in the same root and then removed,
// so a crash leaves debris the next start sweeps instead of half a skill;
// a child that is a symlink loses the link, never its target.
func (s *Local) Delete(ctx context.Context, skill drepo.Skill, digest string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root := s.Dir()
	if root == "" {
		return apperror.New(400, "no nusashell root is configured", nil)
	}
	dir, err := s.learnedChild(skill.Path)
	if err != nil {
		return err
	}
	live := filepath.Join(dir, "SKILL.md")
	raw, err := readSkillFile(live)
	if err != nil {
		if os.IsNotExist(err) {
			return apperror.NewNotFoundError("the skill "+skill.Name, nil)
		}
		return apperror.New(500, "the skill's file cannot be read, so it cannot be deleted", err)
	}
	if valueobject.SkillDigest(string(raw)) != digest {
		return apperror.New(409, "the skill "+skill.Name+" changed since it was read, so nothing was deleted", nil)
	}
	hidden := filepath.Join(root, learnedDeletePrefix+filepath.Base(dir))
	if err := os.RemoveAll(hidden); err != nil {
		return err
	}
	if err := os.Rename(dir, hidden); err != nil {
		if os.IsNotExist(err) {
			return apperror.NewNotFoundError("the skill "+skill.Name, nil)
		}
		return err
	}
	if err := os.RemoveAll(hidden); err != nil {
		return err
	}
	s.changed(skill.Name, true)
	return nil
}

// learnedChild resolves the folder a catalog row points at and proves it is
// a direct child of the learned root. The check is lexical on the absolute
// path — the scanner only ever produces root/<entry>/SKILL.md — and a
// symlinked entry is allowed because the rename below moves the link itself,
// never what it points at.
func (s *Local) learnedChild(skillPath string) (string, error) {
	root := s.Dir()
	dir := filepath.Dir(skillPath)
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if filepath.Dir(abs) != root {
		return "", apperror.New(400, "the skill does not live in the learned root", nil)
	}
	return abs, nil
}

// Reset removes every learned skill and answers how many folders went. The
// live root is renamed to the reserved quarantine — the intent marker —
// before the empty root is recreated and the quarantine removed, so a crash
// can never leave "root gone" without the marker saying where the bytes
// went. A leftover quarantine or hidden delete folder is removed first, so
// a retried reset finishes what an interrupted one started. Other roots are
// never touched.
func (s *Local) Reset(ctx context.Context) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	root := s.Dir()
	if root == "" {
		return 0, apperror.New(400, "no nusashell root is configured", nil)
	}
	quarantine := filepath.Join(filepath.Dir(root), resetQuarantineName)

	// Finish or clear whatever an earlier attempt left: a standing
	// quarantine is removed outright — its bytes are already decided — and
	// hidden delete folders inside the live root go with the wipe anyway.
	if err := os.RemoveAll(quarantine); err != nil {
		return 0, err
	}
	info, err := os.Lstat(root)
	switch {
	case os.IsNotExist(err):
		// No live root — nothing to count, but the empty root is still owed.
	case err != nil:
		return 0, err
	case info.Mode()&os.ModeSymlink != 0 || !info.IsDir():
		return 0, apperror.New(500, "the learned skill root is not a real directory; refusing to reset", nil)
	default:
		if err := os.Rename(root, quarantine); err != nil {
			return 0, err
		}
	}
	// The count is read from the quarantine — exactly the bytes the wipe
	// removes — with the same rule the page's learned count reports.
	removed, err := learnedFolderCount(quarantine)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(root, 0755); err != nil {
		return removed, err
	}
	if err := os.RemoveAll(quarantine); err != nil {
		return removed, apperror.New(500, "the learned library was reset, but the quarantined files could not be removed; retry the reset", err)
	}
	s.changed("", false)
	return removed, nil
}
