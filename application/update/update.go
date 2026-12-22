// Package update is the use case behind "is a newer NusaShell release out, and
// can this process take it?". Checking reads one cached answer: when to ask
// the release source is application policy here, and whether a release is
// newer than the running build is the domain's Version.NewerThan decision.
// Installing is one background job: download, verify, install, restart.
package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"sync"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const (
	// checkTimeout bounds one release lookup. The lookup is shared by every
	// caller, so it must not run unbounded when the network is stuck.
	checkTimeout = 15 * time.Second
	// installTimeout bounds one whole install, so a stalled download cannot
	// hold the single install slot forever.
	installTimeout = 20 * time.Minute
	// maxBinary and maxChecksums cap what an install accepts from a release.
	maxBinary    = 256 << 20
	maxChecksums = 64 << 10
	// restartLead gives the progress view time to show the restart phase
	// before the process goes away.
	restartLead = 1200 * time.Millisecond
)

var (
	// ErrBusy means an install is already running.
	ErrBusy = errors.New("an update is already running")
	// ErrDisabled means this build cannot check for or install releases.
	ErrDisabled = errors.New("updates are not available for this build")
	// ErrNoUpdate means the latest known release is not newer than this build.
	ErrNoUpdate = errors.New("no newer release is available")
	// ErrNoRelease means no release has been looked up yet.
	ErrNoRelease = errors.New("no release is known yet; check for updates first")
)

// Info is the update picture a caller renders. Current is the running build's
// version text ("dev" for a source build). Enabled is false when the build has
// no release version, so no lookup ever runs for it. Installable is false where
// this build cannot replace itself with a release file.
type Info struct {
	Current        string
	Enabled        bool
	Installable    bool
	Latest         string
	Available      bool
	PublishedAt    time.Time
	URL            string
	Notes          string
	InstallCommand string
	CheckedAt      time.Time
	Error          string
}

// Phase is the step an install is on. Restart is the last one.
type Phase string

const (
	PhaseDownload Phase = "download"
	PhaseVerify   Phase = "verify"
	PhaseInstall  Phase = "install"
	PhaseRestart  Phase = "restart"
)

// State is where an install stands.
type State string

const (
	StateIdle      State = "idle"
	StateRunning   State = "running"
	StateSucceeded State = "succeeded"
	StateFailed    State = "failed"
)

// Progress is what an install reports while it runs and after it ends.
// Restart names the restart path once the restart phase begins: "service"
// when the host service manager restarts the WebUI, "process" for a
// foreground run that replaces itself, "installer" when an install step
// outside this executable puts the release in place and this process keeps
// running.
type Progress struct {
	State      State
	Phase      Phase
	Version    string
	BytesDone  int64
	BytesTotal int64
	Restart    string
	Error      string
}

// Restarter puts the freshly installed release into use. Mode says which
// path applies; Restart takes it. The "process" path does not return on
// success, because the process it replaces is the caller.
type Restarter interface {
	Mode() string
	Restart(mode string) error
}

// Deps are the outside capabilities an update needs. The asset names are
// release conventions the composition root owns. BinaryAsset names the
// release file this platform installs for a release version; nil on a
// platform the release does not build for, which turns installing off there.
type Deps struct {
	Source         service.ReleaseSource
	Binary         drepo.InstalledBinary
	Restarter      Restarter
	BinaryAsset    func(version string) string
	ChecksumsAsset string
	// InstallBlocked, when set, is why this process may not replace the
	// installation: it is not the installed binary. Installing from a
	// checkout, a test instance, or a temp copy would overwrite the real
	// install and restart its service from under the owner.
	InstallBlocked string
	// BeforeRestart runs the shutdown barrier before a process-mode restart
	// replaces this image: the replacement must not start over work the old
	// process killed on its way out. Service mode takes the signal path
	// instead — the manager's stop runs the same barrier — so the hook is
	// not called there.
	BeforeRestart func(ctx context.Context) error
	// Companion is the second executable each release ships beside the
	// binary on this platform — on Windows, nusashellw.exe, the launcher
	// the service runs. It is downloaded and verified with the binary and
	// committed just before it. Nil where the platform has none.
	Companion *Companion
	// Lifetime bounds background work; cancelling it stops an install.
	Lifetime context.Context
}

