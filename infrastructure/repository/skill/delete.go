package reposkill

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync/atomic"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Deletions is the SQLite adapter for removing a learned skill as one store
// decision. The ownership delete and every proposal retirement commit
// together. The file is first quarantined, not destroyed: a refused write or
// a failed commit can put it back, and a crash leaves a marker recovery can
// finish or restore from the ownership row that survived.
type Deletions struct {
	db     *sql.DB
	writer drepo.SkillWriter
	// root is the dedicated learned-skill root the library reset
	// quarantines. Empty means the per-skill delete path only: the reset
	// methods refuse rather than guess a path.
	root string
	// unsynced records a reset whose quarantine removal could not be synced
	// to disk: the marker may resurrect on power loss and replay the wipe
	// over whatever the library holds by then, so writes fail closed until
	// a retried reset confirms the removal durable.
	unsynced atomic.Bool
	onChange func(id string, deleted bool)
}

// NewDeletions wires the deletion adapter to the learned-skill writer it
// coordinates with.
func NewDeletions(db *sql.DB, writer drepo.SkillWriter) *Deletions {
	return &Deletions{db: db, writer: writer}
}

// NewDeletionsAt additionally binds the learned root the library reset
// quarantines — the same path the writer's nusashell root names.
func NewDeletionsAt(db *sql.DB, writer drepo.SkillWriter, learnedRoot string) *Deletions {
	return &Deletions{db: db, writer: writer, root: learnedRoot}
}

// OnChange registers the write notice; a nil fn leaves writes silent.
func (r *Deletions) OnChange(fn func(string, bool)) { r.onChange = fn }

func (r *Deletions) changed(id string, deleted bool) {
	if r.onChange != nil {
		r.onChange(id, deleted)
	}
}

