// Package restore is the use case behind "Import & restart": an uploaded
// backup archive is staged next to the storage root, unlocked when
// sealed, verified against its manifest, and previewed — what a restore
// would overwrite, remove, add, which paths it names that this machine
// lacks, and how the login would land. Nothing outside the staging
// folder changes until a later confirm chapter applies the archive.
package restore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repobackup "github.com/jahrulnr/nusashell/infrastructure/repository/backup"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	reporestore "github.com/jahrulnr/nusashell/infrastructure/repository/restore"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// maxUploadBytes caps one staged upload. A whole-install archive with
// uploads and browser profiles can be large; 16 GiB is far past any
// realistic install while still bounding what one request can write.
const maxUploadBytes = 16 << 30 // 16 GiB

var (
	// ErrNotLocked means Unlock was called with no sealed archive staged.
	ErrNotLocked = errors.New("no locked archive is waiting for a password")
	// ErrWrongPassword is the one unlock failure the owner sees: a wrong
	// password and a damaged file are indistinguishable on purpose.
	ErrWrongPassword = errors.New("wrong password or damaged file")
	// ErrStagingUnavailable means the staging area cannot be created —
	// typically the storage root's parent is not writable.
	ErrStagingUnavailable = errors.New("restore staging is unavailable")
	// ErrTooLarge means the upload exceeded maxUploadBytes.
	ErrTooLarge = errors.New("backup archive is too large")
	// ErrBusy means another intake or confirm operation is in flight.
	ErrBusy = errors.New("a restore operation is already in progress")
	// ErrNotReady means Confirm was called with no validated intake.
	ErrNotReady = errors.New("no validated archive is waiting for confirmation")
	// ErrModeUnavailable means the requested mode cannot run — an
	// unknown mode, or replace on an archive without its full database;
	// a mode the preview does not offer is refused the same way.
	ErrModeUnavailable = errors.New("the requested restore mode is not available for this archive")
	// ErrInvalidChoice means an option contradicts the preview — e.g.
	// restoring the archive's owner password when the preview did not
	// offer that choice.
	ErrInvalidChoice = errors.New("the requested option is not available for this archive")
)

// RoomLister reports the install's current conversation rooms.
// *repoconversation.ConversationRepository satisfies it through an
// adapter at composition.
type RoomLister interface {
	Rooms(ctx context.Context) ([]valueobject.ThreadRef, error)
}

// OwnerState reports whether this install has an owner password — the
// D9 login question's target side.
type OwnerState interface {
	HasOwnerPassword(ctx context.Context) (bool, error)
}

// Threads reports which conversations have work in flight — a restart
// to apply a restore cuts these turns, so the preview names them.
type Threads interface {
	BusyThreads(ctx context.Context) ([]valueobject.BusyThread, error)
}

// Deps are the outside capabilities restore needs.
type Deps struct {
	StorageDir string
	Rooms      RoomLister
	Threads    Threads
	Owner      OwnerState
	// BinaryMigration is the highest migration number this binary
	// embeds — composition counts migration.Files. An archive stamped
	// higher is refused (D6).
	BinaryMigration int
	// ConfigPaths extracts the absolute paths an archive's config.json
	// names, excluding storage.dir and server.* — reporestore.ConfigPaths.
	ConfigPaths func(ctx context.Context, configJSON []byte) []string
	// Restarter restarts this install so the boot-time apply can swap
	// the storage root — nil in tests that never reach the restart phase.
	Restarter Restarter
	// BeforeRestart is the shutdown-barrier hook the composition wires
	// for process-mode restarts — the same one application/update uses.
	BeforeRestart func(ctx context.Context) error
	// RestartLead is the pause between staging the marker and calling
	// Restart, so the page can show the restart phase; defaults to
	// application/update's lead, tests set it small.
	RestartLead time.Duration
	Lifetime    context.Context // server lifetime; the confirm job runs under it
	Log         *slog.Logger
}

// Restarter is the restart capability a confirmed restore needs — the
// same shape application/update declares.
type Restarter interface {
	Mode() string
	Restart(mode string) error
}

// State is where the staged intake stands.
type State string

const (
	StateIdle      State = "idle"
	StateUploading State = "uploading" // body still streaming into staging
	StateLocked    State = "locked"    // sealed archive awaiting its password
	StateInvalid   State = "invalid"   // failed validation; Reason says why
	StateReady     State = "ready"     // validated; Preview describes the restore
)

