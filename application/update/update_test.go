package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const (
	ttl      = time.Hour
	binName  = "nusashell-linux-amd64"
	binURL   = "https://dl.test/bin"
	sumsURL  = "https://dl.test/sums"
	binPath  = "/home/u/.local/bin/nusashell"
	relNotes = "### Added\n\n- thing"
)

// fakeSource answers lookups from a scripted release and serves files by URL.
type fakeSource struct {
	mu        sync.Mutex
	calls     int
	sawCancel bool
	rel       valueobject.Release
	relErr    error
	files     map[string][]byte
	fetchErr  map[string]error
	gate      chan struct{} // when set, the binary fetch waits for it to close
}

func (f *fakeSource) Latest(ctx context.Context) (valueobject.Release, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if ctx.Err() != nil {
		f.sawCancel = true
	}
	return f.rel, f.relErr
}

func (f *fakeSource) Fetch(_ context.Context, url string, dst io.Writer, limit int64) (int64, error) {
	if f.gate != nil && url == binURL {
		<-f.gate
	}
	f.mu.Lock()
	err, body := f.fetchErr[url], f.files[url]
	f.mu.Unlock()
	if err != nil {
		return 0, err
	}
	if int64(len(body)) > limit {
		return 0, errors.New("file exceeds limit")
	}
	n, err := dst.Write(body)
	return int64(n), err
}

func (f *fakeSource) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// fakeBinary stages in memory and records what was committed or discarded.
type fakeBinary struct {
	mu        sync.Mutex
	installed []byte
	stagings  []*fakeStaging
	name      string
	order     *[]string
}

func (b *fakeBinary) Path() string { return binPath }

func (b *fakeBinary) Stage() (drepo.BinaryStaging, error) {
	s := &fakeStaging{owner: b}
	b.mu.Lock()
	b.stagings = append(b.stagings, s)
	b.mu.Unlock()
	return s, nil
}

// fakeStaging buffers writes; Commit publishes the buffer as the installed file.
type fakeStaging struct {
	owner     *fakeBinary
	buf       bytes.Buffer
	committed bool
	discarded bool
}

func (s *fakeStaging) Write(p []byte) (int, error) { return s.buf.Write(p) }

func (s *fakeStaging) Commit() error {
	s.committed = true
	s.owner.mu.Lock()
	s.owner.installed = s.buf.Bytes()
	if s.owner.order != nil {
		*s.owner.order = append(*s.owner.order, s.owner.name)
	}
	s.owner.mu.Unlock()
	return nil
}

func (s *fakeStaging) Discard() error {
	s.discarded = true
	return nil
}

// fakeRestarter records which path a restart took.
type fakeRestarter struct {
	mode  string
	err   error
	mu    sync.Mutex
	calls []string
}

func (r *fakeRestarter) Mode() string { return r.mode }

func (r *fakeRestarter) Restart(mode string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, mode)
	return r.err
}

func (r *fakeRestarter) restarted() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

func version(t *testing.T, s string) valueobject.Version {
	t.Helper()
	v, err := valueobject.ParseVersion(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// release builds a release whose binary and checksums are served by fakeSource.
func release(t *testing.T, v string, payload []byte, sums string) *fakeSource {
	t.Helper()
	bin, err := valueobject.NewAsset(binName, binURL, int64(len(payload)))
	if err != nil {
		t.Fatal(err)
	}
	sumAsset, err := valueobject.NewAsset("SHA256SUMS", sumsURL, int64(len(sums)))
	if err != nil {
		t.Fatal(err)
	}
	rel, err := valueobject.NewRelease(version(t, v), "https://gh.test/releases/"+v, relNotes,
		time.Date(2026, 10, 28, 0, 0, 0, 0, time.UTC), []valueobject.Asset{bin, sumAsset})
	if err != nil {
		t.Fatal(err)
	}
	return &fakeSource{
		rel:      rel,
		files:    map[string][]byte{binURL: payload, sumsURL: []byte(sums)},
		fetchErr: map[string]error{},
	}
}

// goodSums is the SHA256SUMS line sha256sum would write for payload.
func goodSums(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]) + "  " + binName + "\n"
}

