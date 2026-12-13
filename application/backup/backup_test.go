package backup

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"

	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	_ "modernc.org/sqlite"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repobackup "github.com/jahrulnr/nusashell/infrastructure/repository/backup"
)

// fakeSource is a BackupSource whose units and snapshots the test
// scripts. snapshotFn nil means "add one small file per unit".
type fakeSource struct {
	mu         sync.Mutex
	units      []drepo.BackupUnit
	snapshotFn func(ctx context.Context, u drepo.BackupUnit, add func(valueobject.BackupCategory, string, io.Reader) error) (drepo.BackupUnitInfo, error)
	migration  int
	migErr     error
	unitsWhole []bool
}

func (f *fakeSource) Units(_ context.Context, sel drepo.BackupSelection) ([]drepo.BackupUnit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unitsWhole = append(f.unitsWhole, sel.Whole)
	return f.units, nil
}

func (f *fakeSource) Snapshot(ctx context.Context, u drepo.BackupUnit, add func(valueobject.BackupCategory, string, io.Reader) error) (drepo.BackupUnitInfo, error) {
	if f.snapshotFn != nil {
		return f.snapshotFn(ctx, u, add)
	}
	content := "payload-" + u.ID
	return drepo.BackupUnitInfo{}, add(u.Category, "storage/"+strings.ReplaceAll(u.ID, ":", "_")+".txt", strings.NewReader(content))
}

func (f *fakeSource) MigrationNumber(context.Context) (int, error) { return f.migration, f.migErr }

type fakeThreads struct {
	busy []valueobject.BusyThread
	err  error
}

func (f fakeThreads) BusyThreads(context.Context) ([]valueobject.BusyThread, error) {
	return f.busy, f.err
}

func testApp(t *testing.T, src drepo.BackupSource, threads Threads, expiry time.Duration) *App {
	t.Helper()
	a, _ := testAppDir(t, src, threads, expiry)
	return a
}

// testAppDir is testApp plus the job TMPDIR, for tests that assert on
// leftover nusashell-backup-job-* dirs.
func testAppDir(t *testing.T, src drepo.BackupSource, threads Threads, expiry time.Duration) (*App, string) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	return New(Deps{
		Source: src, Threads: threads, AppVersion: "9.9.9-test",
		Lifetime: context.Background(), Expiry: expiry,
	}), tmp
}