// Problem is why an intake is invalid — the archive's own error codes
// plus the intake-level ones.
type Problem struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// Intake is the staged upload's public state.
type Intake struct {
	State         State    `json:"state"`
	Name          string   `json:"name"`
	Size          int64    `json:"size"`
	BytesReceived int64    `json:"bytesReceived"` // live count while uploading
	Sealed        bool     `json:"sealed"`
	Reason        *Problem `json:"reason"`
}

// CategoryCount is one archive category's share of the manifest.
type CategoryCount struct {
	Category valueobject.BackupCategory `json:"category"`
	Files    int                        `json:"files"`
	Bytes    int64                      `json:"bytes"`
}

// ArchiveInfo describes the validated archive itself.
type ArchiveInfo struct {
	Name                string          `json:"name"`
	Size                int64           `json:"size"` // the plain archive.zip size
	Sealed              bool            `json:"sealed"`
	CreatedAt           time.Time       `json:"createdAt"`
	AppVersion          string          `json:"appVersion"`
	MigrationNumber     int             `json:"migrationNumber"`
	Whole               bool            `json:"whole"` // all six categories
	Categories          []CategoryCount `json:"categories"`
	IncludesCredentials bool            `json:"includesCredentials"`
	HasOwnerPassword    bool            `json:"hasOwnerPassword"`
}

// ThreadsPreview is the room-level diff a restore would cause. Removed
// is listed for the replace reading — under extend those rooms survive.
type ThreadsPreview struct {
	InArchive   int                     `json:"inArchive"`
	Current     int                     `json:"current"`
	Overwritten []valueobject.ThreadRef `json:"overwritten"`
	Removed     []valueobject.ThreadRef `json:"removed"`
	Added       int                     `json:"added"`
}

// LoginPreview is the D9 answer: kept (target has a password), ask
// (target has none and the archive has one — default No), or none.
type LoginPreview struct {
	Outcome string `json:"outcome"`
	Message string `json:"message"`
}

// Collision is one room-naming conflict an extend restore would hit:
// the incoming room (ConversationID, an archive room id) wanted a
// label or title another room already holds, and takes New instead.
// Old is the name the archive carried; New is the name it will get.
type Collision struct {
	ConversationID string `json:"conversationId"`
	Kind           string `json:"kind"` // "label"|"title"
	Old            string `json:"old"`
	New            string `json:"new"`
}

// Preview is what a restore of the staged archive would do. It is
// rebuilt live on each State read: the archive-derived parts are fixed
// at validation, the room/thread/login parts reflect the install now.
type Preview struct {
	Archive      ArchiveInfo              `json:"archive"`
	Modes        []string                 `json:"modes"` // "replace" for a whole archive with its DB, "extend" whenever a category is declared; first is default
	Threads      ThreadsPreview           `json:"threads"`
	MissingPaths []string                 `json:"missingPaths"`
	Interrupted  []valueobject.BusyThread `json:"interrupted"`
	Login        LoginPreview             `json:"login"`
	// Collisions lists the room renames an extend restore would apply —
	// computed whenever the archive holds chats; the UI shows them only
	// for the extend reading.
	Collisions  []Collision `json:"collisions"`
	StagingPath string      `json:"stagingPath"`
}

// previewBase is the archive-derived half of Preview, computed once when
// the archive validates.
type previewBase struct {
	archive      ArchiveInfo
	modes        []string
	missing      []string
	archiveRooms map[string]bool
	// roomNames is every archived room's id/label/title, sorted by id —
	// the extend preview's collision input and the confirm-time rename
	// input. declared is the manifest's category list verbatim: a
	// selected-but-empty category still counts as declared. entries is
	// the manifest's file list cached for the confirm-time extend
	// totals — ExtendEntries routes the same set staging will write.
	roomNames   []valueobject.RoomName
	declared    []valueobject.BackupCategory
	entries     []valueobject.BackupFile
	hasDB       bool // manifest holds storage/nusashell.db — replace needs it
	fileCount   int
	bytesTotal  int64
	stagingPath string
}

// uploadJob tracks one in-flight body stream: Discard cancels it and
// State reads received bytes without holding the app mutex.
type uploadJob struct {
	cancel context.CancelFunc
	bytes  atomic.Int64
}