// desktopRelease scripts a Desktop-shaped release: the NSIS installer asset
// named for its version, plus the shared checksum listing.
func desktopRelease(t *testing.T, v string, payload []byte) *fakeSource {
	t.Helper()
	name := "NusaShell-Desktop-" + v + "-win-x64.exe"
	url := "https://dl.test/desktop-" + v
	sum := sha256.Sum256(payload)
	sums := hex.EncodeToString(sum[:]) + "  " + name + "\n"
	asset, err := valueobject.NewAsset(name, url, int64(len(payload)))
	if err != nil {
		t.Fatal(err)
	}
	sumAsset, err := valueobject.NewAsset("SHA256SUMS", sumsURL, int64(len(sums)))
	if err != nil {
		t.Fatal(err)
	}
	rel, err := valueobject.NewRelease(version(t, v), "https://gh.test/releases/"+v, relNotes,
		time.Date(2026, 10, 28, 0, 0, 0, 0, time.UTC), []valueobject.Asset{asset, sumAsset})
	if err != nil {
		t.Fatal(err)
	}
	return &fakeSource{
		rel:      rel,
		files:    map[string][]byte{url: payload, sumsURL: []byte(sums)},
		fetchErr: map[string]error{},
	}
}

func newApp(t *testing.T, src *fakeSource, current string, bin *fakeBinary, rst *fakeRestarter) *App {
	t.Helper()
	return newAppFn(t, src, func() string { return current }, bin, rst)
}

// newAppFn binds an App to a current-version reader, so a test can change the
// installed version under it.
func newAppFn(t *testing.T, src *fakeSource, current func() string, bin *fakeBinary, rst *fakeRestarter) *App {
	t.Helper()
	app := New(Deps{
		Source:         src,
		Binary:         bin,
		Restarter:      rst,
		BinaryAsset:    func(string) string { return binName },
		ChecksumsAsset: "SHA256SUMS",
		Lifetime:       context.Background(),
	}, current, "curl -fsSL install.sh | bash", ttl)
	app.restartLead = 0
	return app
}

// clock is a settable time source for the release cache.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