// Companion pairs a release asset with the installed file it replaces.
type Companion struct {
	Asset  string
	Binary drepo.InstalledBinary
}

// App answers update queries from one cached release lookup and runs at most
// one install at a time.
type App struct {
	deps           Deps
	current        func() string
	installCommand string
	ttl            time.Duration
	now            func() time.Time
	restartLead    time.Duration

	// cacheMu guards the release cache. A caller arriving while a lookup is in
	// flight waits and reads its result, so a burst of polls costs one request.
	cacheMu    sync.Mutex
	attempted  time.Time
	release    valueobject.Release
	hasRelease bool
	checkedAt  time.Time
	lastErr    string

	// jobMu guards the install. It is separate from cacheMu so a progress poll
	// never waits behind a release lookup.
	jobMu sync.Mutex
	job   Progress
}

// New binds the check and the install to their capabilities, the running
// build's version — current is asked each time it is needed, so an installed
// version read from a file is always fresh — the command that installs the
// latest release, and how long a lookup stays fresh. A version that is not
// MAJOR.MINOR.PATCH disables checking.
func New(deps Deps, current func() string, installCommand string, ttl time.Duration) *App {
	if deps.Lifetime == nil {
		deps.Lifetime = context.Background()
	}
	return &App{
		deps:           deps,
		current:        current,
		installCommand: installCommand,
		ttl:            ttl,
		now:            time.Now,
		restartLead:    restartLead,
		job:            Progress{State: StateIdle},
	}
}

// enabled reports whether the current version text parses as a release
// version; anything else ("", "dev") means this build never checks.
func (a *App) enabled() bool {
	_, err := valueobject.ParseVersion(a.current())
	return err == nil
}

// Status returns the cached picture. It looks the source up first when no
// lookup has run yet or the last attempt is older than the TTL.
func (a *App) Status(ctx context.Context) Info {
	return a.refresh(ctx, false)
}

// Watch polls the release source on the server lifetime — right away,
// then every ttl — and calls notify once for each newly seen latest
// version that is newer than this build. A version this process already
// announced is not repeated. It returns when ctx ends and does nothing
// when this build cannot check (a dev version).
func (a *App) Watch(ctx context.Context, notify func(Info)) {
	if !a.enabled() {
		return
	}
	notified := ""
	for {
		if info := a.Status(ctx); info.Available && info.Latest != notified {
			notified = info.Latest
			notify(info)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(a.ttl):
		}
	}
}

// Check looks the source up now, whatever the cache says.
func (a *App) Check(ctx context.Context) Info {
	return a.refresh(ctx, true)
}

func (a *App) refresh(ctx context.Context, force bool) Info {
	a.cacheMu.Lock()
	defer a.cacheMu.Unlock()
	if a.enabled() && (force || a.attempted.IsZero() || a.now().Sub(a.attempted) >= a.ttl) {
		a.attempted = a.now()
		// The lookup is shared by every caller, so it must not die with the
		// request that happened to start it.
		lookup, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkTimeout)
		defer cancel()
		rel, err := a.deps.Source.Latest(lookup)
		if err != nil {
			a.lastErr = err.Error()
		} else {
			a.release, a.hasRelease, a.checkedAt, a.lastErr = rel, true, a.now(), ""
		}
	}
	return a.info()
}

// info projects the cache. A failed later attempt keeps the last good release
// visible next to its error, so a flaky network never hides a known update.
func (a *App) info() Info {
	text := a.current()
	current, err := valueobject.ParseVersion(text)
	enabled := err == nil
	info := Info{
		Current:        text,
		Enabled:        enabled,
		Installable:    a.installable(),
		InstallCommand: a.installCommand,
		CheckedAt:      a.checkedAt,
		Error:          a.lastErr,
	}
	if a.hasRelease {
		v := a.release.Version()
		info.Latest = v.String()
		info.Available = enabled && v.NewerThan(current)
		info.PublishedAt = a.release.PublishedAt()
		info.URL = a.release.URL()
		info.Notes = a.release.Notes()
	}
	return info
}