// DeleteLearned removes the ownership row and retires every still-pending
// proposal of the same name in one transaction, then removes the file before
// committing. The ownership delete is conditional on the exact row, including
// its digest: a raced move or delete answers 404/409 before any write. The
// proposal write is name-scoped inside the transaction, so a proposal inserted
// before this decision cannot escape retirement because the caller read too early.
func (r *Deletions) DeleteLearned(ctx context.Context, ownership *aggregate.SkillOwnership, retirement *aggregate.SkillProposalRetirement, expectDigest string) error {
	// The application reads every precondition under the request context. This
	// adapter is entered only for the write phase, and the file half cannot be
	// rolled back, so the short local transaction and the file removal finish
	// even when the client disconnects underneath them — the same rule the
	// proposal decision commits follow.
	ctx = context.WithoutCancel(ctx)
	if r.writer == nil {
		return apperror.New(500, "the learned skill writer is not configured", nil)
	}
	if ownership == nil {
		return apperror.New(500, "skill delete failed", errors.New("nil ownership row"))
	}
	if retirement == nil || retirement.DecidedAt().IsZero() || retirement.Reason() == "" {
		return apperror.New(500, "skill delete failed", errors.New("invalid proposal retirement"))
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `DELETE FROM skill_ownership WHERE root = ? AND name = ? AND level = ? AND digest = ?`,
		string(ownership.Root()), ownership.Name(), string(ownership.Level()), ownership.Digest())
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		var digest string
		err := tx.QueryRowContext(ctx, `SELECT digest FROM skill_ownership WHERE root = ? AND name = ?`, string(ownership.Root()), ownership.Name()).Scan(&digest)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return apperror.New(404, "this skill has no learned ownership row — the delete cannot proceed", nil)
		case err != nil:
			return err
		case digest != ownership.Digest():
			return apperror.New(409, "the skill's ownership row changed since you read it — reload the page and retry", nil)
		default:
			return apperror.New(409, "the skill's level changed since you read it — reload the page and retry", nil)
		}
	}

	// Rows the owner already decided are history and are not overwritten. Rows
	// still pending or applying at this point in the transaction are exactly
	// the rows the delete must retire, whether or not the caller's earlier
	// read saw them: an applying row's write can never commit — its skill is
	// gone — so it is dismissed with its pre-image cleared, never left for
	// boot recovery to resurrect.
	if err := retireOpenProposals(ctx, tx, ownership.Name(), retirement); err != nil {
		return err
	}

	prepared, err := r.writer.PrepareDelete(ctx, ownership.Root(), ownership.Name(), expectDigest)
	if err != nil {
		return err
	}
	if commitErr := tx.Commit(); commitErr != nil {
		// A commit error can be ambiguous even in SQLite, so do not guess from
		// the error alone: the ownership row is the committed truth. When it
		// survives, restore the quarantined bytes; when it is gone, finish the
		// delete the database actually recorded. If the probe itself fails,
		// leave the deterministic quarantine for boot recovery.
		var rows int
		probeErr := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM skill_ownership WHERE root = ? AND name = ?`,
			string(ownership.Root()), ownership.Name()).Scan(&rows)
		if probeErr != nil {
			return apperror.New(500, "the deletion's database state could not be verified; restart the server so recovery can inspect the hidden file", errors.Join(commitErr, probeErr))
		}
		if rows > 0 {
			if restoreErr := prepared.Restore(ctx); restoreErr != nil {
				return apperror.New(500, "the deletion was not recorded and restoring the skill file failed; restart the server so recovery can inspect the hidden file", errors.Join(commitErr, restoreErr))
			}
			return apperror.New(500, "the deletion was not recorded; the skill file was restored, so retrying the delete is safe", commitErr)
		}
		if finishErr := prepared.Finish(ctx); finishErr != nil {
			return apperror.New(500, "the deletion was recorded, but its file cleanup did not finish; restart the server so recovery can remove the hidden file", errors.Join(commitErr, finishErr))
		}
		return apperror.New(500, "the deletion was recorded, but the database returned an error while committing it", commitErr)
	}
	if err := prepared.Finish(ctx); err != nil {
		// The store decision is already the truth and the file is hidden. The
		// remaining work is cleanup, and boot recovery can finish it while the
		// quarantine exists, so warn rather than telling the owner a committed
		// delete failed.
		slog.Warn("could not finish a deleted skill's cleanup", "skill", ownership.Name(), "err", err)
	}
	r.changed("", false)
	return nil
}

// RecoverDeletes finishes or restores every interrupted quarantine. The
// ownership row is the committed truth: a row means the database side rolled
// back and the file goes back live; no row means the delete committed and the
// hidden bytes are debris. It runs before the server takes traffic, so no new
// delete can be hiding a file of the same name at the same time.
func (r *Deletions) RecoverDeletes(ctx context.Context) error {
	if r.writer == nil {
		return apperror.New(500, "the learned skill writer is not configured", nil)
	}
	pending, err := r.writer.PendingDeletes(ctx, enum.SkillRootNusashell)
	if err != nil {
		return err
	}
	var errs []error
	for _, deletion := range pending {
		var rows int
		if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM skill_ownership WHERE root = ? AND name = ?`,
			string(enum.SkillRootNusashell), deletion.Name()).Scan(&rows); err != nil {
			errs = append(errs, err)
			continue
		}
		if rows > 0 {
			occupied, liveErr := deletion.LiveExists(ctx)
			if liveErr != nil {
				err = liveErr
			} else if occupied {
				// The epoch is no longer ambiguous once a live file exists: the
				// hidden copy cannot be put back without overwriting newer bytes,
				// and it was already hidden for deletion. Finish removes only the
				// quarantine; the replacement live file is never touched.
				slog.Warn("discarding an interrupted skill delete beside a recreated live file", "skill", deletion.Name())
				err = deletion.Finish(ctx)
			} else {
				err = deletion.Restore(ctx)
			}
		} else {
			err = deletion.Finish(ctx)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ForgetMissing drops the ownership row of every learned skill whose file is
// gone from the learned root, and retires that name's still-open proposals in
// the same transaction. It answers the names it dropped, sorted. The check is
// deliberately narrow: a candidate needs both its SKILL.md and its delete
// quarantine answering not-exist — a file that exists but does not parse keeps its
// row for the page's diagnostic, and a name an interrupted delete still hides
// keeps its row for recovery. A directory that still declares the name after a
// rename keeps it too: the owner may have moved the folder, not deleted the
// skill. No file is written.
func (r *Deletions) ForgetMissing(ctx context.Context, retirement *aggregate.SkillProposalRetirement) ([]string, error) {
	if r.root == "" {
		return nil, nil
	}
	if retirement == nil || retirement.DecidedAt().IsZero() || retirement.Reason() == "" {
		return nil, apperror.New(500, "skill forget failed", errors.New("invalid proposal retirement"))
	}
	info, err := os.Stat(r.root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if !info.IsDir() {
		return nil, nil
	}
	// The cursor closes before the filesystem pass: a page read must not hold
	// a database read open across directory scans.
	rows, err := r.db.QueryContext(ctx, `SELECT name FROM skill_ownership WHERE root = ?`, string(enum.SkillRootNusashell))
	if err != nil {
		return nil, err
	}
	var held []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return nil, err
		}
		held = append(held, name)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	gone := func(path string) bool {
		_, err := os.Lstat(path)
		return os.IsNotExist(err)
	}
	var candidates []string
	for _, name := range held {
		if gone(filepath.Join(r.root, name, "SKILL.md")) && gone(filepath.Join(r.root, name, deleteMark)) {
			candidates = append(candidates, name)
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	live, err := discoverSkillNames(ctx, r.root)
	if err != nil {
		return nil, err
	}
	declared := make(map[string]bool, len(live))
	for _, name := range live {
		declared[name] = true
	}
	var dropped []string
	for _, name := range candidates {
		if !declared[name] {
			dropped = append(dropped, name)
		}
	}
	if len(dropped) == 0 {
		return nil, nil
	}
	sort.Strings(dropped)
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// An applying merge still needs every source's ownership row for its
	// pre-image and its commit check, so the forget drops nothing while one
	// is in flight rather than orphaning the write mid-apply.
	var applying int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM skill_proposals WHERE status = ? AND op = ?`,
		string(enum.SkillProposalApplying), string(enum.SkillProposalMerge)).Scan(&applying); err != nil {
		return nil, err
	}
	if applying > 0 {
		return nil, nil
	}
	for _, name := range dropped {
		if _, err := tx.ExecContext(ctx, `DELETE FROM skill_ownership WHERE root = ? AND name = ?`,
			string(enum.SkillRootNusashell), name); err != nil {
			return nil, err
		}
		if err := retireOpenProposals(ctx, tx, name, retirement); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	r.changed("", false)
	return dropped, nil
}

// retireOpenProposals dismisses every still-open proposal of one name with
// the caller's retirement inside tx: pending and applying rows alike, an
// applying one's pre-image cleared so recovery cannot resurrect it.
func retireOpenProposals(ctx context.Context, tx *sql.Tx, name string, retirement *aggregate.SkillProposalRetirement) error {
	_, err := tx.ExecContext(ctx, `UPDATE skill_proposals
		SET status = ?, dismiss_reason = ?, decided_at = ?, decided_open = 0,
			previous_file = '', previous_files = ''
		WHERE name = ? AND status IN (?, ?)`,
		string(enum.SkillProposalDismissed), retirement.Reason(), ms(retirement.DecidedAt()), name,
		string(enum.SkillProposalPending), string(enum.SkillProposalApplying))
	return err
}
