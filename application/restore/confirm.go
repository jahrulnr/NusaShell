package restore

import (
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repobackup "github.com/jahrulnr/nusashell/infrastructure/repository/backup"
	reporestore "github.com/jahrulnr/nusashell/infrastructure/repository/restore"
)

// Phase names which half of a confirm is running.
type Phase string

const (
	PhaseStage   Phase = "stage"   // extracting the archive into staging
	PhaseRestart Phase = "restart" // waiting for the restart that applies it
)

// ConfirmRequest is the owner's confirm choice. Mode selects the restore
// reading; Categories is required for extend — a non-empty subset of the
// archive's declared categories — and ignored for replace, which always
// carries all six.
type ConfirmRequest struct {
	Mode                 string
	Categories           []valueobject.BackupCategory
	RestoreOwnerPassword bool
}

// Progress is the confirm job's public state — polled through
// GET /api/restore/confirm while the restart interrupts the install.
type Progress struct {
	State      string `json:"state"` // idle|running|succeeded|failed
	Phase      Phase  `json:"phase"`
	FilesDone  int    `json:"filesDone"`
	FilesTotal int    `json:"filesTotal"`
	BytesDone  int64  `json:"bytesDone"`
	BytesTotal int64  `json:"bytesTotal"`
	Restart    string `json:"restart"` // ""|"service"|"process"
	Error      string `json:"error"`
}

// confirmJob is one Confirm attempt: the progress the page polls plus
// the parameters the goroutine needs after Confirm returns.
type confirmJob struct {
	mu                   sync.Mutex
	prog                 Progress
	staging              string
	mode                 string
	categories           []valueobject.BackupCategory
	renames              []valueobject.RoomRename
	restoreOwnerPassword bool
	sourceName           string
	manifest             valueobject.RestoreManifest
}

func (j *confirmJob) running() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.prog.State == "running"
}

func (j *confirmJob) snapshot() Progress {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.prog
}

func (j *confirmJob) setPhase(p Phase) {
	j.mu.Lock()
	j.prog.Phase = p
	j.mu.Unlock()
}

func (j *confirmJob) setRestart(mode string) {
	j.mu.Lock()
	j.prog.Restart = mode
	j.mu.Unlock()
}

func (j *confirmJob) addFile(f valueobject.BackupFile) {
	j.mu.Lock()
	j.prog.FilesDone++
	j.prog.BytesDone += f.Size
	j.mu.Unlock()
}

func (j *confirmJob) finish(state, errText string) {
	j.mu.Lock()
	j.prog.State = state
	j.prog.Error = errText
	j.mu.Unlock()
}