func (a *App) installable() bool {
	return a.enabled() && a.deps.BinaryAsset != nil && a.deps.InstallBlocked == ""
}

// Install starts the update to the latest known release and returns at once.
// The download, checksum check, install, and restart run in the background;
// Progress reports them. Only one install runs at a time.
func (a *App) Install() (Progress, error) {
	if a.deps.InstallBlocked != "" {
		// Say which binary would be replaced and why this process may not do
		// it — a bare "updates are disabled" hides the reason the owner
		// needs to run the right binary.
		return a.Progress(), fmt.Errorf("%w: %s", ErrDisabled, a.deps.InstallBlocked)
	}
	if !a.installable() {
		return a.Progress(), ErrDisabled
	}
	a.cacheMu.Lock()
	rel, has := a.release, a.hasRelease
	a.cacheMu.Unlock()
	if !has {
		return a.Progress(), ErrNoRelease
	}
	current, _ := valueobject.ParseVersion(a.current())
	if !rel.Version().NewerThan(current) {
		return a.Progress(), ErrNoUpdate
	}
	a.jobMu.Lock()
	defer a.jobMu.Unlock()
	// Succeeded means the new binary is on disk and this process still
	// has to restart. Another install in that window would download and
	// replace the binary again before the first restart lands.
	if a.job.State == StateRunning || a.job.State == StateSucceeded {
		return a.job, ErrBusy
	}
	a.job = Progress{State: StateRunning, Phase: PhaseDownload, Version: rel.Version().String()}
	go a.run(rel)
	return a.job, nil
}

// Progress reports the latest install, or an idle state before any has run.
func (a *App) Progress() Progress {
	a.jobMu.Lock()
	defer a.jobMu.Unlock()
	return a.job
}