// waitDone polls until the install leaves the running state.
func waitDone(t *testing.T, app *App) Progress {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p := app.Progress(); p.State != StateRunning {
			return p
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("install did not finish")
	return Progress{}
}

// --- release check ---------------------------------------------------------

func TestDevBuildNeverAsksTheSource(t *testing.T) {
	src := release(t, "0.1.0", []byte("x"), goodSums([]byte("x")))
	app := newApp(t, src, "dev", &fakeBinary{}, &fakeRestarter{mode: "process"})
	info := app.Status(context.Background())
	if info.Enabled || info.Installable || info.Available || info.Latest != "" {
		t.Fatalf("dev build reported update state: %+v", info)
	}
	if info.Current != "dev" {
		t.Fatalf("current = %q, want dev", info.Current)
	}
	if n := src.count(); n != 0 {
		t.Fatalf("dev build asked the source %d times", n)
	}
}

func TestNonSemverCurrentDisablesCheck(t *testing.T) {
	src := release(t, "0.1.0", []byte("x"), goodSums([]byte("x")))
	app := newApp(t, src, "0.1", &fakeBinary{}, &fakeRestarter{})
	if info := app.Status(context.Background()); info.Enabled {
		t.Fatal("a non-MAJOR.MINOR.PATCH build was treated as a release")
	}
	if src.count() != 0 {
		t.Fatal("non-release build asked the source")
	}
}

func TestEmptyCurrentNeverAsksTheSource(t *testing.T) {
	src := release(t, "0.1.0", []byte("x"), goodSums([]byte("x")))
	app := newApp(t, src, "", &fakeBinary{}, &fakeRestarter{})
	info := app.Status(context.Background())
	if info.Enabled || info.Installable || info.Available || info.Latest != "" {
		t.Fatalf("empty current reported update state: %+v", info)
	}
	if info.Current != "" {
		t.Fatalf("current = %q, want empty", info.Current)
	}
	if n := src.count(); n != 0 {
		t.Fatalf("empty current asked the source %d times", n)
	}
}

// The installed version is read each time it is needed: a Desktop update
// staged beside a running Core must stop offering the release the moment the
// file reports that version.
func TestInstalledVersionSwitchFlipsAvailable(t *testing.T) {
	src := release(t, "0.2.1", []byte("x"), goodSums([]byte("x")))
	installed := "0.2.0"
	app := newAppFn(t, src, func() string { return installed }, &fakeBinary{}, &fakeRestarter{})
	if info := app.Status(context.Background()); !info.Available {
		t.Fatalf("0.2.1 over 0.2.0 not available: %+v", info)
	}
	installed = "0.2.1"
	info := app.Status(context.Background())
	if info.Available {
		t.Fatalf("0.2.1 over a now-0.2.1 install still available: %+v", info)
	}
	if info.Current != "0.2.1" {
		t.Fatalf("current = %q, want the reread 0.2.1", info.Current)
	}
}

func TestNewerReleaseIsAvailable(t *testing.T) {
	src := release(t, "0.1.0", []byte("x"), goodSums([]byte("x")))
	app := newApp(t, src, "0.0.0", &fakeBinary{}, &fakeRestarter{})
	info := app.Status(context.Background())
	if !info.Enabled || !info.Available || !info.Installable {
		t.Fatalf("0.1.0 over 0.0.0 not available and installable: %+v", info)
	}
	if info.Latest != "0.1.0" || info.URL != "https://gh.test/releases/0.1.0" || info.Notes != relNotes {
		t.Fatalf("release fields lost: %+v", info)
	}
	if info.InstallCommand != "curl -fsSL install.sh | bash" {
		t.Fatalf("install command = %q", info.InstallCommand)
	}
}

func TestSameOrOlderReleaseIsNotAvailable(t *testing.T) {
	for _, tc := range []struct{ current, latest string }{
		{"0.1.0", "0.1.0"},
		{"0.10.0", "0.9.9"},
	} {
		src := release(t, tc.latest, []byte("x"), goodSums([]byte("x")))
		info := newApp(t, src, tc.current, &fakeBinary{}, &fakeRestarter{}).Status(context.Background())
		if info.Available {
			t.Fatalf("%s running, %s latest: available=true", tc.current, tc.latest)
		}
		if info.Latest != tc.latest {
			t.Fatalf("latest = %q, want %q", info.Latest, tc.latest)
		}
	}
}

func TestStatusCachesWithinTTL(t *testing.T) {
	src := release(t, "0.1.0", []byte("x"), goodSums([]byte("x")))
	c := &clock{t: time.Unix(1000, 0)}
	app := newApp(t, src, "0.0.0", &fakeBinary{}, &fakeRestarter{})
	app.now = c.now
	app.Status(context.Background())
	c.t = c.t.Add(ttl - time.Minute)
	app.Status(context.Background())
	if n := src.count(); n != 1 {
		t.Fatalf("lookups inside TTL = %d, want 1", n)
	}
	c.t = c.t.Add(2 * time.Minute)
	app.Status(context.Background())
	if n := src.count(); n != 2 {
		t.Fatalf("lookups after TTL = %d, want 2", n)
	}
}

func TestCheckBypassesCache(t *testing.T) {
	src := release(t, "0.1.0", []byte("x"), goodSums([]byte("x")))
	c := &clock{t: time.Unix(1000, 0)}
	app := newApp(t, src, "0.0.0", &fakeBinary{}, &fakeRestarter{})
	app.now = c.now
	app.Status(context.Background())
	app.Check(context.Background())
	if n := src.count(); n != 2 {
		t.Fatalf("Check inside TTL made %d lookups total, want 2", n)
	}
}

func TestFailureKeepsLastReleaseAndClearsOnRecovery(t *testing.T) {
	src := release(t, "0.1.0", []byte("x"), goodSums([]byte("x")))
	c := &clock{t: time.Unix(1000, 0)}
	app := newApp(t, src, "0.0.0", &fakeBinary{}, &fakeRestarter{})
	app.now = c.now
	app.Status(context.Background())

	src.mu.Lock()
	src.relErr = errors.New("release check: GitHub answered 503")
	src.mu.Unlock()
	c.t = c.t.Add(2 * ttl)
	info := app.Status(context.Background())
	if info.Error == "" || info.Latest != "0.1.0" || !info.Available {
		t.Fatalf("failed refresh lost the known update: %+v", info)
	}

	src.mu.Lock()
	src.relErr = nil
	src.mu.Unlock()
	c.t = c.t.Add(2 * ttl)
	if info := app.Status(context.Background()); info.Error != "" {
		t.Fatalf("error survived a successful lookup: %q", info.Error)
	}
}

func TestFailedLookupWaitsForTTLBeforeRetrying(t *testing.T) {
	src := &fakeSource{relErr: errors.New("offline")}
	app := newApp(t, src, "0.0.0", &fakeBinary{}, &fakeRestarter{})
	app.Status(context.Background())
	app.Status(context.Background())
	if n := src.count(); n != 1 {
		t.Fatalf("retried inside TTL after a failure: %d lookups", n)
	}
}

func TestConcurrentStatusSharesOneLookup(t *testing.T) {
	src := release(t, "0.1.0", []byte("x"), goodSums([]byte("x")))
	app := newApp(t, src, "0.0.0", &fakeBinary{}, &fakeRestarter{})
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			app.Status(context.Background())
		})
	}
	wg.Wait()
	if n := src.count(); n != 1 {
		t.Fatalf("20 concurrent polls made %d lookups, want 1", n)
	}
}

