// Package backup is the use case behind "snapshot the storage into one
// downloadable archive": Preflight sizes a category selection, Start runs
// the job in the background against the BackupSource port, and the ready
// archive waits briefly for the owner to download it. The job's phases —
// prepare, archive, ready — are the Progress a browser polls.
package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repobackup "github.com/jahrulnr/nusashell/infrastructure/repository/backup"
)

const (
	// jobTimeout bounds one whole backup so a stalled snapshot cannot
	// hold the single job slot forever.
	jobTimeout = 2 * time.Hour
	// defaultExpiry is how long a ready archive waits for download.
	defaultExpiry = 15 * time.Minute
	// sweepAge is how old a leftover job dir must be before New removes
	// it — younger dirs may belong to another live process.
	sweepAge = time.Hour
)

var (
	// ErrBusy means a backup is already running — or a finished archive
	// is still waiting for its download.
	ErrBusy = errors.New("a backup is already running")
	// ErrNoCategories means the selection named nothing.
	ErrNoCategories = errors.New("choose at least one category")
	// ErrNotReady means no archive is waiting to be downloaded.
	ErrNotReady = errors.New("no backup is ready to download")
)

// Threads reports which conversations had work in flight — the manifest's
// RunningThreads. *appconversation.ConversationApp satisfies it.
type Threads interface {
	BusyThreads(ctx context.Context) ([]valueobject.BusyThread, error)
}

// Deps are the outside capabilities a backup needs.
type Deps struct {
	Source     drepo.BackupSource
	Threads    Threads
	AppVersion string
	Lifetime   context.Context // cancelling it stops a running job and removes its files
	Expiry     time.Duration   // how long a ready archive waits for download; default 15m
	Log        *slog.Logger
}

// CategorySize is one requested category's share of the selection.
type CategorySize struct {
	Category valueobject.BackupCategory
	Size     int64
	Units    int
}

// Preflight is what a selection would cost before it runs.
type Preflight struct {
	Categories          []CategorySize // in AllBackupCategories order, only the requested ones
	Whole               bool           // the selection is all six categories
	IncludesCredentials bool
	BusyThreads         []valueobject.BusyThread
}

// State is where a backup job stands.
type State string

const (
	StateIdle      State = "idle"
	StateRunning   State = "running"
	StateSucceeded State = "succeeded"
	StateFailed    State = "failed"
	StateCanceled  State = "canceled"
)

// Phase is the step a running job is on.
type Phase string

const (
	PhasePrepare Phase = "prepare"
	PhaseArchive Phase = "archive"
	PhaseReady   Phase = "ready"
)

// Progress is what a job reports while it runs and after it ends.
type Progress struct {
	ID         string
	State      State
	Phase      Phase
	UnitsDone  int
	UnitsTotal int
	BytesDone  int64
	BytesTotal int64 // the sum of unit size estimates; BytesDone counts bytes added to the archive
	Current    string
	Sealed     bool // a password was set
	FileName   string
	FileSize   int64
	ExpiresAt  time.Time // zero until ready
	Skipped    int       // units that vanished mid-backup and were skipped
	Error      string
}

// Request is one backup selection plus the optional archive password.
type Request struct {
	Categories []valueobject.BackupCategory
	Password   string
}

// App runs at most one backup at a time and keeps its latest Progress.
type App struct {
	deps   Deps
	expiry time.Duration
	log    *slog.Logger

	mu     sync.Mutex
	job    Progress
	cancel context.CancelFunc // the running job's cancel; nil when none runs
	dir    string             // the job's private working dir, while it exists
	file   string             // the ready archive's path, while it waits
	timer  *time.Timer        // discards the ready archive at ExpiresAt
}

// New binds the use case to its capabilities and sweeps crash-leftover
// job dirs older than an hour; newer ones may belong to another process.
func New(d Deps) *App {
	if d.Lifetime == nil {
		d.Lifetime = context.Background()
	}
	expiry := d.Expiry
	if expiry <= 0 {
		expiry = defaultExpiry
	}
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	a := &App{deps: d, expiry: expiry, log: log, job: Progress{State: StateIdle}}
	a.sweepTemp()
	return a
}

