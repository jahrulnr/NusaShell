package restore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	reporestore "github.com/jahrulnr/nusashell/infrastructure/repository/restore"
)

// ErrSimulatedCrash is the test seam: a Hook returning it makes Apply
// return immediately without cleanup, leaving disk state exactly as a
// real crash would — Recover then decides by filesystem facts.
var ErrSimulatedCrash = errors.New("restore: simulated crash")

// ApplyDeps are the outside capabilities the boot-time apply needs.
// OpenAppDB opens (and forward-migrates) the application database at a
// path — composition passes store.Open(migration.Files). ValidateConfig
// strictly validates a candidate config document — composition passes
// config.Validate; the merged document is proven before it may replace
// the live one.
type ApplyDeps struct {
	StorageDir     string
	ConfigPath     string // "" skips the config merge/restore entirely
	FS             drepo.RestoreFS
	OpenAppDB      func(ctx context.Context, path string) (*sql.DB, error)
	Auth           func(db *sql.DB) drepo.Auth
	ValidateConfig func(raw []byte) (config.Config, error)
	Now            func() time.Time
	Log            *slog.Logger
	// Hook fires with each step name just BEFORE the step runs; a Hook
	// error fails that step, ErrSimulatedCrash aborts without cleanup.
	Hook func(step string) error
}

// Outcome reports what an Apply or Recover did. It never carries an
// error — every failure becomes a rolled-back or untouched Outcome with
// Result.State "failed".
type Outcome struct {
	Applied    bool
	RolledBack bool
	Result     reporestore.ResultRecord
}

// applyRun carries the facts gathered across steps so rollback can
// inspect memory for what it knew and the filesystem for what exists.
type applyRun struct {
	d               ApplyDeps
	fs              drepo.RestoreFS
	staging         string
	marker          *reporestore.PendingMarker
	preDir          string
	archiveConfig   []byte
	oldConfig       []byte
	mergedConfig    []byte
	configFromSaved bool
	// Extend-mode config write state: the merged candidate proven
	// during prepare, whether a write is pending, and whether the
	// live config file existed beforehand.
	configWrite   bool
	configExisted bool
	browserDir    string // effective browser.dir for the skip decision
	oldSessions   []valueobject.Session
	oldHash       string
	oldGenerated  bool
	oldHasOwner   bool
	wroteConfig   bool
	res           reporestore.ResultRecord
}