// App is the restore use case. One intake at a time; a new upload
// replaces whatever was staged.
type App struct {
	d       Deps
	log     *slog.Logger
	mu      sync.Mutex
	dir     string // staging dir; "" when no intake is staged
	intake  Intake
	base    *previewBase // valid while intake.State == StateReady
	upload  *uploadJob   // non-nil exactly while State == StateUploading
	confirm *confirmJob  // the running or last confirm attempt
}

// New sweeps a staging dir left by an interrupted intake — unless it
// carries pending.json, the apply marker a later chapter writes.
func New(d Deps) *App {
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	a := &App{d: d, log: log}
	removed, err := reporestore.Sweep(d.StorageDir)
	switch {
	case err != nil:
		log.Warn("restore staging sweep failed", "dir", reporestore.Dir(d.StorageDir), "error", err)
	case removed:
		log.Info("restore staging swept", "dir", reporestore.Dir(d.StorageDir))
	}
	return a
}

// Upload stages a new intake, replacing any previous one. The body
// streams to disk under a size cap WITHOUT holding the app mutex — the
// intake publishes "uploading" up front so State stays responsive, and
// Discard cancels the stream. A sealed upload (.nsbak magic) waits for
// Unlock, a plain one is validated in the same call.
func (a *App) Upload(ctx context.Context, name string, body io.Reader) (Intake, error) {
	a.mu.Lock()
	if a.upload != nil || a.confirmRunningLocked() {
		a.mu.Unlock()
		return a.intake, ErrBusy
	}
	a.discardLocked()
	dir, err := reporestore.Ensure(a.d.StorageDir)
	if err != nil {
		a.mu.Unlock()
		return Intake{}, fmt.Errorf("%w: %v", ErrStagingUnavailable, err)
	}
	a.dir = dir
	uCtx, cancel := context.WithCancel(ctx)
	job := &uploadJob{cancel: cancel}
	a.upload = job
	a.intake = Intake{State: StateUploading, Name: name}
	a.mu.Unlock()

	n, streamErr := streamToFile(uCtx, job, reporestore.IncomingPath(dir), body, maxUploadBytes)

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.upload != job {
		// Discarded mid-stream: the staging dir is gone or owned by a
		// newer intake — the stream's writes landed on an unlinked
		// inode, and there is nothing left to publish.
		return a.intake, nil
	}
	a.upload = nil
	if streamErr != nil {
		a.discardLocked()
		return Intake{}, streamErr
	}

	// IsSealed needs only the magic's length; a short read leaves zero
	// bytes that can never match it.
	prefix := make([]byte, 64)
	if f, err := os.Open(reporestore.IncomingPath(dir)); err == nil {
		_, _ = f.ReadAt(prefix, 0)
		f.Close()
	}
	if repobackup.IsSealed(prefix) {
		a.intake = Intake{State: StateLocked, Name: name, Size: n, BytesReceived: n, Sealed: true}
		a.log.Info("restore intake locked", "name", name, "size", n)
		return a.intake, nil
	}

	// Plain upload: it must be the zip the backup wrote. Rename first so
	// the staging layout is uniform, then validate — a non-zip fails as
	// manifest_missing and lands in invalid.
	if err := os.Rename(reporestore.IncomingPath(dir), reporestore.ArchivePath(dir)); err != nil {
		a.discardLocked()
		return Intake{}, err
	}
	return a.validateLocked(ctx, name, n, false)
}

// streamToFile copies body into path under the size cap, reporting
// received bytes into job. The copy runs on its own goroutine so a
// canceled context — Discard, or the client going away — returns
// promptly even while the body is blocked mid-read; closing dst fails
// the goroutine's next write, and the transport's body close unblocks
// its read.
func streamToFile(ctx context.Context, job *uploadJob, path string, body io.Reader, cap int64) (int64, error) {
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	type copyResult struct {
		n   int64
		err error
	}
	done := make(chan copyResult, 1)
	go func() {
		n, err := io.Copy(dst, io.LimitReader(&cancelReader{ctx: ctx, r: &countReader{job: job, r: body}}, cap+1))
		done <- copyResult{n, err}
	}()
	select {
	case <-ctx.Done():
		dst.Close()
		return 0, ctx.Err()
	case res := <-done:
		closeErr := dst.Close()
		if res.err != nil {
			return res.n, res.err
		}
		if closeErr != nil {
			return res.n, closeErr
		}
		if res.n > cap {
			return res.n, fmt.Errorf("%w: the limit is %d bytes", ErrTooLarge, cap)
		}
		return res.n, nil
	}
}