// Preflight answers what a selection would cost: per-category sizes and
// unit counts, whether credentials ride along, and which threads are
// busy. Every category combination is exportable — a partial selection
// of settings or memory carries domain documents, not the database.
func (a *App) Preflight(ctx context.Context, cats []valueobject.BackupCategory) (Preflight, error) {
	ordered, whole, err := normalizeCategories(cats)
	if err != nil {
		return Preflight{}, err
	}
	units, err := a.deps.Source.Units(ctx, drepo.BackupSelection{Categories: ordered, Whole: whole})
	if err != nil {
		return Preflight{}, err
	}
	var busy []valueobject.BusyThread
	if a.deps.Threads != nil {
		busy, err = a.deps.Threads.BusyThreads(ctx)
		if err != nil {
			return Preflight{}, err
		}
	}
	sizes := make(map[valueobject.BackupCategory]*CategorySize, len(ordered))
	for _, c := range ordered {
		sizes[c] = &CategorySize{Category: c}
	}
	for _, u := range units {
		s := sizes[u.Category]
		if s == nil {
			continue
		}
		s.Size += u.Size
		s.Units++
	}
	out := Preflight{
		Whole:               whole,
		IncludesCredentials: contains(ordered, valueobject.BackupCredentials),
		BusyThreads:         busy,
	}
	for _, c := range valueobject.AllBackupCategories {
		if s, ok := sizes[c]; ok {
			out.Categories = append(out.Categories, *s)
		}
	}
	return out, nil
}

// Start validates the selection and runs the backup in the background,
// returning its first Progress. One job runs at a time: a ready archive
// still waiting for download counts as busy until it is downloaded,
// discarded, or expires.
func (a *App) Start(req Request) (Progress, error) {
	cats, whole, err := normalizeCategories(req.Categories)
	if err != nil {
		return a.Progress(), err
	}

	// The cancel is published in the same critical section as the job so
	// a Discard can never slip between them and miss it.
	ctx, cancel := context.WithTimeout(a.deps.Lifetime, jobTimeout)
	a.mu.Lock()
	if a.busyLocked() {
		a.mu.Unlock()
		cancel()
		return a.Progress(), ErrBusy
	}
	job := Progress{
		ID:     newJobID(),
		State:  StateRunning,
		Phase:  PhasePrepare,
		Sealed: req.Password != "",
	}
	a.job = job
	a.cancel = cancel
	a.mu.Unlock()
	go a.run(ctx, cancel, job.ID, req, cats, whole)
	return a.Progress(), nil
}

// Progress reports the latest job, or idle before any has run.
func (a *App) Progress() Progress {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.job
}

// Discard cancels a running job and/or deletes a ready archive, leaving
// the state idle. It is the DELETE route's whole effect.
func (a *App) Discard() {
	a.mu.Lock()
	jobID := a.job.ID
	a.mu.Unlock()
	a.dropJob(jobID)
}

// Open returns the ready archive for download. ErrNotReady unless a
// succeeded job's file still waits and has not expired.
func (a *App) Open() (*Download, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.job.State != StateSucceeded || a.file == "" {
		return nil, ErrNotReady
	}
	if !a.job.ExpiresAt.IsZero() && !time.Now().Before(a.job.ExpiresAt) {
		return nil, ErrNotReady
	}
	f, err := os.Open(a.file)
	if err != nil {
		return nil, ErrNotReady
	}
	return &Download{
		app: a, jobID: a.job.ID, dir: a.dir,
		Name: filepath.Base(a.file), Size: a.job.FileSize, File: f, file: f,
	}, nil
}

// Download is one opened archive. The HTTP boundary copies exactly Size
// bytes, then calls Done on success or Release on an incomplete read.
type Download struct {
	// Name is the download's file name; Size its byte count; File the
	// archive's bytes.
	Name string
	Size int64
	File io.ReadSeeker

	app   *App
	jobID string
	dir   string
	file  *os.File
	once  sync.Once
}

// Done means the owner received every byte: the archive is deleted and
// the job returns to idle.
func (d *Download) Done() {
	d.once.Do(func() { _ = d.file.Close() })
	d.app.finishDownload(d.jobID, d.dir)
}

