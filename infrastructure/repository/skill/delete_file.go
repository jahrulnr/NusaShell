package reposkill

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// deleteMark is the quarantine name inside the skill's own directory. It is
// deterministic: a second delete of one name must never hide a first
// interrupted one under another random name. The catalog cannot see the file
// as a skill because only SKILL.md is live.
const deleteMark = ".delete-SKILL.md"

// localSkillDelete is the filesystem handle behind one prepared delete. The
// ownership row decides whether recovery restores or finishes it; the handle
// carries no database state of its own. classes names the manifest-class
// directories the prepare moved under .delete-<class>.
type localSkillDelete struct {
	name       string
	dir        string
	live       string
	quarantine string
	classes    []string
}

func (d *localSkillDelete) Name() string { return d.name }

func (d *localSkillDelete) LiveExists(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	_, err := os.Lstat(d.live)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

// Finish removes the quarantined bytes — SKILL.md and every manifest-class
// directory — and then the directory when nothing else remains. A missing
// quarantine is already the outcome, so recovery is idempotent. Directory
// cleanup is deliberately after the file removal; a failure there leaves no
// live or hidden skill bytes behind.
func (d *localSkillDelete) Finish(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Remove(d.quarantine); err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, class := range d.classes {
		if err := os.RemoveAll(filepath.Join(d.dir, ".delete-"+class)); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(d.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(entries) != 0 {
		return nil
	}
	if err := os.Remove(d.dir); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Restore puts the quarantined bytes back only while the live name is still
// free. An occupied live path is never overwritten: it may be the owner's
// newer file, and the interrupted copy stays for manual attention.
func (d *localSkillDelete) Restore(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := os.Lstat(d.quarantine); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	// The class directories go back first and SKILL.md last: a failure
	// partway leaves the skill still hidden, and the retry resumes where it
	// stopped — a restored class is skipped because its quarantine is gone.
	for _, class := range d.classes {
		hidden := filepath.Join(d.dir, ".delete-"+class)
		live := filepath.Join(d.dir, class)
		if _, err := os.Lstat(hidden); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if _, err := os.Lstat(live); err == nil {
			return fmt.Errorf("the live %s directory was recreated while an interrupted delete was still restorable", class)
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(hidden, live); err != nil {
			return err
		}
	}
	if _, err := os.Lstat(d.live); err == nil {
		return fmt.Errorf("the live skill file was recreated while an interrupted delete was still restorable")
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.Rename(d.quarantine, d.live)
}

// PrepareDelete hides SKILL.md behind the restorable quarantine before the
// store decision commits. The digest is checked before the rename and again
// after it: an edit landing in the compare/rename window moves the same inode
// into quarantine, where the second read still catches it and the file is put
// back before anything permanent happens. A write-temp-rename editor can
// publish a new live file after that check; that smaller window is detected
// when it lands during preparation, but cannot be closed completely without a
// lock every editor honors. Finish never removes the replacement file.
func (s *Local) PrepareDelete(ctx context.Context, root enum.SkillRoot, name, expectDigest string) (drepo.SkillFileDelete, error) {
	if root != enum.SkillRootNusashell {
		return nil, apperror.New(400, "learned skills live in the nusashell root, not "+string(root), nil)
	}
	if s.nusashell == "" {
		return nil, apperror.New(400, "no nusashell root is configured", nil)
	}
	if !writeNameClass.MatchString(name) {
		return nil, apperror.New(400, "the skill's name is not a class-level filesystem name", nil)
	}
	if expectDigest == "" {
		return nil, apperror.New(400, "a delete names the digest of the file it deletes", nil)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir := filepath.Join(s.nusashell, name)
	live := filepath.Join(dir, "SKILL.md")
	quarantine := filepath.Join(dir, deleteMark)
	current, exists, err := manifestDigestOnDisk(dir, live)
	if err != nil {
		return nil, apperror.New(500, "the skill's manifest cannot be read, so it cannot be deleted", err)
	}
	if !exists {
		return nil, apperror.NewNotFoundError("the skill "+name, nil)
	}
	if current != expectDigest {
		return nil, apperror.New(409, "the skill "+name+" changed since it was read, so nothing was deleted", nil)
	}
	if _, err := os.Lstat(quarantine); err == nil {
		return nil, apperror.New(500, "an earlier interrupted delete of "+name+" needs recovery before it can be deleted again", nil)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := os.Rename(live, quarantine); err != nil {
		if os.IsNotExist(err) {
			return nil, apperror.NewNotFoundError("the skill "+name, nil)
		}
		return nil, err
	}
	// The manifest's supporting files quarantine beside SKILL.md: the whole
	// skill leaves the live tree, and Finish removes it without orphans.
	// Anything moved is put back if a later step refuses.
	var classes []string
	rollback := func(cause error) (drepo.SkillFileDelete, error) {
		for _, classe := range slices.Backward(classes) {
			_ = os.Rename(filepath.Join(dir, ".delete-"+classe), filepath.Join(dir, classe))
		}
		_ = os.Rename(quarantine, live)
		return nil, cause
	}
	for _, class := range manifestClasses {
		src := filepath.Join(dir, class)
		if _, err := os.Lstat(src); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return rollback(err)
		}
		if err := os.Rename(src, filepath.Join(dir, ".delete-"+class)); err != nil {
			return rollback(err)
		}
		classes = append(classes, class)
	}
	// A live SKILL.md reappearing during the prepare is the owner's newer
	// file: it must never be overwritten, so this refusal rolls nothing back
	// — the hidden copy stays quarantined and boot recovery discards it as
	// debris beside the live file.
	if _, err := os.Lstat(live); err == nil {
		return nil, apperror.New(409, "the skill "+name+" changed while it was being deleted, so nothing was deleted", nil)
	} else if !os.IsNotExist(err) {
		return rollback(err)
	}
	// The manifest is re-verified from the quarantined bytes: an edit that
	// landed in the compare/rename window moved different bytes into
	// quarantine, where the second digest still catches it and everything is
	// put back before anything permanent happens.
	moved, err := readSkillFile(quarantine)
	if err != nil {
		return rollback(apperror.New(500, "the skill file could not be verified while it was being deleted", err))
	}
	hidden, err := readQuarantinedFiles(dir)
	if err != nil {
		return rollback(err)
	}
	if after := valueobject.SkillManifestDigest(string(moved), manifestSlice(hidden)); after != current {
		return rollback(apperror.New(409, "the skill "+name+" changed while it was being deleted, so nothing was deleted", nil))
	}
	return &localSkillDelete{name: name, dir: dir, live: live, quarantine: quarantine, classes: classes}, nil
}

// PendingDeletes lists the interrupted deletes still visible in the learned
// root. Each handle belongs to one skill directory; the database decides
// whether recovery restores or finishes it.
func (s *Local) PendingDeletes(ctx context.Context, root enum.SkillRoot) ([]drepo.SkillFileDelete, error) {
	if root != enum.SkillRootNusashell {
		return nil, apperror.New(400, "learned skills live in the nusashell root, not "+string(root), nil)
	}
	if s.nusashell == "" {
		return nil, apperror.New(400, "no nusashell root is configured", nil)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(s.nusashell)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []drepo.SkillFileDelete
	for _, entry := range entries {
		if !entry.IsDir() || !writeNameClass.MatchString(entry.Name()) {
			continue
		}
		dir := filepath.Join(s.nusashell, entry.Name())
		quarantine := filepath.Join(dir, deleteMark)
		info, err := os.Lstat(quarantine)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("interrupted delete of %s is not a regular file", entry.Name())
		}
		// A prepare from before the manifest classes quarantined only
		// SKILL.md; one from after also hides .delete-<class> directories.
		// Recovery must know which exist to finish or restore them.
		var classes []string
		for _, class := range manifestClasses {
			if _, err := os.Lstat(filepath.Join(dir, ".delete-"+class)); err == nil {
				classes = append(classes, class)
			} else if !os.IsNotExist(err) {
				return nil, err
			}
		}
		out = append(out, &localSkillDelete{name: entry.Name(), dir: dir, live: filepath.Join(dir, "SKILL.md"), quarantine: quarantine, classes: classes})
	}
	return out, nil
}