// countReader reports bytes pulled from the body into job.bytes.
type countReader struct {
	job *uploadJob
	r   io.Reader
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.job.bytes.Add(int64(n))
	}
	return n, err
}

// cancelReader fails the next read once ctx is done — how Discard
// aborts an in-flight upload promptly.
type cancelReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *cancelReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// Unlock decrypts a locked (.nsbak) intake with the owner's password and
// validates the result. A wrong password or damaged file keeps the
// sealed upload staged so the owner can retry; the password lives only
// in this call's stack — never in state, errors, or logs.
func (a *App) Unlock(ctx context.Context, password string) (Intake, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.upload != nil {
		return a.intake, ErrBusy
	}
	if a.intake.State != StateLocked || a.dir == "" {
		return a.intake, ErrNotLocked
	}
	incoming := reporestore.IncomingPath(a.dir)
	archive := reporestore.ArchivePath(a.dir)

	src, err := os.Open(incoming)
	if err != nil {
		return a.intake, err
	}
	dst, err := os.OpenFile(archive, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		src.Close()
		return a.intake, err
	}
	plain, err := repobackup.Unseal(src, password)
	var copyErr error
	if err == nil {
		_, copyErr = io.Copy(dst, plain)
	}
	src.Close()
	dst.Close()
	if err != nil || copyErr != nil {
		// Whatever landed in archive.zip is at best partial plaintext —
		// it must not survive a failed unlock.
		os.Remove(archive)
		bad := err
		if bad == nil {
			bad = copyErr
		}
		if errors.Is(bad, repobackup.ErrWrongPasswordOrDamaged) {
			return a.intake, ErrWrongPassword
		}
		return a.intake, bad
	}
	os.Remove(incoming)
	return a.validateLocked(ctx, a.intake.Name, a.intake.Size, true)
}

// State reports the current intake and, once ready, the live preview.
// On idle it returns the idle intake and no preview — not an error.
func (a *App) State(ctx context.Context) (Intake, *Preview, error) {
	a.mu.Lock()
	intake := a.intake
	if intake.State == StateUploading && a.upload != nil {
		intake.BytesReceived = a.upload.bytes.Load()
	}
	base := a.base
	a.mu.Unlock()

	if intake.State != StateReady || base == nil {
		return intake, nil, nil
	}

	rooms, err := a.rooms(ctx)
	if err != nil {
		return intake, nil, err
	}
	var busy []valueobject.BusyThread
	if a.d.Threads != nil {
		if busy, err = a.d.Threads.BusyThreads(ctx); err != nil {
			return intake, nil, err
		}
	}
	ownerHas := false
	if a.d.Owner != nil {
		if ownerHas, err = a.d.Owner.HasOwnerPassword(ctx); err != nil {
			return intake, nil, err
		}
	}

	p := Preview{
		Archive:      base.archive,
		Modes:        base.modes,
		MissingPaths: base.missing,
		Interrupted:  busy,
		StagingPath:  base.stagingPath,
		Login:        loginPreview(ownerHas, base.archive.HasOwnerPassword),
	}
	currentIDs := make(map[string]bool, len(rooms))
	for _, r := range rooms {
		currentIDs[r.ID] = true
	}
	p.Threads.Current = len(rooms)
	p.Threads.InArchive = len(base.archiveRooms)
	for _, r := range rooms {
		if base.archiveRooms[r.ID] {
			p.Threads.Overwritten = append(p.Threads.Overwritten, r)
		} else {
			p.Threads.Removed = append(p.Threads.Removed, r)
		}
	}
	for id := range base.archiveRooms {
		if !currentIDs[id] {
			p.Threads.Added++
		}
	}
	p.Collisions = roomCollisions(rooms, base.roomNames)
	return intake, &p, nil
}

// previewIntn makes the collision preview deterministic — State is
// polled, and a random pick would show a different suggested name on
// every read. Confirm recomputes with real randomness at apply time.
func previewIntn(int) int { return 0 }