// Release means the download did not complete: the file stays until its
// expiry so the browser can retry with another Open.
func (d *Download) Release() {
	d.once.Do(func() { _ = d.file.Close() })
}

// busyLocked reports whether a job holds the single slot: running, or
// succeeded with its archive still on disk waiting for download.
func (a *App) busyLocked() bool {
	return a.job.State == StateRunning ||
		(a.job.State == StateSucceeded && a.file != "")
}

// run is the job goroutine: prepare, archive, ready — or failed/canceled
// with every working copy removed.
func (a *App) run(ctx context.Context, cancel context.CancelFunc, jobID string, req Request, cats []valueobject.BackupCategory, whole bool) {
	defer cancel()
	defer func() {
		a.mu.Lock()
		// Clear only this job's cancel — a newer job may already hold
		// the slot's cancel by the time this goroutine exits.
		if a.job.ID == jobID {
			a.cancel = nil
		}
		a.mu.Unlock()
	}()

	log := a.log.With("job", jobID, "categories", categoryNames(cats))

	// Phase prepare: the manifest's inputs — busy threads, the unit
	// list, the schema version — captured before any byte moves. A nil
	// Threads means no busy-thread reporting, same as Preflight.
	var busy []valueobject.BusyThread
	if a.deps.Threads != nil {
		var err error
		busy, err = a.deps.Threads.BusyThreads(ctx)
		if err != nil {
			a.failJob(jobID, err)
			return
		}
	}
	units, err := a.deps.Source.Units(ctx, drepo.BackupSelection{Categories: cats, Whole: whole})
	if err != nil {
		a.failJob(jobID, err)
		return
	}
	migration, err := a.deps.Source.MigrationNumber(ctx)
	if err != nil {
		a.failJob(jobID, err)
		return
	}

	a.mu.Lock()
	if a.job.ID == jobID {
		a.job.Phase = PhaseArchive
		a.job.UnitsTotal = len(units)
		for _, u := range units {
			a.job.BytesTotal += u.Size
		}
	}
	a.mu.Unlock()
	log.Info("backup prepare", "units", len(units), "bytes", a.Progress().BytesTotal)

	dir, err := os.MkdirTemp("", "nusashell-backup-job-")
	if err != nil {
		a.failJob(jobID, err)
		return
	}
	// run owns the dir it created: every exit removes it unless the job
	// published its ready archive — from then on dropJob, a completed
	// download, or the expiry timer own it. A Discard that already
	// returned the slot to idle must not strand a partial (possibly
	// plaintext) archive behind.
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(dir)
		}
	}()
	ext := ".zip"
	if req.Password != "" {
		ext = ".nsbak"
	}
	name := "nusashell-backup-" + time.Now().UTC().Format("20060102-150405") + ext
	outPath := filepath.Join(dir, name)

	a.mu.Lock()
	if a.job.ID == jobID && a.job.State == StateRunning {
		a.dir = dir
	}
	a.mu.Unlock()

	if err := a.archive(ctx, jobID, req, units, busy, migration, cats, outPath); err != nil {
		a.failJob(jobID, err)
		return
	}

	fi, err := os.Stat(outPath)
	if err != nil {
		a.failJob(jobID, err)
		return
	}

	a.mu.Lock()
	var expires time.Time
	if a.job.ID == jobID && a.job.State == StateRunning {
		a.job.Phase = PhaseReady
		a.job.State = StateSucceeded
		a.job.Current = ""
		a.job.FileName = name
		a.job.FileSize = fi.Size()
		a.job.ExpiresAt = time.Now().Add(a.expiry)
		a.file = outPath
		published = true
		expires = a.job.ExpiresAt
	}
	a.mu.Unlock()
	if published {
		a.armExpiry(jobID)
	}
	log.Info("backup ready", "file", name, "bytes", fi.Size(), "expiresAt", expires)
}