func TestLookupSurvivesCallerCancel(t *testing.T) {
	src := release(t, "0.1.0", []byte("x"), goodSums([]byte("x")))
	app := newApp(t, src, "0.0.0", &fakeBinary{}, &fakeRestarter{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	info := app.Status(ctx)
	if src.sawCancel {
		t.Fatal("a canceled caller canceled the shared lookup")
	}
	if !info.Available {
		t.Fatalf("lookup result lost: %+v", info)
	}
}

// --- install ----------------------------------------------------------------

func TestInstallCommitsVerifiedBinaryAndRestartsService(t *testing.T) {
	payload := []byte("new-nusashell-binary")
	src := release(t, "0.1.0", payload, goodSums(payload))
	bin := &fakeBinary{}
	rst := &fakeRestarter{mode: "service"}
	app := newApp(t, src, "0.0.0", bin, rst)
	app.Status(context.Background())

	if _, err := app.Install(); err != nil {
		t.Fatalf("Install: %v", err)
	}
	final := waitDone(t, app)
	if final.State != StateSucceeded {
		t.Fatalf("final = %+v, want succeeded", final)
	}
	if !bytes.Equal(bin.installed, payload) {
		t.Fatalf("installed %q, want the verified payload", bin.installed)
	}
	if got := rst.restarted(); len(got) != 1 || got[0] != "service" {
		t.Fatalf("restart calls = %v, want [service]", got)
	}
	if final.Restart != "service" || final.Version != "0.1.0" {
		t.Fatalf("progress lost restart mode or version: %+v", final)
	}
	if final.BytesTotal != int64(len(payload)) || final.BytesDone != int64(len(payload)) {
		t.Fatalf("bytes = %d/%d, want %d/%d", final.BytesDone, final.BytesTotal, len(payload), len(payload))
	}
}

func TestInstallRejectsChecksumMismatchWithoutTouchingBinary(t *testing.T) {
	payload := []byte("tampered")
	wrong := goodSums([]byte("expected"))
	src := release(t, "0.1.0", payload, wrong)
	bin := &fakeBinary{installed: []byte("running")}
	rst := &fakeRestarter{mode: "service"}
	app := newApp(t, src, "0.0.0", bin, rst)
	app.Status(context.Background())

	app.Install()
	final := waitDone(t, app)
	if final.State != StateFailed || final.Phase != PhaseVerify {
		t.Fatalf("final = %+v, want failed in verify", final)
	}
	if bytes.Equal(bin.installed, payload) || string(bin.installed) != "running" {
		t.Fatalf("installed binary replaced on a bad checksum: %q", bin.installed)
	}
	if len(bin.stagings) != 1 || bin.stagings[0].committed || !bin.stagings[0].discarded {
		t.Fatalf("staging not discarded: %+v", bin.stagings)
	}
	if len(rst.restarted()) != 0 {
		t.Fatalf("restarted after a failed verify: %v", rst.restarted())
	}
}

func TestInstallDownloadFailureKeepsBinary(t *testing.T) {
	payload := []byte("new")
	src := release(t, "0.1.0", payload, goodSums(payload))
	src.fetchErr[binURL] = errors.New("connection reset by peer")
	bin := &fakeBinary{installed: []byte("running")}
	app := newApp(t, src, "0.0.0", bin, &fakeRestarter{})
	app.Status(context.Background())

	app.Install()
	final := waitDone(t, app)
	if final.State != StateFailed || final.Phase != PhaseDownload {
		t.Fatalf("final = %+v, want failed in download", final)
	}
	if string(bin.installed) != "running" || !bin.stagings[0].discarded {
		t.Fatalf("download failure touched the installed binary: %q", bin.installed)
	}
}

func TestRestartFailureReportsInstalledVersion(t *testing.T) {
	payload := []byte("new")
	src := release(t, "0.1.0", payload, goodSums(payload))
	bin := &fakeBinary{}
	rst := &fakeRestarter{mode: "service", err: errors.New("systemd bus is down")}
	app := newApp(t, src, "0.0.0", bin, rst)
	app.Status(context.Background())

	app.Install()
	final := waitDone(t, app)
	if final.State != StateFailed || final.Phase != PhaseRestart {
		t.Fatalf("final = %+v, want failed in restart", final)
	}
	if !bytes.Equal(bin.installed, payload) {
		t.Fatal("the new binary was not kept after a restart failure")
	}
	if want := "installed 0.1.0, but restarting failed"; !strings.Contains(final.Error, want) {
		t.Fatalf("error = %q, want it to say %q", final.Error, want)
	}
}

func TestProcessModeRestartsByReplacement(t *testing.T) {
	payload := []byte("new")
	src := release(t, "0.1.0", payload, goodSums(payload))
	rst := &fakeRestarter{mode: "process"}
	app := newApp(t, src, "0.0.0", &fakeBinary{}, rst)
	app.Status(context.Background())

	app.Install()
	final := waitDone(t, app)
	if final.State != StateSucceeded || final.Restart != "process" {
		t.Fatalf("final = %+v", final)
	}
	if got := rst.restarted(); len(got) != 1 || got[0] != "process" {
		t.Fatalf("restart calls = %v, want [process]", got)
	}
}

func TestInstallIsSingleFlight(t *testing.T) {
	payload := []byte("new")
	src := release(t, "0.1.0", payload, goodSums(payload))
	src.gate = make(chan struct{})
	app := newApp(t, src, "0.0.0", &fakeBinary{}, &fakeRestarter{mode: "service"})
	app.Status(context.Background())

	if _, err := app.Install(); err != nil {
		t.Fatalf("first Install: %v", err)
	}
	if _, err := app.Install(); err != ErrBusy {
		t.Fatalf("second Install error = %v, want ErrBusy", err)
	}
	close(src.gate)
	if final := waitDone(t, app); final.State != StateSucceeded {
		t.Fatalf("final = %+v", final)
	}
}

func TestInstallNeedsKnownNewerRelease(t *testing.T) {
	payload := []byte("new")
	src := release(t, "0.1.0", payload, goodSums(payload))

	fresh := newApp(t, src, "0.0.0", &fakeBinary{}, &fakeRestarter{})
	if _, err := fresh.Install(); err != ErrNoRelease {
		t.Fatalf("Install before any check = %v, want ErrNoRelease", err)
	}

	same := newApp(t, release(t, "0.0.0", payload, goodSums(payload)), "0.0.0", &fakeBinary{}, &fakeRestarter{})
	same.Status(context.Background())
	if _, err := same.Install(); err != ErrNoUpdate {
		t.Fatalf("Install when current = %v, want ErrNoUpdate", err)
	}
}

func TestDevBuildCannotInstall(t *testing.T) {
	payload := []byte("new")
	app := newApp(t, release(t, "0.1.0", payload, goodSums(payload)), "dev", &fakeBinary{}, &fakeRestarter{})
	if _, err := app.Install(); err != ErrDisabled {
		t.Fatalf("Install on a dev build = %v, want ErrDisabled", err)
	}
}

func TestPlatformWithoutBinaryAssetCannotInstall(t *testing.T) {
	payload := []byte("new")
	src := release(t, "0.1.0", payload, goodSums(payload))
	app := New(Deps{Source: src, Binary: &fakeBinary{}, Restarter: &fakeRestarter{}, Lifetime: context.Background()},
		func() string { return "0.0.0" }, "install", ttl)
	info := app.Status(context.Background())
	if !info.Enabled || info.Installable || !info.Available {
		t.Fatalf("platform without a binary asset: %+v", info)
	}
	if _, err := app.Install(); err != ErrDisabled {
		t.Fatalf("Install = %v, want ErrDisabled", err)
	}
}

// The Desktop install stages the NSIS installer beside Core's binary and
// hands it to an "installer" restarter: the installer — not this process —
// puts the release in place, so the job reports that restart path.
func TestDesktopInstallCommitsInstallerAndReportsInstallerRestart(t *testing.T) {
	payload := []byte("nsis-setup-bytes")
	src := desktopRelease(t, "0.2.0", payload)
	bin := &fakeBinary{}
	rst := &fakeRestarter{mode: "installer"}
	app := newAppFn(t, src, func() string { return "0.1.0" }, bin, rst)
	app.deps.BinaryAsset = func(v string) string { return "NusaShell-Desktop-" + v + "-win-x64.exe" }
	app.Status(context.Background())

	if _, err := app.Install(); err != nil {
		t.Fatalf("Install: %v", err)
	}
	final := waitDone(t, app)
	if final.State != StateSucceeded {
		t.Fatalf("final = %+v, want succeeded", final)
	}
	if final.Restart != "installer" {
		t.Fatalf("restart = %q, want installer", final.Restart)
	}
	if len(bin.stagings) != 1 || !bin.stagings[0].committed {
		t.Fatalf("staged installer not committed: %+v", bin.stagings)
	}
	if !bytes.Equal(bin.installed, payload) {
		t.Fatalf("installed %q, want the installer payload", bin.installed)
	}
	if got := rst.restarted(); len(got) != 1 || got[0] != "installer" {
		t.Fatalf("restart calls = %v, want [installer]", got)
	}
}

func TestProgressIsIdleBeforeAnyInstall(t *testing.T) {
	app := newApp(t, &fakeSource{}, "0.0.0", &fakeBinary{}, &fakeRestarter{})
	if p := app.Progress(); p.State != StateIdle {
		t.Fatalf("progress before any install = %+v", p)
	}
}

// A succeeded install means the new binary is on disk and the restart is
// queued, not that the running process already reports the new version.
// Starting a second install in that window downloads and replaces the
// binary again while the first restart is still pending.
func TestInstallAfterSucceededWaitsForRestart(t *testing.T) {
	payload := []byte("new")
	src := release(t, "0.1.0", payload, goodSums(payload))
	app := newApp(t, src, "0.0.0", &fakeBinary{}, &fakeRestarter{mode: "service"})
	app.Status(context.Background())
	if _, err := app.Install(); err != nil {
		t.Fatal(err)
	}
	if final := waitDone(t, app); final.State != StateSucceeded {
		t.Fatalf("first install final = %+v", final)
	}
	if _, err := app.Install(); err == nil {
		t.Fatal("second Install after success was accepted while the restart was still pending")
	}
}

func TestWatchNotifiesOncePerVersion(t *testing.T) {
	src := release(t, "0.2.0", []byte("x"), goodSums([]byte("x")))
	app := newApp(t, src, "0.1.0", &fakeBinary{}, &fakeRestarter{mode: "process"})
	app.ttl = 10 * time.Millisecond // fast loop for the test
	got := make(chan Info, 8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); app.Watch(ctx, func(i Info) { got <- i }) }()

	select {
	case i := <-got:
		if i.Latest != "0.2.0" {
			t.Fatalf("notified %+v", i)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watch did not notify")
	}
	// The same version is not announced again.
	select {
	case i := <-got:
		t.Fatalf("the same release must not repeat: %+v", i)
	case <-time.After(60 * time.Millisecond):
	}
	// A newer release is announced once too.
	src.mu.Lock()
	src.rel = release(t, "0.3.0", []byte("y"), goodSums([]byte("y"))).rel
	src.mu.Unlock()
	select {
	case i := <-got:
		if i.Latest != "0.3.0" {
			t.Fatalf("notified %+v", i)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watch did not notify the newer release")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watch did not return on cancel")
	}
}

func TestWatchSilentWhenNothingIsNew(t *testing.T) {
	src := release(t, "0.1.0", []byte("x"), goodSums([]byte("x"))) // same as current
	app := newApp(t, src, "0.1.0", &fakeBinary{}, &fakeRestarter{})
	app.ttl = 10 * time.Millisecond
	got := make(chan Info, 4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); app.Watch(ctx, func(i Info) { got <- i }) }()
	select {
	case i := <-got:
		t.Fatalf("no newer release must stay silent: %+v", i)
	case <-time.After(60 * time.Millisecond):
	}
	cancel()
	<-done
}

func TestWatchDoesNothingWhenCheckingIsOff(t *testing.T) {
	src := release(t, "0.2.0", []byte("x"), goodSums([]byte("x")))
	app := newApp(t, src, "dev", &fakeBinary{}, &fakeRestarter{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.Watch(context.Background(), func(Info) { t.Error("dev builds never notify") })
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watch must return at once on a dev build")
	}
	if n := src.count(); n != 0 {
		t.Fatalf("a dev build asked the source %d times", n)
	}
}

// orderingRestarter records the restart against the same timeline the
// shutdown hook writes to.
type orderingRestarter struct {
	mode  string
	order *[]string
	err   error
}

func (r orderingRestarter) Mode() string { return r.mode }

func (r orderingRestarter) Restart(mode string) error {
	*r.order = append(*r.order, "restart:"+mode)
	return r.err
}

// A process-mode restart replaces the running image: the shutdown must have
// run before it, or the replacement starts over work the old process killed
// on its way out.
func TestProcessModeShutsDownBeforeTheRestart(t *testing.T) {
	payload := []byte("new")
	src := release(t, "0.1.0", payload, goodSums(payload))
	var order []string
	rst := orderingRestarter{mode: "process", order: &order}
	app := newApp(t, src, "0.0.0", &fakeBinary{}, &fakeRestarter{})
	app.deps.Restarter = rst
	app.deps.BeforeRestart = func(context.Context) error {
		order = append(order, "barrier")
		return nil
	}
	app.Status(context.Background())
	app.Install()
	if final := waitDone(t, app); final.State != StateSucceeded {
		t.Fatalf("final = %+v", final)
	}
	if len(order) != 2 || order[0] != "barrier" || order[1] != "restart:process" {
		t.Fatalf("order = %v, want the barrier before the replacement", order)
	}
}

// A service-mode restart is the manager's stop: it signals this process, which
// runs the same barrier on the signal path. Shutting down here would race it.
func TestServiceModeLeavesTheShutdownToTheSignalPath(t *testing.T) {
	payload := []byte("new")
	src := release(t, "0.1.0", payload, goodSums(payload))
	var order []string
	rst := orderingRestarter{mode: "service", order: &order}
	app := newApp(t, src, "0.0.0", &fakeBinary{}, &fakeRestarter{})
	app.deps.Restarter = rst
	app.deps.BeforeRestart = func(context.Context) error {
		order = append(order, "barrier")
		return nil
	}
	app.Status(context.Background())
	app.Install()
	if final := waitDone(t, app); final.State != StateSucceeded {
		t.Fatalf("final = %+v", final)
	}
	if len(order) != 1 || order[0] != "restart:service" {
		t.Fatalf("order = %v, want only the manager restart", order)
	}
}

// A shutdown that cannot finish stops the restart: replacing the image would
// leave the record to a process that already gave up on it.
func TestFailedShutdownStopsTheProcessRestart(t *testing.T) {
	payload := []byte("new")
	src := release(t, "0.1.0", payload, goodSums(payload))
	var order []string
	rst := orderingRestarter{mode: "process", order: &order}
	app := newApp(t, src, "0.0.0", &fakeBinary{}, &fakeRestarter{})
	app.deps.Restarter = rst
	app.deps.BeforeRestart = func(context.Context) error {
		order = append(order, "barrier")
		return errors.New("sockets would not close")
	}
	app.Status(context.Background())
	app.Install()
	final := waitDone(t, app)
	if final.State != StateFailed || final.Phase != PhaseRestart {
		t.Fatalf("final = %+v, want a failed restart", final)
	}
	if len(order) != 1 || order[0] != "barrier" {
		t.Fatalf("order = %v, want the barrier only", order)
	}
}

// A process that is not the installed binary must not install: it would
// overwrite the real installation and restart its service. The refusal names
// both paths, and nothing is downloaded or restarted.
func TestInstallRefusesFromABinaryThatIsNotTheInstall(t *testing.T) {
	payload := []byte("new")
	src := release(t, "0.1.0", payload, goodSums(payload))
	bin := &fakeBinary{}
	rst := &fakeRestarter{mode: "process"}
	app := newApp(t, src, "0.0.0", bin, rst)
	app.deps.InstallBlocked = "this server runs from /tmp/qa/nusashell, not from the installed binary /home/u/.local/bin/nusashell"
	app.Status(context.Background())

	if info := app.Status(context.Background()); info.Installable {
		t.Fatalf("installable = true, want false when this process is not the install: %+v", info)
	}
	prog, err := app.Install()
	if err == nil {
		t.Fatal("install from a non-installed binary must be refused")
	}
	if !errors.Is(err, ErrDisabled) || !strings.Contains(err.Error(), "/tmp/qa/nusashell") || !strings.Contains(err.Error(), "/home/u/.local/bin/nusashell") {
		t.Fatalf("refusal = %v, want ErrDisabled naming both paths", err)
	}
	if prog.State == StateRunning {
		t.Fatalf("progress = %+v, want no install started", prog)
	}
	bin.mu.Lock()
	staged := len(bin.stagings)
	installed := bin.installed
	bin.mu.Unlock()
	if staged != 0 || installed != nil || len(rst.restarted()) != 0 {
		t.Fatalf("a refused install staged %d, installed %v, restarted %v", staged, installed, rst.restarted())
	}
}

// --- companion executable --------------------------------------------------

const (
	compName = "nusashellw-windows-amd64.exe"
	compURL  = "https://dl.test/comp"
)

// releaseWithCompanion scripts a release carrying both the binary and the
// companion asset, with one combined checksum listing.
func releaseWithCompanion(t *testing.T, v string, payload, compPayload []byte, sums string) *fakeSource {
	t.Helper()
	bin, err := valueobject.NewAsset(binName, binURL, int64(len(payload)))
	if err != nil {
		t.Fatal(err)
	}
	comp, err := valueobject.NewAsset(compName, compURL, int64(len(compPayload)))
	if err != nil {
		t.Fatal(err)
	}
	sumAsset, err := valueobject.NewAsset("SHA256SUMS", sumsURL, int64(len(sums)))
	if err != nil {
		t.Fatal(err)
	}
	rel, err := valueobject.NewRelease(version(t, v), "https://gh.test/releases/"+v, relNotes,
		time.Date(2026, 10, 28, 0, 0, 0, 0, time.UTC), []valueobject.Asset{bin, comp, sumAsset})
	if err != nil {
		t.Fatal(err)
	}
	return &fakeSource{
		rel:      rel,
		files:    map[string][]byte{binURL: payload, compURL: compPayload, sumsURL: []byte(sums)},
		fetchErr: map[string]error{},
	}
}

func goodSumsBoth(payload, compPayload []byte) string {
	sum := sha256.Sum256(payload)
	csum := sha256.Sum256(compPayload)
	return hex.EncodeToString(sum[:]) + "  " + binName + "\n" +
		hex.EncodeToString(csum[:]) + "  " + compName + "\n"
}

func newCompanionApp(t *testing.T, src *fakeSource, bin, comp *fakeBinary, rst *fakeRestarter) *App {
	t.Helper()
	app := New(Deps{
		Source:         src,
		Binary:         bin,
		Restarter:      rst,
		BinaryAsset:    func(string) string { return binName },
		ChecksumsAsset: "SHA256SUMS",
		Companion:      &Companion{Asset: compName, Binary: comp},
		Lifetime:       context.Background(),
	}, func() string { return "0.0.0" }, "curl -fsSL install.sh | bash", ttl)
	app.restartLead = 0
	return app
}

func TestInstallCommitsCompanionBeforeBinary(t *testing.T) {
	payload := []byte("new-nusashell-binary")
	compPayload := []byte("new-launcher")
	src := releaseWithCompanion(t, "0.1.0", payload, compPayload, goodSumsBoth(payload, compPayload))
	var order []string
	bin := &fakeBinary{name: "binary", order: &order}
	comp := &fakeBinary{name: "companion", order: &order}
	rst := &fakeRestarter{mode: "service"}
	app := newCompanionApp(t, src, bin, comp, rst)
	app.Status(context.Background())

	if _, err := app.Install(); err != nil {
		t.Fatalf("Install: %v", err)
	}
	final := waitDone(t, app)
	if final.State != StateSucceeded {
		t.Fatalf("final = %+v, want succeeded", final)
	}
	if !bytes.Equal(bin.installed, payload) {
		t.Fatalf("binary installed %q, want payload", bin.installed)
	}
	if !bytes.Equal(comp.installed, compPayload) {
		t.Fatalf("companion installed %q, want companion payload", comp.installed)
	}
	if !comp.stagings[0].committed || !bin.stagings[0].committed {
		t.Fatal("both stagings should be committed")
	}
	if len(order) != 2 || order[0] != "companion" || order[1] != "binary" {
		t.Fatalf("commit order = %v, want [companion binary]", order)
	}
	if final.BytesTotal != int64(len(payload)+len(compPayload)) {
		t.Fatalf("total = %d, want both sizes", final.BytesTotal)
	}
}

func TestInstallCompanionAssetMissing(t *testing.T) {
	payload := []byte("new-nusashell-binary")
	src := release(t, "0.1.0", payload, goodSums(payload)) // no companion asset in this release
	bin := &fakeBinary{installed: []byte("running")}
	comp := &fakeBinary{}
	rst := &fakeRestarter{mode: "service"}
	app := newCompanionApp(t, src, bin, comp, rst)
	app.Status(context.Background())

	app.Install()
	final := waitDone(t, app)
	if final.State != StateFailed || final.Phase != PhaseDownload {
		t.Fatalf("final = %+v, want failed in download", final)
	}
	if len(bin.stagings) != 0 || len(comp.stagings) != 0 {
		t.Fatalf("no staging should have opened: bin %d comp %d", len(bin.stagings), len(comp.stagings))
	}
	if string(bin.installed) != "running" {
		t.Fatalf("binary touched: %q", bin.installed)
	}
}

func TestInstallCompanionChecksumMismatch(t *testing.T) {
	payload := []byte("new-nusashell-binary")
	compPayload := []byte("tampered-launcher")
	sums := goodSumsBoth(payload, []byte("expected-launcher"))
	src := releaseWithCompanion(t, "0.1.0", payload, compPayload, sums)
	bin := &fakeBinary{installed: []byte("running")}
	comp := &fakeBinary{installed: []byte("running-launcher")}
	rst := &fakeRestarter{mode: "service"}
	app := newCompanionApp(t, src, bin, comp, rst)
	app.Status(context.Background())

	app.Install()
	final := waitDone(t, app)
	if final.State != StateFailed || final.Phase != PhaseVerify {
		t.Fatalf("final = %+v, want failed in verify", final)
	}
	if string(bin.installed) != "running" || string(comp.installed) != "running-launcher" {
		t.Fatal("a bad companion checksum must commit nothing")
	}
	for _, s := range append(append([]*fakeStaging{}, bin.stagings...), comp.stagings...) {
		if s.committed || !s.discarded {
			t.Fatal("every staging must be discarded, none committed")
		}
	}
}