// roomCollisions runs the domain naming rule over the live rooms and
// the archived ones, reporting only the names that actually change.
func roomCollisions(current []valueobject.ThreadRef, incoming []valueobject.RoomName) []Collision {
	if len(incoming) == 0 {
		return nil
	}
	cur := make([]valueobject.RoomName, len(current))
	for i, r := range current {
		cur[i] = valueobject.RoomName{ID: r.ID, Label: r.Label, Title: r.Title}
	}
	orig := make(map[string]valueobject.RoomName, len(incoming))
	for _, in := range incoming {
		orig[in.ID] = in
	}
	var out []Collision
	for _, rn := range valueobject.ResolveRoomNames(cur, incoming, previewIntn) {
		o := orig[rn.ID]
		if rn.LabelChanged {
			out = append(out, Collision{ConversationID: rn.ID, Kind: "label", Old: o.Label, New: rn.Label})
		}
		if rn.TitleChanged {
			out = append(out, Collision{ConversationID: rn.ID, Kind: "title", Old: o.Title, New: rn.Title})
		}
	}
	return out
}

// Discard drops the staged intake and its whole staging directory. An
// in-flight upload is canceled first — its stream aborts at the next
// read and its post-stream publish finds the job gone.
func (a *App) Discard() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.upload != nil {
		a.upload.cancel()
	}
	a.discardLocked()
}

func (a *App) discardLocked() {
	a.upload = nil
	if a.dir != "" {
		if err := reporestore.Remove(a.d.StorageDir); err != nil {
			a.log.Warn("restore staging remove failed", "dir", a.dir, "error", err)
		}
		a.dir = ""
	}
	a.intake = Intake{State: StateIdle}
	a.base = nil
}

// confirmRunningLocked reports whether a confirm job is still running —
// Upload must not touch staging while it extracts.
func (a *App) confirmRunningLocked() bool {
	return a.confirm != nil && a.confirm.running()
}

func (a *App) rooms(ctx context.Context) ([]valueobject.ThreadRef, error) {
	if a.d.Rooms == nil {
		return nil, nil
	}
	return a.d.Rooms.Rooms(ctx)
}

// validateLocked runs the full archive check on staging/archive.zip —
// open, manifest, Verify, then the D6 revision gate — and on success
// builds the archive-derived preview half. Every failure lands the
// intake in invalid with a Problem; the staged file stays until
// Discard.
func (a *App) validateLocked(ctx context.Context, name string, size int64, sealed bool) (Intake, error) {
	r, err := repobackup.OpenArchive(reporestore.ArchivePath(a.dir))
	if err != nil {
		return a.markInvalid(name, size, sealed, problemOf(err)), nil
	}
	defer r.Close()
	if err := r.Verify(); err != nil {
		return a.markInvalid(name, size, sealed, problemOf(err)), nil
	}
	m := r.Manifest()
	if m.MigrationNumber > a.d.BinaryMigration {
		return a.markInvalid(name, size, sealed, &Problem{
			Code:   "revision_too_new",
			Detail: fmt.Sprintf("the archive needs migration %d but this NusaShell knows %d", m.MigrationNumber, a.d.BinaryMigration),
		}), nil
	}
	base, err := a.buildBase(ctx, r, m, name, size, sealed)
	if err != nil {
		a.log.Error("restore preview build failed", "name", name, "error", err)
		return a.markInvalid(name, size, sealed, &Problem{Code: "preview_failed", Detail: err.Error()}), nil
	}
	a.base = base
	a.intake = Intake{State: StateReady, Name: name, Size: size, Sealed: sealed}
	a.log.Info("restore archive ready", "name", name, "size", size, "sealed", sealed,
		"migration", m.MigrationNumber, "appVersion", m.AppVersion)
	return a.intake, nil
}

func (a *App) markInvalid(name string, size int64, sealed bool, p *Problem) Intake {
	a.base = nil
	a.intake = Intake{State: StateInvalid, Name: name, Size: size, Sealed: sealed, Reason: p}
	a.log.Info("restore archive invalid", "name", name, "code", p.Code)
	return a.intake
}

func problemOf(err error) *Problem {
	if ae, ok := errors.AsType[*repobackup.ArchiveError](err); ok {
		return &Problem{Code: ae.Code, Detail: ae.Detail}
	}
	return &Problem{Code: "invalid_archive", Detail: err.Error()}
}