// archive streams every unit into the output file — sealed through
// repobackup.Seal when a password is set, so plaintext never touches
// disk — then writes the manifest and closes.
func (a *App) archive(ctx context.Context, jobID string, req Request, units []drepo.BackupUnit, busy []valueobject.BusyThread, migration int, cats []valueobject.BackupCategory, outPath string) error {
	out, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}

	var w io.Writer = out
	var finishSeal func() error
	if req.Password != "" {
		w, finishSeal = sealStream(out, req.Password)
	}
	archive := repobackup.NewArchive(w)

	add := func(cat valueobject.BackupCategory, name string, r io.Reader) error {
		return archive.Add(cat, name, &countingReader{r: r, a: a, jobID: jobID})
	}

	var hasOwner bool
	var jobErr error
	for _, u := range units {
		if err := ctx.Err(); err != nil {
			jobErr = err
			break
		}
		a.setCurrent(jobID, u.Label)
		info, err := a.deps.Source.Snapshot(ctx, u, add)
		switch {
		case errors.Is(err, drepo.ErrBackupUnitGone):
			a.addSkipped(jobID)
			a.addUnitDone(jobID)
			continue
		case err != nil:
			jobErr = err
		}
		if info.HasOwnerPassword {
			hasOwner = true
		}
		a.addUnitDone(jobID)
		if jobErr != nil {
			break
		}
	}

	if jobErr == nil {
		var running []string
		for _, b := range busy {
			running = append(running, b.ConversationID)
		}
		_, jobErr = archive.Finish(valueobject.BackupManifest{
			AppVersion:       a.deps.AppVersion,
			MigrationNumber:  migration,
			CreatedAt:        time.Now().UTC(),
			Categories:       cats,
			RunningThreads:   running,
			HasOwnerPassword: hasOwner,
		})
	}

	// Close the plaintext side first so a sealed stream sees EOF, then
	// collect the seal's own error — it wins over the pipe-closed error
	// a writer saw when Seal died early.
	if finishSeal != nil {
		if serr := finishSeal(); serr != nil {
			jobErr = serr
		}
	}
	if err := out.Sync(); jobErr == nil {
		jobErr = err
	}
	if err := out.Close(); jobErr == nil {
		jobErr = err
	}
	return jobErr
}

// failJob records the failure when this job still owns the slot. The
// working dir is removed before the terminal state is visible, so a
// reader that sees failed or canceled never finds a partial archive on
// disk. The password never reaches the error text — Seal's errors are
// I/O only.
func (a *App) failJob(jobID string, err error) {
	a.mu.Lock()
	owner := a.job.ID == jobID && a.job.State == StateRunning
	state := a.job.State
	if owner {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			state = StateCanceled
		} else {
			state = StateFailed
		}
		a.job.State = state
		a.job.Error = err.Error()
		_ = os.RemoveAll(a.dir)
		a.dir, a.file = "", ""
	}
	a.mu.Unlock()

	a.log.Warn("backup failed", "job", jobID, "state", string(state), "error", err)
}