func newApplyRun(d ApplyDeps) *applyRun {
	fs := d.FS
	if fs == nil {
		fs = reporestore.OSFS{}
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	d.FS = fs
	return &applyRun{d: d, fs: fs, staging: reporestore.Dir(d.StorageDir)}
}

func (r *applyRun) hook(name string) error {
	if r.d.Hook == nil {
		return nil
	}
	return r.d.Hook(name)
}

// stepFailed routes a non-crash step failure into rollback; a simulated
// crash returns immediately with disk state untouched.
func (r *applyRun) stepFailed(err error) Outcome {
	if errors.Is(err, ErrSimulatedCrash) {
		return Outcome{}
	}
	return r.rollback(err)
}

// Apply performs the staged restore at boot: read the marker, snapshot
// the D9 inputs from the live install, mark applying, swap the storage
// root for the staged tree, migrate, carry over login state, merge the
// config, record the result, and clean staging. Any failure at or after
// the mark rolls the install back by filesystem facts.
func Apply(ctx context.Context, d ApplyDeps) Outcome {
	r := newApplyRun(d)
	if d.OpenAppDB == nil || d.Auth == nil {
		return Outcome{Result: reporestore.ResultRecord{
			State: reporestore.ResultFailed, At: d.Now(),
			Error: "restore apply is not configured",
		}}
	}

	// 1 read: the marker and the staged inputs. Nothing changes yet.
	if err := r.hook("read"); err != nil {
		return r.stepFailed(err)
	}
	marker, err := reporestore.ReadPending(r.d.StorageDir)
	if err != nil {
		return r.rollback(fmt.Errorf("cannot read pending marker: %w", err))
	}
	if marker == nil {
		return Outcome{}
	}
	r.marker = marker
	if marker.State != reporestore.PendingStaged {
		// An "applying" marker means a previous boot died mid-swap —
		// never continue it; roll back by facts. The marker's
		// pre-restore dir is the run's owned one.
		r.preDir = marker.PreRestoreDir
		return r.rollback(errors.New("an interrupted restore was rolled back"))
	}
	root := filepath.Join(r.staging, reporestore.StagingRootName)
	configPath := filepath.Join(r.staging, reporestore.ConfigName)
	for _, p := range []string{root, configPath} {
		ok, err := r.fs.Exists(p)
		if err != nil {
			return r.rollback(err)
		}
		if !ok {
			return r.rollback(fmt.Errorf("staged restore is incomplete: %s is missing", p))
		}
	}
	r.archiveConfig, err = r.fs.ReadFile(configPath)
	if err != nil {
		return r.rollback(err)
	}
	r.res.Mode = marker.Mode
	r.res.Categories = marker.Categories
	r.res.Files = marker.Manifest.Files

	// 2 read-old: the D9 inputs and the room count from the live
	// install. The current database is opened exactly as a normal boot
	// opens it — forward migration included — then closed cleanly.
	if err := r.hook("read-old"); err != nil {
		return r.stepFailed(err)
	}
	if err := r.readOldState(ctx); err != nil {
		return r.rollback(err)
	}

	// The merged config is proven before the mark: a document the
	// strict contract rejects fails here with nothing moved, and the
	// config-write step later only writes these exact bytes.
	if r.d.ConfigPath != "" {
		merged, err := reporestore.MergeConfig(r.archiveConfig, r.oldConfig, r.d.StorageDir)
		if err != nil {
			return r.rollback(err)
		}
		if r.d.ValidateConfig == nil {
			return r.rollback(errors.New("restore apply cannot validate the merged config"))
		}
		if _, err := r.d.ValidateConfig(merged); err != nil {
			r.d.Log.Error("restore: merged config failed validation", "error", err)
			return r.rollback(errors.New("the merged configuration is not valid"))
		}
		r.mergedConfig = merged
	}

	// 3 mark: the marker becomes "applying" with the pre-restore dir
	// named, so a crash from here on rolls back instead of resuming.
	// The name must be free BEFORE the mark — a pre-existing directory
	// means rename-old would fail ENOTEMPTY and the rollback facts
	// ("storage and pre-restore both exist") could then point at a
	// foreign directory holding the only copy of something. The run
	// owns the name only once the marker records it.
	preDirName := reporestore.PreRestoreDirName(r.d.StorageDir, r.d.Now())
	if ok, err := r.fs.Exists(preDirName); err != nil {
		return r.rollback(err)
	} else if ok {
		return r.rollback(fmt.Errorf("pre-restore folder already exists: %s", preDirName))
	}
	if err := r.hook("mark"); err != nil {
		return r.stepFailed(err)
	}
	marker.State = reporestore.PendingApplying
	marker.PreRestoreDir = preDirName
	marker.StartedAt = r.d.Now().UTC().Format(time.RFC3339)
	if err := reporestore.WritePending(r.staging, marker); err != nil {
		return r.rollback(err)
	}
	r.preDir = preDirName
	r.res.PreRestorePath = preDirName

	// 5 rename-old: the live storage root becomes the pre-restore dir.
	if err := r.hook("rename-old"); err != nil {
		return r.stepFailed(err)
	}
	if ok, err := r.fs.Exists(r.d.StorageDir); err != nil {
		return r.rollback(err)
	} else if ok {
		if err := r.fs.Rename(r.d.StorageDir, r.preDir); err != nil {
			return r.rollback(err)
		}
		// The move is ours: record it in the marker so rollback may
		// trust preDir as the old root's only copy location. A failed
		// write fails the step — rollback still sees the true facts.
		marker.OldMoved = true
		if err := reporestore.WritePending(r.staging, marker); err != nil {
			return r.stepFailed(err)
		}
	}

	// 6 config-save: keep the pre-restore config inside staging — it
	// must survive the rename-back that would otherwise carry it into
	// the live root as a stray file, and it stays available for every
	// rollback retry until the marker commits.
	if err := r.hook("config-save"); err != nil {
		return r.stepFailed(err)
	}
	if r.d.ConfigPath != "" && r.oldConfig != nil {
		if err := r.fs.WriteFileAtomic(filepath.Join(r.staging, reporestore.PreviousConfigName), r.oldConfig); err != nil {
			return r.rollback(err)
		}
	}

	// 7 rename-new: the staged tree takes the storage root's place.
	if err := r.hook("rename-new"); err != nil {
		return r.stepFailed(err)
	}
	if err := r.fs.Rename(root, r.d.StorageDir); err != nil {
		return r.rollback(err)
	}

	// 8 migrate: open the restored database — forward migration runs
	// here exactly as it would on a normal boot of the archive's
	// revision. The handle stays open for the carry-over.
	if err := r.hook("migrate"); err != nil {
		return r.stepFailed(err)
	}
	newDB, err := r.d.OpenAppDB(ctx, filepath.Join(r.d.StorageDir, "nusashell.db"))
	if err != nil {
		return r.rollback(fmt.Errorf("cannot open restored nusashell.db: %w", err))
	}

	// 9 carry-over: sessions and owner follow D9 — the target's sessions
	// always win, the target's password wins when it has one.
	if err := r.hook("carry-over"); err != nil {
		newDB.Close()
		return r.stepFailed(err)
	}
	carryErr := r.carryOver(ctx, newDB)
	closeErr := newDB.Close()
	if carryErr != nil {
		return r.rollback(carryErr)
	}
	if closeErr != nil {
		return r.rollback(fmt.Errorf("cannot close restored nusashell.db: %w", closeErr))
	}

	// 10 config-write: the archive's config document with storage.dir
	// and the whole server object replaced by the target's current ones
	// — merged and validated back at read-old, written verbatim here.
	if err := r.hook("config-write"); err != nil {
		return r.stepFailed(err)
	}
	if r.d.ConfigPath != "" {
		if err := r.fs.WriteFileAtomic(r.d.ConfigPath, r.mergedConfig); err != nil {
			return r.rollback(err)
		}
		r.wroteConfig = true
	}

	// 11 result: the outcome record inside the live storage root.
	if err := r.hook("result"); err != nil {
		return r.stepFailed(err)
	}
	r.res.State = reporestore.ResultSucceeded
	r.res.RolledBack = false
	r.res.Login = r.loginOutcome()
	r.res.Threads.After = r.countRooms()
	r.res.At = r.d.Now()
	if err := reporestore.WriteResult(r.d.StorageDir, &r.res); err != nil {
		return r.rollback(err)
	}

	// 12 cleanup: pending.json — the commit point — goes first; the
	// rest of staging may go after. A crash before then still leaves
	// the marker for the next Recover.
	if err := r.hook("cleanup"); err != nil {
		return r.stepFailed(err)
	}
	if err := r.commitStaging(); err != nil {
		return r.rollback(err)
	}

	r.d.Log.Info("restore applied", "mode", r.marker.Mode, "files", r.res.Files,
		"threadsBefore", r.res.Threads.Before, "threadsAfter", r.res.Threads.After, "login", r.res.Login)
	return Outcome{Applied: true, Result: r.res}
}

// Recover runs when the marker says "applying": a previous boot died
// mid-swap. It NEVER continues the apply — it decides by filesystem
// facts exactly like rollback, restores the config from the saved copy,
// records the failure, and discards staging. Idempotent: a second run
// finds no marker and does nothing.
func Recover(ctx context.Context, d ApplyDeps) Outcome {
	r := newApplyRun(d)
	marker, err := reporestore.ReadPending(r.d.StorageDir)
	if err != nil || marker == nil {
		return Outcome{}
	}
	if marker.State != reporestore.PendingApplying {
		// A "staged" marker means the apply never began — the pending
		// restore is still waiting for its Apply, not a rollback.
		return Outcome{}
	}
	r.marker = marker
	r.preDir = marker.PreRestoreDir
	r.res.Mode = marker.Mode
	r.res.Categories = marker.Categories
	r.res.Files = marker.Manifest.Files
	if marker.Mode == reporestore.ModeExtend {
		// Extend applies item-by-item under a journal — its recovery is
		// the reverse replay, never the whole-root swap rollback.
		return r.rollbackExtend(errors.New("an interrupted restore was rolled back"))
	}
	// The pre-restore config copy lives in staging — owned by this
	// marker — so it is never read from (or restored out of) a
	// pre-restore dir the marker cannot prove is ours.
	if r.d.ConfigPath != "" {
		if b, err := r.fs.ReadFile(filepath.Join(r.staging, reporestore.PreviousConfigName)); err == nil && len(b) > 0 {
			r.oldConfig = b
			r.configFromSaved = true
		}
	}
	return r.rollback(errors.New("an interrupted restore was rolled back"))
}

// readOldState gathers everything the swap must remember about the
// install being replaced: owner hash and provenance, every session row,
// the config bytes, and the room count.
func (r *applyRun) readOldState(ctx context.Context) error {
	dbPath := filepath.Join(r.d.StorageDir, "nusashell.db")
	if ok, err := r.fs.Exists(dbPath); err != nil {
		return err
	} else if ok {
		db, err := r.d.OpenAppDB(ctx, dbPath)
		if err != nil {
			return fmt.Errorf("cannot open current nusashell.db: %w", err)
		}
		auth := r.d.Auth(db)
		if hash, err := auth.OwnerPasswordHash(ctx); err == nil {
			r.oldHasOwner = true
			r.oldHash = hash
			if gen, err := auth.OwnerPasswordGenerated(ctx); err == nil {
				r.oldGenerated = gen
			}
		}
		sessions, err := auth.Sessions(ctx)
		if err != nil {
			db.Close()
			return fmt.Errorf("cannot list current sessions: %w", err)
		}
		r.oldSessions = sessions
		if err := db.Close(); err != nil {
			return fmt.Errorf("cannot close current nusashell.db: %w", err)
		}
	}
	if r.d.ConfigPath != "" {
		if ok, err := r.fs.Exists(r.d.ConfigPath); err != nil {
			return err
		} else if ok {
			b, err := r.fs.ReadFile(r.d.ConfigPath)
			if err != nil {
				return err
			}
			r.oldConfig = b
		}
	}
	r.res.Threads.Before = r.countRooms()
	return nil
}

// carryOver writes the D9 login state into the restored database:
// sessions are always the target's old rows — archives never contribute
// login state — and the owner row follows the target-first rule.
func (r *applyRun) carryOver(ctx context.Context, db *sql.DB) error {
	auth := r.d.Auth(db)
	if err := auth.ReplaceSessions(ctx, r.oldSessions); err != nil {
		return fmt.Errorf("restore sessions: %w", err)
	}
	switch {
	case r.oldHasOwner:
		// The target's password always wins; any archive owner row is
		// replaced, and RestoreOwnerPassword is ignored.
		if err := auth.SetOwnerPassword(ctx, r.oldHash, r.oldGenerated); err != nil {
			return fmt.Errorf("restore owner password: %w", err)
		}
	case r.marker.RestoreOwnerPassword:
		// The owner chose to keep the archive's password — leave its
		// owner row in place.
	default:
		// No password survives: the restored owner row is removed so the
		// install has none — never a silently generated one.
		if err := auth.ClearOwner(ctx); err != nil {
			return fmt.Errorf("clear restored owner: %w", err)
		}
	}
	return nil
}

// loginOutcome is the result record's login field.
func (r *applyRun) loginOutcome() string {
	switch {
	case r.oldHasOwner:
		return "kept"
	case r.marker != nil && r.marker.RestoreOwnerPassword:
		return "restored"
	default:
		return "none"
	}
}

// countRooms counts conversation directories holding meta.json under
// the storage root — the same shape the archive preview counts.
func (r *applyRun) countRooms() int {
	convDir := filepath.Join(r.d.StorageDir, "conversations")
	names, err := r.fs.ReadDir(convDir)
	if err != nil {
		return 0
	}
	n := 0
	for _, name := range names {
		ok, err := r.fs.Exists(filepath.Join(convDir, name, "meta.json"))
		if err == nil && ok {
			n++
		}
	}
	return n
}

// rollback restores the pre-restore state by inspecting the filesystem,
// not memory: the storage root and pre-restore dir decide what moved,
// the config comes back from the in-memory bytes (Apply) or the saved
// copy (Recover), the failed result lands in the live root, and staging
// is discarded. It is idempotent — a crash during rollback is finished
// by the next Recover, which reaches the same facts.
func (r *applyRun) rollback(cause error) Outcome {
	fs := r.fs
	rolledBack := false

	if r.preDir != "" {
		preExists, _ := fs.Exists(r.preDir)
		storExists, _ := fs.Exists(r.d.StorageDir)
		switch {
		case !storExists && preExists:
			// Only the rename-old ran: move the old root back.
			if err := fs.Rename(r.preDir, r.d.StorageDir); err == nil {
				rolledBack = true
			} else {
				r.d.Log.Error("restore rollback: cannot rename pre-restore dir back", "error", err)
			}
		case storExists && preExists:
			// The new root (possibly partial) is regenerable from the
			// owner's archive file; the old root is not. But only when
			// the marker proves OUR rename-old moved it here — without
			// OldMoved the pre-restore dir may be a foreign leftover and
			// storage may hold the only copy of the install. Never
			// delete on unproven facts: report the failure and leave
			// both trees for the owner.
			if r.marker == nil || !r.marker.OldMoved {
				r.d.Log.Error("restore rollback: storage and pre-restore dir both exist without a recorded move; leaving both untouched", "preDir", r.preDir)
				break
			}
			if err := fs.RemoveAll(r.d.StorageDir); err == nil {
				if err := fs.Rename(r.preDir, r.d.StorageDir); err == nil {
					rolledBack = true
				} else {
					r.d.Log.Error("restore rollback: cannot rename pre-restore dir back", "error", err)
				}
			} else {
				r.d.Log.Error("restore rollback: cannot remove failed storage root", "error", err)
			}
		case storExists && !preExists:
			// The pre-restore dir was never populated — rename-old did
			// not run, so the live root is still the old one (or, if it
			// was removed externally, whatever it holds is all there
			// is). Nothing was displaced: there is nothing to undo.
			rolledBack = true
		case !storExists && !preExists:
			// Both trees are gone — the apply never displaced anything
			// it could put back.
			rolledBack = true
		}
	}

	// Config: Apply restores the step-2 bytes only when the config-write
	// ran; Recover restores the saved copy whenever it exists — both are
	// idempotent because the bytes are the target's own.
	if r.d.ConfigPath != "" && (r.wroteConfig || r.configFromSaved) {
		if r.oldConfig != nil {
			if err := fs.WriteFileAtomic(r.d.ConfigPath, r.oldConfig); err != nil {
				r.d.Log.Error("restore rollback: cannot restore config", "error", err)
			}
		} else if err := fs.RemoveAll(r.d.ConfigPath); err != nil {
			r.d.Log.Error("restore rollback: cannot remove written config", "error", err)
		}
	}

	r.res.State = reporestore.ResultFailed
	r.res.RolledBack = rolledBack
	r.res.Error = cause.Error()
	r.res.At = r.d.Now()
	r.res.Login = r.loginOutcome()
	r.res.Threads.After = r.countRooms()
	if storExists, _ := fs.Exists(r.d.StorageDir); storExists {
		if err := reporestore.WriteResult(r.d.StorageDir, &r.res); err != nil {
			r.d.Log.Error("restore rollback: cannot write result record", "error", err)
		}
	}
	if rolledBack || r.preDir == "" {
		// Nothing was ever displaced — or the undo completed — so the
		// apply is decided: pending.json commits first, then staging.
		if err := r.commitStaging(); err != nil {
			r.d.Log.Error("restore rollback: cannot remove staging", "error", err)
		}
	} else {
		// The undo could not be proven complete after the apply had
		// begun: keep pending.json and the staged tree so the next
		// boot's Recover retries against the same facts.
		r.d.Log.Error("restore rollback: undo incomplete; marker and staging preserved for the next boot", "error", cause)
	}
	r.d.Log.Error("restore rolled back", "error", cause, "rolledBack", rolledBack)
	return Outcome{RolledBack: rolledBack, Result: r.res}
}

// commitStaging removes pending.json — the apply's commit point — then
// the rest of the staging area best-effort. The marker must outlive
// every other staging file: it is what a not-yet-committed apply still
// needs at the next boot, so nothing under staging may go first.
func (r *applyRun) commitStaging() error {
	if err := r.fs.RemoveAll(reporestore.PendingPath(r.staging)); err != nil {
		return err
	}
	if err := r.fs.RemoveAll(r.staging); err != nil {
		r.d.Log.Error("restore: cannot remove staging after commit", "dir", r.staging, "error", err)
	}
	return nil
}