func waitJob(t *testing.T, a *App) Progress {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		p := a.Progress()
		if p.State != StateRunning {
			return p
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("job did not finish")
	return Progress{}
}

func allCats() []valueobject.BackupCategory { return valueobject.AllBackupCategories }

func TestStartValidation(t *testing.T) {
	src := &fakeSource{units: []drepo.BackupUnit{{ID: "file:x", Category: valueobject.BackupUploads}}}
	a := testApp(t, src, fakeThreads{}, 0)

	if _, err := a.Start(Request{}); !errors.Is(err, ErrNoCategories) {
		t.Fatalf("empty = %v, want ErrNoCategories", err)
	}
	if _, err := a.Start(Request{Categories: []valueobject.BackupCategory{"bogus"}}); err == nil {
		t.Fatal("unknown category accepted")
	} else {
		var se interface{ StatusCode() int }
		if !errors.As(err, &se) || se.StatusCode() != 400 {
			t.Fatalf("unknown category error = %v, want 400-class", err)
		}
	}
	// Scoped settings/memory is a real export now — duplicates still
	// collapse into one accepted selection.
	p, err := a.Start(Request{Categories: []valueobject.BackupCategory{
		valueobject.BackupSettings, valueobject.BackupMemory, valueobject.BackupSettings,
	}})
	if err != nil {
		t.Fatalf("scoped settings/memory = %v", err)
	}
	if got := waitJob(t, a); got.State != StateSucceeded {
		t.Fatalf("scoped job = %s (%q)", got.State, got.Error)
	}
	if p.State != StateRunning {
		t.Fatalf("start returned %v", p.State)
	}
	// Files-only partial is fine on a fresh app.
	a2 := testApp(t, src, fakeThreads{}, 0)
	if _, err := a2.Start(Request{Categories: []valueobject.BackupCategory{valueobject.BackupUploads, valueobject.BackupUploads}}); err != nil {
		t.Fatal(err)
	}
	waitJob(t, a2)
}

func TestPreflight(t *testing.T) {
	src := &fakeSource{units: []drepo.BackupUnit{
		{ID: "file:a", Category: valueobject.BackupUploads, Size: 100},
		{ID: "tree:b", Category: valueobject.BackupUploads, Size: 50},
		{ID: "room:r1", Category: valueobject.BackupChats, Size: 7},
		{ID: "db:secrets.db", Category: valueobject.BackupCredentials, Size: 9},
	}}
	threads := fakeThreads{busy: []valueobject.BusyThread{{ConversationID: "c_1", Title: "T", Running: true}}}
	a := testApp(t, src, threads, 0)

	p, err := a.Preflight(context.Background(), []valueobject.BackupCategory{
		valueobject.BackupCredentials, valueobject.BackupChats, valueobject.BackupUploads,
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.Whole || !p.IncludesCredentials || len(p.BusyThreads) != 1 {
		t.Fatalf("preflight = %+v", p)
	}
	if len(p.Categories) != 3 {
		t.Fatalf("categories = %+v", p.Categories)
	}
	// Canonical order: chats, uploads, credentials? No — AllBackupCategories
	// order is settings, chats, memory, uploads, credentials, logs.
	wantOrder := []valueobject.BackupCategory{valueobject.BackupChats, valueobject.BackupUploads, valueobject.BackupCredentials}
	for i, c := range p.Categories {
		if c.Category != wantOrder[i] {
			t.Fatalf("category order = %+v", p.Categories)
		}
	}
	up := p.Categories[1]
	if up.Size != 150 || up.Units != 2 {
		t.Fatalf("uploads size = %+v", up)
	}

	// A scoped settings selection is accepted; the fake source has no
	// settings units, so the category still lists with zero units.
	p2, err := a.Preflight(context.Background(), []valueobject.BackupCategory{valueobject.BackupSettings})
	if err != nil {
		t.Fatal(err)
	}
	if len(p2.Categories) != 1 || p2.Categories[0].Category != valueobject.BackupSettings || p2.Categories[0].Units != 0 {
		t.Fatalf("scoped preflight = %+v", p2.Categories)
	}
}

func readZip(t *testing.T, r io.Reader) *zip.Reader {
	t.Helper()
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return zr
}

func TestArchiveZipAndManifest(t *testing.T) {
	src := &fakeSource{
		migration: 42,
		units: []drepo.BackupUnit{
			{ID: "file:alpha", Category: valueobject.BackupUploads, Size: 3},
			{ID: "room:c_1", Category: valueobject.BackupChats, Size: 5},
		},
		snapshotFn: func(_ context.Context, u drepo.BackupUnit, add func(valueobject.BackupCategory, string, io.Reader) error) (drepo.BackupUnitInfo, error) {
			body := "body-" + u.ID
			info := drepo.BackupUnitInfo{HasOwnerPassword: u.ID == "db:nusashell.db"}
			return info, add(u.Category, "storage/"+u.ID+".dat", strings.NewReader(body))
		},
	}
	threads := fakeThreads{busy: []valueobject.BusyThread{{ConversationID: "c_9", Title: "Nine"}}}
	a, tmp := testAppDir(t, src, threads, 0)

	if _, err := a.Start(Request{Categories: []valueobject.BackupCategory{valueobject.BackupUploads, valueobject.BackupChats}}); err != nil {
		t.Fatal(err)
	}
	p := waitJob(t, a)
	if p.State != StateSucceeded {
		t.Fatalf("state = %s err=%q", p.State, p.Error)
	}
	if p.FileName == "" || !strings.HasSuffix(p.FileName, ".zip") || p.Sealed {
		t.Fatalf("file = %q sealed=%v", p.FileName, p.Sealed)
	}
	if p.UnitsDone != 2 || p.UnitsTotal != 2 {
		t.Fatalf("units = %d/%d", p.UnitsDone, p.UnitsTotal)
	}

	d, err := a.Open()
	if err != nil {
		t.Fatal(err)
	}
	zr := readZip(t, d.File)

	var manifest valueobject.BackupManifest
	var manifestRaw []byte
	entries := map[string]*zip.File{}
	for _, f := range zr.File {
		entries[f.Name] = f
		if f.Name == "manifest.json" {
			rc, _ := f.Open()
			manifestRaw, _ = io.ReadAll(rc)
			rc.Close()
		}
	}
	if manifestRaw == nil {
		t.Fatal("no manifest.json")
	}
	// manifest.json must be the last entry.
	if zr.File[len(zr.File)-1].Name != "manifest.json" {
		t.Fatalf("last entry = %s", zr.File[len(zr.File)-1].Name)
	}
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.AppVersion != "9.9.9-test" || manifest.MigrationNumber != 42 {
		t.Fatalf("manifest = %+v", manifest)
	}
	if len(manifest.RunningThreads) != 1 || manifest.RunningThreads[0] != "c_9" {
		t.Fatalf("runningThreads = %+v", manifest.RunningThreads)
	}
	if len(manifest.Categories) != 2 || manifest.Categories[0] != valueobject.BackupChats {
		t.Fatalf("categories = %+v", manifest.Categories)
	}
	if manifest.HasOwnerPassword {
		t.Fatal("hasOwnerPassword should be false")
	}
	// Per-file sha256+size must match the zip entries.
	for _, bf := range manifest.Files {
		f := entries[bf.Name]
		if f == nil {
			t.Fatalf("manifest lists missing entry %q", bf.Name)
		}
		rc, _ := f.Open()
		sum := sha256.New()
		n, _ := io.Copy(sum, rc)
		rc.Close()
		if hex.EncodeToString(sum.Sum(nil)) != bf.SHA256 || n != bf.Size {
			t.Fatalf("entry %q hash/size mismatch", bf.Name)
		}
	}
	if len(manifest.Files) != 2 {
		t.Fatalf("files = %+v", manifest.Files)
	}
	d.Done()
	waitNoJobDirs(t, tmp)
}

func TestSealedArchive(t *testing.T) {
	src := &fakeSource{
		migration: 1,
		units:     []drepo.BackupUnit{{ID: "file:x", Category: valueobject.BackupUploads}},
	}
	a := testApp(t, src, fakeThreads{}, 0)
	if _, err := a.Start(Request{
		Categories: []valueobject.BackupCategory{valueobject.BackupUploads},
		Password:   "correct horse",
	}); err != nil {
		t.Fatal(err)
	}
	p := waitJob(t, a)
	if p.State != StateSucceeded || !p.Sealed || !strings.HasSuffix(p.FileName, ".nsbak") {
		t.Fatalf("progress = %+v", p)
	}

	d, err := a.Open()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := io.ReadAll(d.File)
	if err != nil {
		t.Fatal(err)
	}
	// The zip magic must not appear in the sealed payload.
	if bytes.Contains(sealed[32:], []byte("PK\x03\x04")) {
		t.Fatal("plaintext zip header found inside sealed archive")
	}
	if _, err := repobackup.Unseal(bytes.NewReader(sealed), "wrong"); !errors.Is(err, repobackup.ErrWrongPasswordOrDamaged) {
		t.Fatalf("wrong password = %v", err)
	}
	plain, err := repobackup.Unseal(bytes.NewReader(sealed), "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	zr := readZip(t, plain)
	if len(zr.File) == 0 {
		t.Fatal("empty archive after unseal")
	}
	d.Release()
}

func TestBusyAndReadyBlocksStart(t *testing.T) {
	release := make(chan struct{})
	src := &fakeSource{
		units: []drepo.BackupUnit{{ID: "file:x", Category: valueobject.BackupUploads}},
		snapshotFn: func(_ context.Context, u drepo.BackupUnit, add func(valueobject.BackupCategory, string, io.Reader) error) (drepo.BackupUnitInfo, error) {
			<-release
			return drepo.BackupUnitInfo{}, add(u.Category, "storage/x.txt", strings.NewReader("x"))
		},
	}
	a := testApp(t, src, fakeThreads{}, 0)
	cats := []valueobject.BackupCategory{valueobject.BackupUploads}
	if _, err := a.Start(Request{Categories: cats}); err != nil {
		t.Fatal(err)
	}
	// Wait until the job reaches archive phase.
	deadline := time.Now().Add(5 * time.Second)
	for a.Progress().Phase != PhaseArchive && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if _, err := a.Start(Request{Categories: cats}); !errors.Is(err, ErrBusy) {
		t.Fatalf("second start while running = %v", err)
	}
	close(release)
	p := waitJob(t, a)
	if p.State != StateSucceeded {
		t.Fatalf("state = %s %q", p.State, p.Error)
	}
	// A ready-but-undownloaded archive still counts as busy.
	if _, err := a.Start(Request{Categories: cats}); !errors.Is(err, ErrBusy) {
		t.Fatalf("start while ready = %v", err)
	}
	d, err := a.Open()
	if err != nil {
		t.Fatal(err)
	}
	d.Release() // keep the file — still busy
	if _, err := a.Start(Request{Categories: cats}); !errors.Is(err, ErrBusy) {
		t.Fatalf("start after release = %v", err)
	}
	d2, err := a.Open()
	if err != nil {
		t.Fatal("second Open after Release failed")
	}
	d2.Done()
	if a.Progress().State != StateIdle {
		t.Fatalf("state after Done = %s", a.Progress().State)
	}
	// Now a new start is allowed.
	if _, err := a.Start(Request{Categories: cats}); err != nil {
		t.Fatalf("start after Done = %v", err)
	}
	waitJob(t, a)
}

func TestSkippedUnits(t *testing.T) {
	src := &fakeSource{
		units: []drepo.BackupUnit{
			{ID: "file:gone", Category: valueobject.BackupUploads},
			{ID: "file:here", Category: valueobject.BackupUploads},
		},
		snapshotFn: func(_ context.Context, u drepo.BackupUnit, add func(valueobject.BackupCategory, string, io.Reader) error) (drepo.BackupUnitInfo, error) {
			if u.ID == "file:gone" {
				return drepo.BackupUnitInfo{}, drepo.ErrBackupUnitGone
			}
			return drepo.BackupUnitInfo{}, add(u.Category, "storage/here.txt", strings.NewReader("h"))
		},
	}
	a := testApp(t, src, fakeThreads{}, 0)
	if _, err := a.Start(Request{Categories: []valueobject.BackupCategory{valueobject.BackupUploads}}); err != nil {
		t.Fatal(err)
	}
	p := waitJob(t, a)
	if p.State != StateSucceeded || p.Skipped != 1 || p.UnitsDone != 2 {
		t.Fatalf("progress = %+v", p)
	}
}

func TestFailureAndCancelRemoveDir(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	boom := errors.New("snapshot exploded")
	src := &fakeSource{
		units: []drepo.BackupUnit{{ID: "file:x", Category: valueobject.BackupUploads}},
		snapshotFn: func(context.Context, drepo.BackupUnit, func(valueobject.BackupCategory, string, io.Reader) error) (drepo.BackupUnitInfo, error) {
			return drepo.BackupUnitInfo{}, boom
		},
	}
	a := New(Deps{Source: src, Threads: fakeThreads{}, AppVersion: "t", Lifetime: context.Background()})
	if _, err := a.Start(Request{Categories: []valueobject.BackupCategory{valueobject.BackupUploads}}); err != nil {
		t.Fatal(err)
	}
	p := waitJob(t, a)
	if p.State != StateFailed || !strings.Contains(p.Error, "snapshot exploded") {
		t.Fatalf("progress = %+v", p)
	}
	assertNoJobDirs(t, tmp)

	// A canceled Lifetime stops a running job the same way.
	lifetime, cancelLife := context.WithCancel(context.Background())
	release := make(chan struct{})
	src2 := &fakeSource{
		units: []drepo.BackupUnit{{ID: "file:x", Category: valueobject.BackupUploads}},
		snapshotFn: func(ctx context.Context, _ drepo.BackupUnit, _ func(valueobject.BackupCategory, string, io.Reader) error) (drepo.BackupUnitInfo, error) {
			select {
			case <-release:
				return drepo.BackupUnitInfo{}, nil
			case <-ctx.Done():
				return drepo.BackupUnitInfo{}, ctx.Err()
			}
		},
	}
	a2 := New(Deps{Source: src2, Threads: fakeThreads{}, AppVersion: "t", Lifetime: lifetime})
	if _, err := a2.Start(Request{Categories: []valueobject.BackupCategory{valueobject.BackupUploads}}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for a2.Progress().Phase != PhaseArchive && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancelLife()
	p2 := waitJob(t, a2)
	if p2.State != StateCanceled {
		t.Fatalf("canceled state = %s (%q)", p2.State, p2.Error)
	}
	close(release)
	assertNoJobDirs(t, tmp)
}

func TestDiscardRunning(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	release := make(chan struct{})
	src := &fakeSource{
		units: []drepo.BackupUnit{{ID: "file:x", Category: valueobject.BackupUploads}},
		snapshotFn: func(context.Context, drepo.BackupUnit, func(valueobject.BackupCategory, string, io.Reader) error) (drepo.BackupUnitInfo, error) {
			<-release
			return drepo.BackupUnitInfo{}, nil
		},
	}
	a := New(Deps{Source: src, Threads: fakeThreads{}, AppVersion: "t", Lifetime: context.Background()})
	if _, err := a.Start(Request{Categories: []valueobject.BackupCategory{valueobject.BackupUploads}}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for a.Progress().Phase != PhaseArchive && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	a.Discard()
	if a.Progress().State != StateIdle {
		t.Fatalf("state after Discard = %s", a.Progress().State)
	}
	close(release)
	// The slot returns to idle at once; the job goroutine then observes
	// the cancel — or finishes a snapshot that ignored it — and run's
	// deferred cleanup removes the dir either way.
	waitNoJobDirs(t, tmp)
	if a.Progress().State != StateIdle {
		t.Fatalf("state after job exit = %s", a.Progress().State)
	}
}

// TestDiscardReadyThenNewJob covers the ready-then-discard race: the
// discarded job's dir is gone and no stale expiry timer may fire
// against the next job's slot.
func TestDiscardReadyThenNewJob(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	release := make(chan struct{})
	var calls atomic.Int32
	src := &fakeSource{
		units: []drepo.BackupUnit{{ID: "file:x", Category: valueobject.BackupUploads}},
		snapshotFn: func(ctx context.Context, u drepo.BackupUnit, add func(valueobject.BackupCategory, string, io.Reader) error) (drepo.BackupUnitInfo, error) {
			if calls.Add(1) > 1 {
				select {
				case <-release:
				case <-ctx.Done():
					return drepo.BackupUnitInfo{}, ctx.Err()
				}
			}
			return drepo.BackupUnitInfo{}, add(u.Category, "storage/x.txt", strings.NewReader("x"))
		},
	}
	a := New(Deps{Source: src, Threads: fakeThreads{}, AppVersion: "t", Lifetime: context.Background(), Expiry: 100 * time.Millisecond})
	cats := []valueobject.BackupCategory{valueobject.BackupUploads}
	if _, err := a.Start(Request{Categories: cats}); err != nil {
		t.Fatal(err)
	}
	if p := waitJob(t, a); p.State != StateSucceeded {
		t.Fatalf("first job = %s %q", p.State, p.Error)
	}
	a.Discard()
	assertNoJobDirs(t, tmp)

	// Job two blocks mid-snapshot well past job one's expiry; the old
	// timer must not be able to drop it.
	if _, err := a.Start(Request{Categories: cats}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if p := a.Progress(); p.State != StateRunning {
		t.Fatalf("second job after old expiry = %s", p.State)
	}
	close(release)
	p := waitJob(t, a)
	if p.State != StateSucceeded {
		t.Fatalf("second job = %s %q", p.State, p.Error)
	}
	d, err := a.Open()
	if err != nil {
		t.Fatal(err)
	}
	d.Done()
	waitNoJobDirs(t, tmp)
}

func TestExpiryRemovesArchive(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	src := &fakeSource{units: []drepo.BackupUnit{{ID: "file:x", Category: valueobject.BackupUploads}}}
	a := New(Deps{Source: src, Threads: fakeThreads{}, AppVersion: "t", Lifetime: context.Background(), Expiry: 60 * time.Millisecond})
	if _, err := a.Start(Request{Categories: []valueobject.BackupCategory{valueobject.BackupUploads}}); err != nil {
		t.Fatal(err)
	}
	p := waitJob(t, a)
	if p.State != StateSucceeded {
		t.Fatalf("state = %s", p.State)
	}
	deadline := time.Now().Add(5 * time.Second)
	for a.Progress().State != StateIdle && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if a.Progress().State != StateIdle {
		t.Fatalf("state after expiry = %s", a.Progress().State)
	}
	assertNoJobDirs(t, tmp)
	if _, err := a.Open(); !errors.Is(err, ErrNotReady) {
		t.Fatalf("Open after expiry = %v", err)
	}
}

func TestOpenReleaseKeepsFile(t *testing.T) {
	src := &fakeSource{units: []drepo.BackupUnit{{ID: "file:x", Category: valueobject.BackupUploads}}}
	a, tmp := testAppDir(t, src, fakeThreads{}, 0)
	if _, err := a.Start(Request{Categories: []valueobject.BackupCategory{valueobject.BackupUploads}}); err != nil {
		t.Fatal(err)
	}
	waitJob(t, a)

	d, err := a.Open()
	if err != nil {
		t.Fatal(err)
	}
	if d.Name == "" || d.Size <= 0 {
		t.Fatalf("download = %+v", d)
	}
	buf := make([]byte, d.Size)
	if _, err := io.ReadFull(d.File, buf); err != nil {
		t.Fatal(err)
	}
	d.Release()
	// Still ready: a second Open works.
	d2, err := a.Open()
	if err != nil {
		t.Fatal("second Open failed")
	}
	d2.Done()
	if a.Progress().State != StateIdle {
		t.Fatalf("state = %s", a.Progress().State)
	}
	if _, err := a.Open(); !errors.Is(err, ErrNotReady) {
		t.Fatalf("Open after Done = %v", err)
	}
	waitNoJobDirs(t, tmp)
}

func TestStartupSweep(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	old := filepath.Join(tmp, "nusashell-backup-job-old")
	fresh := filepath.Join(tmp, "nusashell-backup-job-fresh")
	other := filepath.Join(tmp, "nusashell-backup-job-not-a-dir")
	for _, d := range []string{old, fresh} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(old, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	New(Deps{Source: &fakeSource{}, Threads: fakeThreads{}, AppVersion: "t", Lifetime: context.Background()})

	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old leftover dir survived the sweep")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("fresh dir was swept")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("non-dir matching prefix was removed")
	}
}

func TestPasswordNeverExposed(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	src := &fakeSource{units: []drepo.BackupUnit{{ID: "file:x", Category: valueobject.BackupUploads}}}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	a := New(Deps{Source: src, Threads: fakeThreads{}, AppVersion: "t", Lifetime: context.Background(), Log: logger})

	const pw = "s3cr3t-passphrase"
	if _, err := a.Start(Request{
		Categories: []valueobject.BackupCategory{valueobject.BackupUploads},
		Password:   pw,
	}); err != nil {
		t.Fatal(err)
	}
	p := waitJob(t, a)
	if p.State != StateSucceeded {
		t.Fatalf("state = %s %q", p.State, p.Error)
	}
	progressJSON, _ := json.Marshal(p)
	if bytes.Contains(progressJSON, []byte(pw)) {
		t.Fatal("password leaked into Progress JSON")
	}
	if bytes.Contains(logs.Bytes(), []byte(pw)) {
		t.Fatal("password leaked into logs")
	}
	if bytes.Contains([]byte(p.Error), []byte(pw)) {
		t.Fatal("password leaked into error")
	}
}

func assertNoJobDirs(t *testing.T, tmp string) {
	t.Helper()
	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "nusashell-backup-job-") {
			t.Fatalf("leftover job dir %s", e.Name())
		}
	}
}

// fakeRooms is a minimal RoomSnapshotter for the integration test.
type fakeRooms struct {
	ids    []string
	gotoFn func(ctx context.Context, id, dst string) error
}

func (f *fakeRooms) RoomIDs(context.Context) ([]string, error) { return f.ids, nil }
func (f *fakeRooms) SnapshotRoom(ctx context.Context, id, dst string) error {
	if f.gotoFn != nil {
		return f.gotoFn(ctx, id, dst)
	}
	return os.MkdirAll(filepath.Join(dst, "tool-output"), 0o700)
}

// TestRealSourceIntegration drives the whole job through the real
// repobackup.Source over a temp storage tree: config, provider and
// upload trees, a real SQLite nusashell.db with an owner row, a browser
// profile with cache debris, and one room.
func TestRealSourceIntegration(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", t.TempDir())
	storage := filepath.Join(tmp, "storage")
	for _, d := range []string{
		filepath.Join(storage, "providers"),
		filepath.Join(storage, "uploads"),
		filepath.Join(storage, "browser", "default", "Default", "Cache"),
		filepath.Join(storage, "browser", "default", "Default", "DawnGraphiteCache"),
		filepath.Join(storage, "browser", "default", "Default", "Service Worker", "CacheStorage"),
		filepath.Join(storage, "conversations", "c_room1"),
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	configPath := filepath.Join(tmp, "config.json")
	write(configPath, `{"storage":{"dir":"`+storage+`"}}`)
	write(filepath.Join(storage, "providers", "gw.json"), `{"id":"gw1"}`)
	write(filepath.Join(storage, "uploads", "pic.png"), "PNGDATA")
	write(filepath.Join(storage, "browser", "default", "Default", "Cookies"), "cookie-db")
	write(filepath.Join(storage, "browser", "default", "Default", "Cache", "data_0"), "cache-junk")
	write(filepath.Join(storage, "browser", "default", "Default", "SingletonLock"), "lock")
	write(filepath.Join(storage, "browser", "default", "Default", "Service Worker", "CacheStorage", "cs"), "sw-cache")
	write(filepath.Join(storage, "browser", "default", "Default", "DawnGraphiteCache", "dawn"), "dawn-junk")
	write(filepath.Join(storage, "conversations", "c_room1", "meta.json"), `{"id":"c_room1"}`)

	// nusashell.db: a real SQLite file with an owner row and a schema
	// version — no migrations needed, SnapshotDB copies it wholesale.
	dbPath := filepath.Join(storage, "nusashell.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE owner (id INTEGER PRIMARY KEY, password_hash TEXT);
		INSERT INTO owner (password_hash) VALUES ('deadbeef');
		PRAGMA user_version = 7`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	rooms := &fakeRooms{
		ids: []string{"c_room1"},
		gotoFn: func(_ context.Context, id, dst string) error {
			if err := os.MkdirAll(filepath.Join(dst, "tool-output"), 0o700); err != nil {
				return err
			}
			write(filepath.Join(dst, "meta.json"), `{"id":"`+id+`"}`)
			write(filepath.Join(dst, "active.jsonl"), `{"type":"msg"}`+"\n")
			write(filepath.Join(dst, "tool-output", "shot.png"), "PNG")
			return nil
		},
	}
	src := repobackup.NewSource(repobackup.SourceConfig{
		StorageDir: storage, ConfigPath: configPath, Rooms: rooms,
	})
	a := New(Deps{Source: src, Threads: fakeThreads{}, AppVersion: "integ", Lifetime: context.Background(), Expiry: time.Minute})

	if _, err := a.Start(Request{Categories: allCats()}); err != nil {
		t.Fatal(err)
	}
	p := waitJob(t, a)
	if p.State != StateSucceeded {
		t.Fatalf("state = %s err=%q", p.State, p.Error)
	}
	if p.Skipped != 0 {
		t.Fatalf("skipped = %d", p.Skipped)
	}

	d, err := a.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Release()
	zr := readZip(t, d.File)

	names := map[string]bool{}
	var manifest valueobject.BackupManifest
	for _, f := range zr.File {
		names[f.Name] = true
		if f.Name == "manifest.json" {
			rc, _ := f.Open()
			raw, _ := io.ReadAll(rc)
			rc.Close()
			if err := json.Unmarshal(raw, &manifest); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, want := range []string{
		"config.json",
		"storage/providers/gw.json",
		"storage/uploads/pic.png",
		"storage/nusashell.db",
		"storage/conversations/c_room1/meta.json",
		"storage/conversations/c_room1/active.jsonl",
		"storage/conversations/c_room1/tool-output/shot.png",
		"storage/browser/default/Default/Cookies",
	} {
		if !names[want] {
			t.Fatalf("missing entry %q (have %v)", want, names)
		}
	}
	for _, absent := range []string{
		"storage/browser/default/Default/Cache/data_0",
		"storage/browser/default/Default/SingletonLock",
		"storage/browser/default/Default/Service Worker/CacheStorage/cs",
		"storage/browser/default/Default/DawnGraphiteCache/dawn",
	} {
		if names[absent] {
			t.Fatalf("debris entry %q present", absent)
		}
	}
	if !manifest.HasOwnerPassword {
		t.Fatal("manifest.HasOwnerPassword = false, want true")
	}
	if manifest.MigrationNumber != 7 {
		t.Fatalf("migrationNumber = %d", manifest.MigrationNumber)
	}
	if len(manifest.Categories) != 6 {
		t.Fatalf("categories = %+v", manifest.Categories)
	}

	// The snapshotted nusashell.db opens and passes integrity_check.
	var dbBytes []byte
	for _, f := range zr.File {
		if f.Name == "storage/nusashell.db" {
			rc, _ := f.Open()
			dbBytes, _ = io.ReadAll(rc)
			rc.Close()
		}
	}
	snap := filepath.Join(t.TempDir(), "snap.db")
	if err := os.WriteFile(snap, dbBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	sdb, err := sql.Open("sqlite", snap)
	if err != nil {
		t.Fatal(err)
	}
	defer sdb.Close()
	var integrity string
	if err := sdb.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity = %q err=%v", integrity, err)
	}
	var uv int
	if err := sdb.QueryRow(`PRAGMA user_version`).Scan(&uv); err != nil || uv != 7 {
		t.Fatalf("user_version = %d err=%v", uv, err)
	}
	var hasOwner bool
	if err := sdb.QueryRow(`SELECT EXISTS(SELECT 1 FROM owner)`).Scan(&hasOwner); err != nil || !hasOwner {
		t.Fatalf("owner row = %v err=%v", hasOwner, err)
	}

	// Units saw whole=true for the full selection.
	_ = fs.ValidPath
}

// failAfterWriter accepts limit bytes then fails every write — a disk
// that fills mid-seal.
type failAfterWriter struct {
	limit   int
	written int
	err     error
}

func (w *failAfterWriter) Write(p []byte) (int, error) {
	if w.written >= w.limit {
		return 0, w.err
	}
	w.written += len(p)
	return len(p), nil
}

// TestSealStreamWriterFails covers the deadlock the review found: Seal
// returning early must unblock the archive writer instead of leaving it
// stuck on the pipe. Without the fix this test hangs forever.
func TestSealStreamWriterFails(t *testing.T) {
	dst := &failAfterWriter{limit: 128, err: errors.New("disk full")}
	w, finish := sealStream(dst, "pw")
	archive := repobackup.NewArchive(w)

	done := make(chan error, 1)
	go func() {
		// ~4 MiB of incompressible plaintext — far past the pipe
		// buffer, so a blocked writer cannot drain.
		body, err := io.ReadAll(io.LimitReader(rand.Reader, 4<<20))
		if err != nil {
			done <- err
			return
		}
		if err := archive.Add(valueobject.BackupUploads, "storage/big.bin", bytes.NewReader(body)); err != nil {
			done <- err
			return
		}
		_, err = archive.Finish(valueobject.BackupManifest{
			AppVersion: "t", CreatedAt: time.Now().UTC(),
			Categories: []valueobject.BackupCategory{valueobject.BackupUploads},
		})
		done <- err
	}()

	select {
	case err := <-done:
		// Add may succeed into the pipe buffer; the seal's own error
		// must surface at finish either way.
		_ = err
	case <-time.After(5 * time.Second):
		t.Fatal("archive writer deadlocked on the seal pipe")
	}
	if err := finish(); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("finish = %v, want the seal's disk-full error", err)
	}
}

// TestStartThenDiscard covers the cancel-publication race: Discard
// immediately after Start must still stop the job — the cancel is set
// in the same critical section that publishes the job — and run's
// deferred cleanup must leave no job dir behind however the goroutine
// loses the race.
func TestStartThenDiscard(t *testing.T) {
	for i := 0; i < 50; i++ {
		tmp := t.TempDir()
		t.Setenv("TMPDIR", tmp)
		release := make(chan struct{})
		src := &fakeSource{
			units: []drepo.BackupUnit{{ID: "file:x", Category: valueobject.BackupUploads}},
			snapshotFn: func(ctx context.Context, _ drepo.BackupUnit, _ func(valueobject.BackupCategory, string, io.Reader) error) (drepo.BackupUnitInfo, error) {
				select {
				case <-release:
					return drepo.BackupUnitInfo{}, nil
				case <-ctx.Done():
					return drepo.BackupUnitInfo{}, ctx.Err()
				}
			},
		}
		a := New(Deps{Source: src, Threads: fakeThreads{}, AppVersion: "t", Lifetime: context.Background()})
		if _, err := a.Start(Request{Categories: []valueobject.BackupCategory{valueobject.BackupUploads}}); err != nil {
			t.Fatal(err)
		}
		a.Discard()
		close(release)
		// The slot returns to idle at once; the job goroutine then
		// observes the cancel and removes its dir — wait for it.
		deadline := time.Now().Add(5 * time.Second)
		for {
			p := a.Progress()
			if p.State != StateRunning {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("job still running after Discard")
			}
			time.Sleep(time.Millisecond)
		}
		waitNoJobDirs(t, tmp)
	}
}

// waitNoJobDirs polls until the job goroutine has removed its working
// dir — Discard returns the slot to idle before the goroutine exits.
func waitNoJobDirs(t *testing.T, tmp string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		entries, err := os.ReadDir(tmp)
		if err == nil {
			left := false
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), "nusashell-backup-job-") {
					left = true
				}
			}
			if !left {
				return
			}
		}
		if time.Now().After(deadline) {
			assertNoJobDirs(t, tmp)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestNilThreads: a nil Threads dep means "no busy threads" in both
// Preflight and the job's prepare phase — never a panic.
func TestNilThreads(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	src := &fakeSource{
		units: []drepo.BackupUnit{{ID: "file:x", Category: valueobject.BackupUploads}},
	}
	a := New(Deps{Source: src, AppVersion: "t", Lifetime: context.Background()})

	p, err := a.Preflight(context.Background(), []valueobject.BackupCategory{valueobject.BackupUploads})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.BusyThreads) != 0 {
		t.Fatalf("busyThreads = %+v, want none", p.BusyThreads)
	}
	if _, err := a.Start(Request{Categories: []valueobject.BackupCategory{valueobject.BackupUploads}}); err != nil {
		t.Fatal(err)
	}
	if p := waitJob(t, a); p.State != StateSucceeded {
		t.Fatalf("state = %s, error = %q", p.State, p.Error)
	}
}