// buildBase computes the archive-derived preview parts while the
// verified reader is open: category counts, the room ids the archive
// carries, the missing-path list (config paths plus project folders),
// and the mode list.
func (a *App) buildBase(ctx context.Context, r *repobackup.ArchiveReader, m valueobject.BackupManifest, name string, size int64, sealed bool) (*previewBase, error) {
	mFiles := r.Entries()
	counts := map[valueobject.BackupCategory]*CategoryCount{}
	for _, f := range mFiles {
		c, ok := counts[f.Category]
		if !ok {
			c = &CategoryCount{Category: f.Category}
			counts[f.Category] = c
		}
		c.Files++
		c.Bytes += f.Size
	}
	// Every DECLARED category appears, even one holding zero files —
	// a selected-but-empty category is still restorable — in manifest
	// (canonical) order, not first-seen file order. Whole and
	// IncludesCredentials read the manifest's declared categories too.
	catRank := map[valueobject.BackupCategory]int{}
	for i, c := range valueobject.AllBackupCategories {
		catRank[c] = i
	}
	for _, c := range m.Categories {
		if _, ok := counts[c]; !ok {
			counts[c] = &CategoryCount{Category: c}
		}
	}
	order := make([]valueobject.BackupCategory, 0, len(counts))
	for c := range counts {
		order = append(order, c)
	}
	sort.Slice(order, func(i, j int) bool { return catRank[order[i]] < catRank[order[j]] })
	cats := make([]CategoryCount, 0, len(order))
	for _, c := range order {
		cats = append(cats, *counts[c])
	}
	declared := map[valueobject.BackupCategory]bool{}
	for _, c := range m.Categories {
		declared[c] = true
	}
	whole := len(declared) == len(valueobject.AllBackupCategories)
	includesCreds := declared[valueobject.BackupCredentials]

	archiveRooms := map[string]bool{}
	var roomNames []valueobject.RoomName
	const convPrefix = "storage/conversations/"
	const metaSuffix = "/meta.json"
	var fileCount int
	var bytesTotal int64
	hasDB := false
	for _, f := range mFiles {
		fileCount++
		bytesTotal += f.Size
		if f.Name == "storage/nusashell.db" {
			hasDB = true
		}
		if !strings.HasPrefix(f.Name, convPrefix) || !strings.HasSuffix(f.Name, metaSuffix) {
			continue
		}
		if f.Category != valueobject.BackupChats {
			continue // a conversations/ path tagged otherwise is not a room
		}
		id := strings.TrimSuffix(strings.TrimPrefix(f.Name, convPrefix), metaSuffix)
		if id == "" || strings.Contains(id, "/") {
			continue
		}
		archiveRooms[id] = true
		// The room's label/title feed the extend collision preview and
		// the confirm-time rename decision; the directory name is the
		// authoritative id.
		if raw, err := r.ReadEntry(f.Name, 1<<20); err == nil {
			if rn, err := repoconversation.ReadRoomNames(bytes.NewReader(raw)); err == nil {
				rn.ID = id
				roomNames = append(roomNames, rn)
			}
		}
	}
	sort.Slice(roomNames, func(i, j int) bool { return roomNames[i].ID < roomNames[j].ID })

	missing, err := a.missingPaths(ctx, r, whole)
	if err != nil {
		return nil, err
	}

	// Modes are what this archive can actually do: replace needs the
	// whole install AND its nusashell.db; extend is offered whenever
	// the manifest declares at least one category — every declared
	// category restores selectively now.
	var modes []string
	if whole && hasDB {
		modes = append(modes, "replace")
	}
	if len(m.Categories) > 0 {
		modes = append(modes, "extend")
	}

	var archiveSize int64
	if fi, err := os.Stat(reporestore.ArchivePath(a.dir)); err == nil {
		archiveSize = fi.Size()
	}
	return &previewBase{
		archive: ArchiveInfo{
			Name: name, Size: archiveSize, Sealed: sealed,
			CreatedAt: m.CreatedAt, AppVersion: m.AppVersion,
			MigrationNumber: m.MigrationNumber, Whole: whole,
			Categories: cats, IncludesCredentials: includesCreds,
			// The D9 offer needs the database the opt-in would write
			// into — a scoped archive can carry the manifest flag without
			// nusashell.db, and offering consent it cannot apply would
			// be a lie.
			HasOwnerPassword: m.HasOwnerPassword && hasDB,
		},
		modes:        modes,
		missing:      missing,
		archiveRooms: archiveRooms,
		roomNames:    roomNames,
		declared:     m.Categories,
		entries:      mFiles,
		hasDB:        hasDB,
		fileCount:    fileCount,
		bytesTotal:   bytesTotal,
		stagingPath:  a.dir,
	}, nil
}