// dropJob removes the job's dir and returns the state to idle — the
// shared tail of Discard and expiry. The dir goes first, under the lock,
// so an idle reading never races the delete.
func (a *App) dropJob(jobID string) {
	a.mu.Lock()
	if a.job.ID != jobID {
		a.mu.Unlock()
		return
	}
	dir := a.dir
	if a.timer != nil {
		a.timer.Stop()
		a.timer = nil
	}
	cancel := a.cancel
	a.cancel = nil
	_ = os.RemoveAll(dir)
	a.dir, a.file = "", ""
	a.job = Progress{State: StateIdle}
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// finishDownload completes a Done() download: the archive is deleted and
// the job returns to idle. Only the job that produced the file may close
// it — a stale Download must not clear a newer job.
func (a *App) finishDownload(jobID, dir string) {
	a.mu.Lock()
	if a.job.ID != jobID || a.job.State != StateSucceeded {
		a.mu.Unlock()
		return
	}
	if a.timer != nil {
		a.timer.Stop()
		a.timer = nil
	}
	a.cancel = nil
	_ = os.RemoveAll(dir)
	a.dir, a.file = "", ""
	a.job = Progress{State: StateIdle}
	a.mu.Unlock()
}

// armExpiry schedules the ready archive's discard at ExpiresAt. A job
// that lost the slot between publishing and here — Discarded in that
// gap — arms nothing: its dir is already gone and a later timer must
// never fire against a newer job's slot.
func (a *App) armExpiry(jobID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.job.ID != jobID || a.job.State != StateSucceeded {
		return
	}
	a.timer = time.AfterFunc(time.Until(a.job.ExpiresAt), func() {
		a.log.Info("backup expired", "job", jobID)
		a.dropJob(jobID)
	})
}

// The progress mutators all take the job's id and no-op once the job
// no longer owns the slot — a Discard may have returned it to idle (or
// a newer job taken it) while this goroutine was still exiting.
func (a *App) setCurrent(jobID, label string) {
	a.mu.Lock()
	if a.job.ID == jobID {
		a.job.Current = label
	}
	a.mu.Unlock()
}

func (a *App) addUnitDone(jobID string) {
	a.mu.Lock()
	if a.job.ID == jobID {
		a.job.UnitsDone++
	}
	a.mu.Unlock()
}

func (a *App) addSkipped(jobID string) {
	a.mu.Lock()
	if a.job.ID == jobID {
		a.job.Skipped++
	}
	a.mu.Unlock()
}

func (a *App) addBytes(jobID string, n int64) {
	a.mu.Lock()
	if a.job.ID == jobID {
		a.job.BytesDone += n
	}
	a.mu.Unlock()
}

// sweepTemp removes nusashell-backup-job-* dirs in os.TempDir() whose
// mtime is over an hour old — crash leftovers. Younger dirs may belong
// to another live process and are left alone.
func (a *App) sweepTemp() {
	entries, err := os.ReadDir(os.TempDir())
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-sweepAge)
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "nusashell-backup-job-") {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(os.TempDir(), e.Name()))
	}
}

// normalizeCategories validates the selection: unknown names are a 400,
// duplicates collapse, an empty result is ErrNoCategories. The returned
// slice is in AllBackupCategories order; whole reports whether the
// deduped set is all six categories.
func normalizeCategories(in []valueobject.BackupCategory) (cats []valueobject.BackupCategory, whole bool, err error) {
	set := make(map[valueobject.BackupCategory]bool, len(in))
	for _, raw := range in {
		c, ok := valueobject.ParseBackupCategory(string(raw))
		if !ok {
			return nil, false, apperror.NewCoded(
				apperror.StatusBadRequest, "invalid_argument",
				fmt.Sprintf("unknown backup category %q", raw), nil)
		}
		set[c] = true
	}
	if len(set) == 0 {
		return nil, false, ErrNoCategories
	}
	for _, c := range valueobject.AllBackupCategories {
		if set[c] {
			cats = append(cats, c)
		}
	}
	return cats, len(cats) == len(valueobject.AllBackupCategories), nil
}

func contains(cats []valueobject.BackupCategory, c valueobject.BackupCategory) bool {
	return slices.Contains(cats, c)
}

func categoryNames(cats []valueobject.BackupCategory) []string {
	names := make([]string, len(cats))
	for i, c := range cats {
		names[i] = string(c)
	}
	sort.Strings(names)
	return names
}

func newJobID() string {
	return fmt.Sprintf("backup-%d", time.Now().UnixNano())
}

// sealStream returns a writer that seals what is written into it into
// out, plus a finish func that closes the plaintext side and reports
// Seal's error. When Seal returns early — a write failure on out — the
// pipe reader is closed with that error so a blocked archive writer
// fails immediately instead of deadlocking the job.
func sealStream(out io.Writer, password string) (io.Writer, func() error) {
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := repobackup.Seal(out, pr, password)
		pr.CloseWithError(err) // nil surfaces to writers as ErrClosedPipe
		done <- err
	}()
	var once sync.Once
	var ferr error
	return pw, func() error {
		once.Do(func() {
			_ = pw.Close()
			ferr = <-done
		})
		return ferr
	}
}

// countingReader feeds every plaintext byte the archive pulls from a
// unit's files into the job's BytesDone.
type countingReader struct {
	r     io.Reader
	a     *App
	jobID string
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.a.addBytes(c.jobID, int64(n))
	}
	return n, err
}