// Confirm validates the ready intake against the request, stages the
// archive for the boot-time apply, writes the pending marker, and
// triggers the restart. It returns the job's opening progress; the work
// continues under the app lifetime — the process normally never returns
// from Restart.
func (a *App) Confirm(ctx context.Context, req ConfirmRequest) (Progress, error) {
	a.mu.Lock()
	if a.upload != nil || a.confirmRunningLocked() {
		a.mu.Unlock()
		return Progress{}, ErrBusy
	}
	if a.intake.State != StateReady || a.base == nil || a.dir == "" {
		a.mu.Unlock()
		return Progress{}, ErrNotReady
	}
	base := a.base

	mode := req.Mode
	if mode == "" {
		if len(base.modes) == 0 {
			a.mu.Unlock()
			return Progress{}, ErrModeUnavailable
		}
		mode = base.modes[0]
	}
	known := false
	for _, m := range base.modes {
		if m == mode {
			known = true
		}
	}
	if !known {
		a.mu.Unlock()
		return Progress{}, ErrModeUnavailable
	}
	if mode == "replace" && !base.hasDB {
		a.mu.Unlock()
		return Progress{}, ErrModeUnavailable
	}

	// D9: restoring the archive's owner password is only a choice when
	// the preview offered it — the target has no password and the
	// archive has one.
	ownerHas := false
	if a.d.Owner != nil {
		var err error
		if ownerHas, err = a.d.Owner.HasOwnerPassword(ctx); err != nil {
			a.mu.Unlock()
			return Progress{}, err
		}
	}
	loginOutcome := loginPreview(ownerHas, base.archive.HasOwnerPassword).Outcome
	if req.RestoreOwnerPassword && loginOutcome != "ask" {
		a.mu.Unlock()
		return Progress{}, ErrInvalidChoice
	}

	var categories []valueobject.BackupCategory
	var renames []valueobject.RoomRename
	var filesTotal int
	var bytesTotal int64
	if mode == "extend" {
		cats, err := extendCategories(req.Categories, base.declared)
		if err != nil {
			a.mu.Unlock()
			return Progress{}, err
		}
		categories = cats
		// Progress counts exactly what staging will write: the same
		// ExtendEntries routing StageArchiveCategories applies —
		// including the shared private database, config, and domain
		// documents a category selection pulls in as merge inputs.
		sel := valueobject.RestoreSelection{
			Categories:           extendCategorySet(cats),
			RestoreOwnerPassword: req.RestoreOwnerPassword,
		}
		entries, err := reporestore.ExtendEntries(base.entries, sel)
		if err != nil {
			a.mu.Unlock()
			return Progress{}, err
		}
		filesTotal, bytesTotal = len(entries), 0
		for _, f := range entries {
			bytesTotal += f.Size
		}
		// The naming decision is taken NOW, against the rooms live at
		// confirm time — the marker carries it to the boot apply.
		if hasCategory(cats, valueobject.BackupChats) {
			rooms, err := a.rooms(ctx)
			if err != nil {
				a.mu.Unlock()
				return Progress{}, err
			}
			current := make([]valueobject.RoomName, len(rooms))
			for i, r := range rooms {
				current[i] = valueobject.RoomName{ID: r.ID, Label: r.Label, Title: r.Title}
			}
			for _, rn := range valueobject.ResolveRoomNames(current, base.roomNames, rand.IntN) {
				if rn.LabelChanged || rn.TitleChanged {
					renames = append(renames, rn)
				}
			}
		}
	} else {
		categories = valueobject.AllBackupCategories
		entries := reporestore.ReplaceEntries(base.entries)
		filesTotal = len(entries)
		for _, f := range entries {
			bytesTotal += f.Size
		}
	}
	job := &confirmJob{
		prog: Progress{
			State:      "running",
			Phase:      PhaseStage,
			FilesTotal: filesTotal,
			BytesTotal: bytesTotal,
		},
		staging:              a.dir,
		mode:                 mode,
		categories:           categories,
		renames:              renames,
		restoreOwnerPassword: req.RestoreOwnerPassword,
		sourceName:           a.intake.Name,
		manifest: valueobject.RestoreManifest{
			AppVersion:      base.archive.AppVersion,
			MigrationNumber: base.archive.MigrationNumber,
			Files:           filesTotal,
		},
	}
	a.confirm = job
	go a.runConfirm(job)
	a.mu.Unlock()
	return job.snapshot(), nil
}

// ConfirmProgress reports the running or last confirm job; idle when
// none ever ran.
func (a *App) ConfirmProgress() Progress {
	a.mu.Lock()
	job := a.confirm
	a.mu.Unlock()
	if job == nil {
		return Progress{State: "idle"}
	}
	return job.snapshot()
}

// LastResult reads restore-result.json from the live storage root —
// nil when no restore has completed here.
func (a *App) LastResult() (*valueobject.RestoreResult, error) {
	return reporestore.ReadResult(a.d.StorageDir)
}

// ClearResult removes restore-result.json.
func (a *App) ClearResult() error {
	return reporestore.RemoveResult(a.d.StorageDir)
}

// extendCategorySet is the selection map both the confirm totals and
// the staging call share.
func extendCategorySet(cats []valueobject.BackupCategory) map[valueobject.BackupCategory]bool {
	m := make(map[valueobject.BackupCategory]bool, len(cats))
	for _, c := range cats {
		m[c] = true
	}
	return m
}

// extendCategories validates an extend confirm's category selection:
// non-empty, every entry a known category declared by the archive's
// manifest — every declared category restores selectively. The result
// is deduplicated in canonical order.
func extendCategories(req []valueobject.BackupCategory, declared []valueobject.BackupCategory) ([]valueobject.BackupCategory, error) {
	if len(req) == 0 {
		return nil, ErrInvalidChoice
	}
	declaredSet := make(map[valueobject.BackupCategory]bool, len(declared))
	for _, c := range declared {
		declaredSet[c] = true
	}
	want := make(map[valueobject.BackupCategory]bool, len(req))
	for _, c := range req {
		if _, ok := valueobject.ParseBackupCategory(string(c)); !ok {
			return nil, ErrInvalidChoice
		}
		if !declaredSet[c] {
			return nil, ErrInvalidChoice
		}
		want[c] = true
	}
	var out []valueobject.BackupCategory
	for _, c := range valueobject.AllBackupCategories {
		if want[c] {
			out = append(out, c)
		}
	}
	return out, nil
}

