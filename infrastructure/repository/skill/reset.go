package reposkill

import (
	"context"
	"os"
	"path/filepath"
	"runtime"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// resetQuarantineName is the reserved hidden sibling the whole learned root
// is renamed to when a reset begins. It is deterministic: a crash between the
// rename and the permanent removal leaves exactly this marker, which boot
// recovery and a retried reset know how to finish. It lives beside the root,
// never inside it, so nothing that scans the root ever sees it.
const resetQuarantineName = ".skills-reset-quarantine"

// ResetLearned wipes the learned library as one roll-forward decision. The
// live root is renamed to the reserved quarantine — the intent marker —
// before the database deletes commit, so a crash can never leave "rows gone,
// files live" or "files gone, rows live" without the marker saying which
// side finished. The proposal table loses every row, applying and decided
// included; the ownership table loses its nusashell rows. Only then is the
// quarantine removed permanently, and RemoveAll ever touches that path and
// nothing else. A marker already standing — an earlier reset interrupted, or
// one boot recovery has not reached — is finished rather than restarted: the
// live path, which suggest mode may already have recreated empty, is never
// touched. The parent directory is synced before the commit on Unix so the
// rename is durable ahead of the database truth — re-synced on a retry that
// finds the marker standing, since the first attempt's sync may be what
// failed — and synced again after the quarantine's removal, so a power loss
// cannot resurrect the marker and replay the wipe over post-reset data. A
// removal whose final sync cannot be confirmed keeps an in-process flag:
// writes fail closed and the summary keeps offering the reset until a retry
// settles it. Other platforms rely on the rename's own atomicity, the same
// pattern the per-skill quarantine accepts.
func (r *Deletions) ResetLearned(ctx context.Context) (drepo.SkillResetResult, error) {
	result, err := r.resetLearned(ctx)
	if err != nil {
		return result, err
	}
	r.changed("", false)
	return result, nil
}

// resetLearned is the wipe itself; RecoverReset calls it directly so boot
// recovery does not announce a write nobody made this session.
func (r *Deletions) resetLearned(ctx context.Context) (drepo.SkillResetResult, error) {
	// The file half cannot be rolled back, so the wipe finishes even when the
	// client disconnects — the same rule the per-skill delete follows.
	ctx = context.WithoutCancel(ctx)
	root, quarantine, err := r.resetPaths()
	if err != nil {
		return drepo.SkillResetResult{}, err
	}
	var result drepo.SkillResetResult

	qInfo, qErr := os.Lstat(quarantine)
	switch {
	case qErr == nil:
		if !qInfo.IsDir() || qInfo.Mode()&os.ModeSymlink != 0 {
			return result, apperror.New(500, "the reset quarantine is not a real directory; remove it by hand before retrying the reset", nil)
		}
		// The marker stands: an earlier wipe was interrupted — and the
		// parent sync that makes its rename durable may be the step that
		// failed, so it is established again before the database commits.
		if err := syncParentDir(quarantine); err != nil {
			return result, err
		}
		// Fall through to finish it — the database deletes are idempotent
		// and the quarantine removal is the only step still owed.
	case !os.IsNotExist(qErr):
		return result, qErr
	default:
		info, err := os.Lstat(root)
		switch {
		case os.IsNotExist(err):
			// No live root — off and observe modes never create one. The
			// database cleanup below is still owed.
		case err != nil:
			return result, err
		case info.Mode()&os.ModeSymlink != 0 || !info.IsDir():
			return result, apperror.New(500, "the learned skill root is not a real directory; refusing to reset", nil)
		default:
			if err := os.Rename(root, quarantine); err != nil {
				return result, err
			}
			if err := syncParentDir(root); err != nil {
				return result, err
			}
		}
	}

	// The count is read from the quarantine — exactly the bytes the wipe
	// removes — with the same discovery rule the summary reports, so the
	// dialog's number and the toast's number describe one set.
	names, err := discoverSkillNames(ctx, quarantine)
	if err != nil {
		return result, err
	}
	result.RemovedSkills = len(names)

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM skill_proposals`)
	if err != nil {
		return result, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return result, err
	}
	result.RemovedProposals = int(n)
	if _, err := tx.ExecContext(ctx, `DELETE FROM skill_ownership WHERE root = ?`, string(enum.SkillRootNusashell)); err != nil {
		return result, err
	}
	if err := tx.Commit(); err != nil {
		// The commit's outcome is ambiguous, and it does not matter which
		// side it landed on: the marker and the quarantine already stand, so
		// a retry or boot recovery redoes the idempotent deletes and finishes
		// the removal. Nothing is restored — the wipe is roll-forward only.
		return result, apperror.New(500, "the reset's database decision could not be confirmed; retry the reset or restart so recovery can finish it", err)
	}
	if err := os.RemoveAll(quarantine); err != nil {
		return result, apperror.New(500, "the reset was recorded, but the quarantined files could not be removed; retry the reset or restart so recovery can finish it", err)
	}
	// The removal must be as durable as the rename was: a power loss that
	// resurrected the marker would replay the wipe over whatever the library
	// holds by then. When the sync cannot be confirmed the reset still
	// stands — the flag fails later writes closed until a retry settles it.
	if err := syncParentDir(quarantine); err != nil {
		r.unsynced.Store(true)
		return result, apperror.New(500, "the learned library was reset, but confirming the wipe durable failed; retry the reset so a restart cannot replay it", err)
	}
	r.unsynced.Store(false)
	return result, nil
}

// ResetSummary answers what a reset would remove. It writes nothing and
// stays available while a wipe's marker stands, so the owner can always
// retry from the page.
func (r *Deletions) ResetSummary(ctx context.Context) (drepo.SkillResetSummary, error) {
	var sum drepo.SkillResetSummary
	root, quarantine, err := r.resetPaths()
	if err != nil {
		return sum, err
	}
	// Discoverable skills are counted in the live root only — the catalog's
	// shadowing rules never apply, because the reset takes every directory
	// the root holds, shadowed or not.
	names, err := discoverSkillNames(ctx, root)
	if err != nil {
		return sum, err
	}
	sum.LearnedSkills = len(names)
	if info, err := os.Lstat(root); err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
		if entries, err := os.ReadDir(root); err == nil && len(entries) > 0 {
			// Any entry at all — .archive, a hidden quarantine of a
			// per-skill delete, a malformed directory — is debris the reset
			// removes even when no skill parses.
			sum.Available = true
		}
	}
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM skill_proposals`).Scan(&sum.Proposals); err != nil {
		return sum, err
	}
	var owned int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM skill_ownership WHERE root = ?`, string(enum.SkillRootNusashell)).Scan(&owned); err != nil {
		return sum, err
	}
	if _, err := os.Lstat(quarantine); err == nil {
		// An interrupted wipe's marker: finishing it is always available.
		sum.Available = true
	} else if !os.IsNotExist(err) {
		return sum, err
	}
	sum.Available = sum.Available || sum.LearnedSkills > 0 || sum.Proposals > 0 || owned > 0 || r.unsynced.Load()
	return sum, nil
}

// CheckResetPending fails while an interrupted wipe's quarantine marker
// stands. Ordinary library writes call it before their write phase and
// refuse: a skill written beside a half-finished reset would be wiped by
// the settlement it raced, or survive as debris the page never showed.
func (r *Deletions) CheckResetPending(ctx context.Context) error {
	if r.root == "" {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.unsynced.Load() {
		return apperror.New(409, "a learned-skill reset is being settled; the library is unavailable until it finishes or the server restarts", nil)
	}
	_, err := os.Lstat(r.quarantine())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return apperror.New(409, "a learned-skill reset is being settled; the library is unavailable until it finishes or the server restarts", nil)
}

// RecoverReset finishes an interrupted wipe at boot, before the per-skill
// delete and manifest recoveries read the catalog: the database deletes are
// idempotent, so running them again settles whichever side of the commit the
// crash landed on, and only then are the quarantined bytes removed. A live
// root suggest mode already recreated is never touched — recovery finishes
// the marker, nothing else.
func (r *Deletions) RecoverReset(ctx context.Context) error {
	if r.root == "" {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	_, quarantine, err := r.resetPaths()
	if err != nil {
		return err
	}
	info, err := os.Lstat(quarantine)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return apperror.New(500, "the reset quarantine is not a real directory; remove it by hand", nil)
	}
	if _, err := r.resetLearned(ctx); err != nil {
		return err
	}
	return nil
}

// resetPaths validates the dedicated learned root and answers it with its
// quarantine sibling. The root may legitimately not exist — off and observe
// modes never create it — but when it does it must be a real directory, not
// a symlink that would carry the wipe outside the storage tree.
func (r *Deletions) resetPaths() (root, quarantine string, err error) {
	if r.root == "" {
		return "", "", apperror.New(500, "the learned skill root is not configured", nil)
	}
	info, err := os.Lstat(r.root)
	if err != nil && !os.IsNotExist(err) {
		return "", "", err
	}
	if err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.IsDir()) {
		return "", "", apperror.New(500, "the learned skill root is not a real directory; refusing to reset", nil)
	}
	return r.root, r.quarantine(), nil
}

// quarantine is the reserved hidden sibling of the learned root.
func (r *Deletions) quarantine() string {
	return filepath.Join(filepath.Dir(r.root), resetQuarantineName)
}

// syncParentDir fsyncs the directory holding path so a rename into or out of
// it is durable before the caller commits the matching database decision.
// Unix can sync a directory; Windows cannot, where the rename's own
// atomicity is the guarantee the per-skill quarantine already relies on.
func syncParentDir(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

var _ drepo.SkillResets = (*Deletions)(nil)
