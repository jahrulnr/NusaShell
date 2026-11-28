package reposkill

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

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
// carries no database state of its own.
type localSkillDelete struct {
	name       string
	dir        string
	live       string
	quarantine string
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

// Finish removes the quarantined bytes and then the directory when nothing
// else remains. A missing quarantine is already the outcome, so recovery is
// idempotent. Directory cleanup is deliberately after the file removal; a
// failure there leaves no live or hidden skill bytes behind.
func (d *localSkillDelete) Finish(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Remove(d.quarantine); err != nil && !os.IsNotExist(err) {
		return err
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
	current, err := readSkillFile(live)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, apperror.NewNotFoundError("the skill "+name, nil)
		}
		return nil, err
	}
	if valueobject.SkillDigest(string(current)) != expectDigest {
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
	moved, err := readSkillFile(quarantine)
	if err != nil {
		restoreErr := os.Rename(quarantine, live)
		return nil, apperror.New(500, "the skill file could not be verified while it was being deleted", errors.Join(err, restoreErr))
	}
	if valueobject.SkillDigest(string(moved)) != expectDigest {
		if restoreErr := os.Rename(quarantine, live); restoreErr != nil {
			return nil, apperror.New(500, "the skill changed while it was being deleted, and restoring it failed; restart the server so recovery can inspect the hidden file", restoreErr)
		}
		return nil, apperror.New(409, "the skill "+name+" changed since it was read, so nothing was deleted", nil)
	}
	if _, err := os.Lstat(live); err == nil {
		// An atomic-replacement editor published a new inode while the old one
		// was being verified. That new file is the owner's newer bytes, so it
		// must never be removed; the transaction rolls this refusal back and
		// boot recovery treats the hidden old copy as debris beside a live file.
		return nil, apperror.New(409, "the skill "+name+" changed while it was being deleted, so nothing was deleted", nil)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return &localSkillDelete{name: name, dir: dir, live: live, quarantine: quarantine}, nil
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
		out = append(out, &localSkillDelete{name: entry.Name(), dir: dir, live: filepath.Join(dir, "SKILL.md"), quarantine: quarantine})
	}
	return out, nil
}