// missingPaths is the D5 list: absolute paths the archive's config.json
// names, plus every project folder the archive carries, that do not
// exist on this machine.
func (a *App) missingPaths(ctx context.Context, r *repobackup.ArchiveReader, whole bool) ([]string, error) {
	var candidates []string
	if a.d.ConfigPaths != nil {
		if raw, err := r.ReadEntry("config.json", 4<<20); err == nil {
			candidates = append(candidates, a.d.ConfigPaths(ctx, raw)...)
		} else if !isArchiveMiss(err) {
			return nil, err
		}
	}
	candidates = append(candidates, a.archiveProjectFolders(ctx, r, whole)...)

	seen := map[string]bool{}
	var missing []string
	for _, p := range candidates {
		p = filepath.Clean(p)
		if seen[p] {
			continue
		}
		seen[p] = true
		if _, err := os.Stat(p); err != nil {
			missing = append(missing, p)
		}
	}
	sort.Strings(missing)
	return missing, nil
}

func isArchiveMiss(err error) bool {
	var ae *repobackup.ArchiveError
	return errors.As(err, &ae) && ae.Code == repobackup.CodeEntryUnlisted
}

// archiveProjectFolders collects project folder paths from the archive:
// the domains/projects.json document when present, and — for a whole
// archive — the projects table of the staged nusashell.db copy.
func (a *App) archiveProjectFolders(ctx context.Context, r *repobackup.ArchiveReader, whole bool) []string {
	var folders []string
	if raw, err := r.ReadEntry("domains/projects.json", 16<<20); err == nil {
		var doc struct {
			Projects []struct {
				Folders []string `json:"folders"`
			} `json:"projects"`
		}
		if json.Unmarshal(raw, &doc) == nil {
			for _, p := range doc.Projects {
				folders = append(folders, p.Folders...)
			}
		}
	} else if !isArchiveMiss(err) {
		a.log.Warn("restore preview: cannot read domains/projects.json", "error", err)
	}
	if whole && r.HasEntry("storage/nusashell.db") {
		folders = append(folders, a.projectFoldersFromDB(ctx, r)...)
	}
	return folders
}

// projectFoldersFromDB extracts only storage/nusashell.db to a temp file
// under staging, opens the copy with the binary's migrations, lists
// projects through the repository, and removes the copy.
func (a *App) projectFoldersFromDB(ctx context.Context, r *repobackup.ArchiveReader) []string {
	tmp, err := os.CreateTemp(a.dir, ".preview-db-*")
	if err != nil {
		a.log.Warn("restore preview: cannot stage nusashell.db copy", "error", err)
		return nil
	}
	dbPath := tmp.Name()
	tmp.Close()
	defer os.Remove(dbPath)

	out, err := os.Create(dbPath)
	if err != nil {
		return nil
	}
	if err := r.CopyEntry("storage/nusashell.db", out); err != nil {
		out.Close()
		return nil
	}
	if err := out.Close(); err != nil {
		return nil
	}
	db, err := store.Open(ctx, dbPath, migration.Files)
	if err != nil {
		a.log.Warn("restore preview: cannot open archived nusashell.db", "error", err)
		return nil
	}
	defer db.Close()
	projects, err := repoproject.New(db).List(ctx)
	if err != nil {
		a.log.Warn("restore preview: cannot list archived projects", "error", err)
		return nil
	}
	var folders []string
	for _, p := range projects {
		folders = append(folders, p.Folders()...)
	}
	return folders
}

func loginPreview(targetHas, archiveHas bool) LoginPreview {
	switch {
	case targetHas:
		return LoginPreview{Outcome: "kept", Message: "Your current password and login stay as they are."}
	case archiveHas:
		return LoginPreview{Outcome: "ask", Message: "Restore the NusaShell password from this backup?"}
	default:
		return LoginPreview{Outcome: "none", Message: "This backup holds no NusaShell password."}
	}
}