func hasCategory(cats []valueobject.BackupCategory, c valueobject.BackupCategory) bool {
	return slices.Contains(cats, c)
}

// runConfirm is the confirm job: stage the archive, write the marker,
// then restart. Any failure removes the marker and the whole staging
// dir so a later boot cannot apply a half-staged restore.
func (a *App) runConfirm(job *confirmJob) {
	ctx := a.d.Lifetime
	if ctx == nil {
		ctx = context.Background()
	}
	fail := func(err error) {
		// The marker goes first, then the whole staging area — nothing
		// may survive for a later boot to pick up.
		os.Remove(reporestore.PendingPath(job.staging))
		if rerr := reporestore.Remove(a.d.StorageDir); rerr != nil {
			a.log.Warn("restore staging remove failed", "dir", job.staging, "error", rerr)
		}
		job.finish("failed", err.Error())
		a.mu.Lock()
		a.intake = Intake{State: StateIdle}
		a.base = nil
		a.dir = ""
		a.mu.Unlock()
		a.log.Error("restore confirm failed", "error", err)
	}

	// Phase stage: open the validated archive and extract what the mode
	// carries — the whole storage tree for replace, only the chosen
	// categories under extend/ for extend.
	archivePath := reporestore.ArchivePath(job.staging)
	r, err := repobackup.OpenArchive(archivePath)
	if err != nil {
		fail(err)
		return
	}
	fs := reporestore.OSFS{}
	if job.mode == valueobject.RestoreModeExtend {
		err = reporestore.StageArchiveCategories(r, job.staging, valueobject.RestoreSelection{
			Categories:           extendCategorySet(job.categories),
			RestoreOwnerPassword: job.restoreOwnerPassword,
		}, fs, func(f valueobject.BackupFile) {
			job.addFile(f)
		})
	} else {
		err = reporestore.StageArchive(r, job.staging, fs, func(f valueobject.BackupFile) {
			job.addFile(f)
		})
	}
	r.Close()
	if err != nil {
		fail(err)
		return
	}

	// The marker is the contract the next boot applies — write it
	// atomically before the restart is requested.
	marker := &valueobject.RestoreMarker{
		State:                valueobject.RestoreMarkerStaged,
		Mode:                 job.mode,
		Categories:           job.categories,
		RestoreOwnerPassword: job.restoreOwnerPassword,
		SourceName:           job.sourceName,
		CreatedAt:            time.Now(),
		Manifest:             job.manifest,
		Renames:              job.renames,
	}
	if err := reporestore.WritePending(job.staging, marker); err != nil {
		fail(err)
		return
	}
	// The plain archive has served its purpose — the extracted tree is
	// what the boot apply consumes.
	if err := os.Remove(archivePath); err != nil {
		fail(err)
		return
	}

	// Phase restart.
	job.setPhase(PhaseRestart)
	if a.d.Restarter == nil {
		fail(errors.New("no restarter configured"))
		return
	}
	restartMode := a.d.Restarter.Mode()
	job.setRestart(restartMode)

	lead := a.d.RestartLead
	if lead <= 0 {
		lead = 1200 * time.Millisecond
	}
	select {
	case <-ctx.Done():
		fail(ctx.Err())
		return
	case <-time.After(lead):
	}
	if restartMode != "service" && a.d.BeforeRestart != nil {
		if err := a.d.BeforeRestart(ctx); err != nil {
			fail(err)
			return
		}
	}
	if err := a.d.Restarter.Restart(restartMode); err != nil {
		fail(err)
		return
	}
	job.finish("succeeded", "")
	a.mu.Lock()
	a.intake = Intake{State: StateIdle}
	a.base = nil
	a.dir = ""
	a.mu.Unlock()
	a.log.Info("restore staged; restart requested", "mode", job.mode)
}