// run is one install from download to restart. Each phase either hands the
// next one a verified file or stops with its error recorded. The installed
// executable is replaced only by a committed, checksum-matched file, so every
// failure before the commit leaves the running executable as it was.
func (a *App) run(rel valueobject.Release) {
	ctx, cancel := context.WithTimeout(a.deps.Lifetime, installTimeout)
	defer cancel()
	version := rel.Version().String()

	assetName := a.deps.BinaryAsset(version)
	bin, ok := rel.Asset(assetName)
	if !ok {
		a.fail(PhaseDownload, fmt.Errorf("release %s has no %s file", version, assetName))
		return
	}
	sums, ok := rel.Asset(a.deps.ChecksumsAsset)
	if !ok {
		a.fail(PhaseDownload, fmt.Errorf("release %s has no %s file", version, a.deps.ChecksumsAsset))
		return
	}
	var comp valueobject.Asset
	if a.deps.Companion != nil {
		comp, ok = rel.Asset(a.deps.Companion.Asset)
		if !ok {
			a.fail(PhaseDownload, fmt.Errorf("release %s has no %s file", version, a.deps.Companion.Asset))
			return
		}
	}

	staged, err := a.deps.Binary.Stage()
	if err != nil {
		a.fail(PhaseDownload, err)
		return
	}
	var compStaged drepo.BinaryStaging
	// discardBoth drops every staging still open; a nil staging is a no-op.
	discardBoth := func() {
		_ = staged.Discard()
		if compStaged != nil {
			_ = compStaged.Discard()
		}
	}
	if a.deps.Companion != nil {
		compStaged, err = a.deps.Companion.Binary.Stage()
		if err != nil {
			_ = staged.Discard()
			a.fail(PhaseDownload, err)
			return
		}
	}
	total := bin.Size()
	if a.deps.Companion != nil {
		total += comp.Size()
	}
	a.setTotal(total)
	digest := sha256.New()
	counted := &byteCounter{a: a}
	if _, err := a.deps.Source.Fetch(ctx, bin.URL(), io.MultiWriter(staged, digest, counted), maxBinary); err != nil {
		discardBoth()
		a.fail(PhaseDownload, err)
		return
	}
	var compDigest hash.Hash
	if a.deps.Companion != nil {
		compDigest = sha256.New()
		if _, err := a.deps.Source.Fetch(ctx, comp.URL(), io.MultiWriter(compStaged, compDigest, counted), maxBinary); err != nil {
			discardBoth()
			a.fail(PhaseDownload, err)
			return
		}
	}

	a.setPhase(PhaseVerify)
	var listing bytes.Buffer
	if _, err := a.deps.Source.Fetch(ctx, sums.URL(), &listing, maxChecksums); err != nil {
		discardBoth()
		a.fail(PhaseVerify, err)
		return
	}
	checks, err := valueobject.ParseChecksums(listing.String())
	if err == nil {
		err = checks.Verify(bin.Name(), hex.EncodeToString(digest.Sum(nil)))
	}
	if err == nil && a.deps.Companion != nil {
		err = checks.Verify(comp.Name(), hex.EncodeToString(compDigest.Sum(nil)))
	}
	if err != nil {
		discardBoth()
		a.fail(PhaseVerify, err)
		return
	}

	a.setPhase(PhaseInstall)
	if a.deps.Companion != nil {
		// The launcher does not depend on the CLI's version, so a new
		// launcher with the old CLI still runs.
		if err := compStaged.Commit(); err != nil {
			_ = staged.Discard()
			a.fail(PhaseInstall, err)
			return
		}
	}
	if err := staged.Commit(); err != nil {
		a.fail(PhaseInstall, err)
		return
	}

	mode := a.deps.Restarter.Mode()
	a.setRestart(mode)
	select {
	case <-time.After(a.restartLead):
	case <-ctx.Done():
		a.fail(PhaseRestart, fmt.Errorf("installed %s; the restart was cancelled", version))
		return
	}
	// Shut down before replacing the process, not after: a process-mode
	// restart execs this image, and anything still running would die with the
	// old one, unsaved.
	if mode != "service" && a.deps.BeforeRestart != nil {
		if err := a.deps.BeforeRestart(ctx); err != nil {
			a.fail(PhaseRestart, fmt.Errorf("installed %s, but the shutdown before the restart failed: %w", version, err))
			return
		}
	}
	if err := a.deps.Restarter.Restart(mode); err != nil {
		a.fail(PhaseRestart, fmt.Errorf("installed %s, but restarting failed: %w", version, err))
		return
	}
	a.succeed()
}

func (a *App) setTotal(total int64) {
	a.jobMu.Lock()
	a.job.BytesTotal, a.job.BytesDone = total, 0
	a.jobMu.Unlock()
}

func (a *App) setPhase(p Phase) {
	a.jobMu.Lock()
	a.job.Phase = p
	a.jobMu.Unlock()
}

func (a *App) setRestart(mode string) {
	a.jobMu.Lock()
	a.job.Phase, a.job.Restart = PhaseRestart, mode
	a.jobMu.Unlock()
}

func (a *App) addBytes(n int64) {
	a.jobMu.Lock()
	a.job.BytesDone += n
	a.jobMu.Unlock()
}

func (a *App) fail(phase Phase, err error) {
	a.jobMu.Lock()
	a.job.State, a.job.Phase, a.job.Error = StateFailed, phase, err.Error()
	a.jobMu.Unlock()
}

func (a *App) succeed() {
	a.jobMu.Lock()
	a.job.State = StateSucceeded
	a.jobMu.Unlock()
}

// byteCounter feeds downloaded bytes into the install's progress.
type byteCounter struct{ a *App }

func (c *byteCounter) Write(p []byte) (int, error) {
	c.a.addBytes(int64(len(p)))
	return len(p), nil
}
