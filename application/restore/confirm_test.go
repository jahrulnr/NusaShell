package restore

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	reporestore "github.com/jahrulnr/nusashell/infrastructure/repository/restore"
)

func waitConfirm(t *testing.T, app *App) Progress {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		p := app.ConfirmProgress()
		if p.State != "running" {
			return p
		}
		if time.Now().After(deadline) {
			t.Fatal("confirm did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestReplaceProgressCountsExactlyStagedStorageEntries(t *testing.T) {
	archive, _ := sourceArchive(t, false, "", true, allCats(), "")
	// The real backup fixture is sparse and emits no domain document; add a
	// valid one so the whole-archive manifest exercises both root documents.
	archive = archiveWithFile(t, archive, "domains/projects.json", valueobject.BackupSettings, []byte(`{"projects":[]}`))
	archive = archiveWithFile(t, archive, "storage/recordings/retired.json", valueobject.BackupLogs, []byte("retired"))

	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	var manifest valueobject.BackupManifest
	for _, f := range zr.File {
		if f.Name != "manifest.json" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		err = json.NewDecoder(rc).Decode(&manifest)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		break
	}
	hasConfig, hasDomain, hasRetired := false, false, false
	for _, f := range manifest.Files {
		hasConfig = hasConfig || f.Name == "config.json"
		hasDomain = hasDomain || strings.HasPrefix(f.Name, "domains/")
		hasRetired = hasRetired || f.Name == "storage/recordings/retired.json"
	}
	if !hasConfig || !hasDomain || !hasRetired {
		t.Fatalf("manifest entries: config=%t domain=%t retired=%t", hasConfig, hasDomain, hasRetired)
	}

	targetStorage, _, targetDB := storageTree(t, false, false)
	targetDB.Close()
	app, _, _ := newTargetApp(t, targetStorage, "", targetDB, false)
	final := stageArchive(t, app, archive, "whole.zip", false)
	if final.State != "succeeded" {
		t.Fatalf("confirm state=%s error=%q", final.State, final.Error)
	}
	if final.FilesTotal <= 0 || final.FilesDone != final.FilesTotal || final.BytesDone != final.BytesTotal {
		t.Fatalf("replace progress files=%d/%d bytes=%d/%d", final.FilesDone, final.FilesTotal, final.BytesDone, final.BytesTotal)
	}
	staging := app.confirm.staging
	if _, err := os.Stat(filepath.Join(staging, "config.json")); err != nil {
		t.Fatalf("config.json was not staged: %v", err)
	}
	root := filepath.Join(staging, reporestore.StagingRootName)
	if _, err := os.Stat(filepath.Join(root, "recordings")); !os.IsNotExist(err) {
		t.Fatalf("retired recordings root exists in staged tree: err=%v", err)
	}
}

func TestConfirmValidation(t *testing.T) {
	storage, _, db := storageTree(t, false, false)
	defer db.Close()
	app, _, _ := newTargetApp(t, storage, "", db, false)

	// No intake → not ready.
	if _, err := app.Confirm(context.Background(), ConfirmRequest{Mode: "replace"}); !isErr(err, ErrNotReady) {
		t.Fatalf("want ErrNotReady, got %v", err)
	}

	archive, _ := sourceArchive(t, true, "", false, allCats(), "")
	intake, err := app.Upload(context.Background(), "b.zip", bytes.NewReader(archive))
	if err != nil || intake.State != StateReady {
		t.Fatalf("intake %s %v", intake.State, err)
	}
	// extend without a category selection → invalid choice.
	if _, err := app.Confirm(context.Background(), ConfirmRequest{Mode: "extend"}); !isErr(err, ErrInvalidChoice) {
		t.Fatalf("want ErrInvalidChoice, got %v", err)
	}
	// bogus mode → unavailable.
	if _, err := app.Confirm(context.Background(), ConfirmRequest{Mode: "bogus"}); !isErr(err, ErrModeUnavailable) {
		t.Fatalf("want ErrModeUnavailable, got %v", err)
	}

	// An archive that does not declare memory rejects a memory
	// selection — every declared category is offered now, so the
	// archive itself must be the bound.
	chatsOnly, _ := sourceArchive(t, true, "", false, []valueobject.BackupCategory{valueobject.BackupChats}, "")
	app3storage, _, db3 := storageTree(t, false, false)
	defer db3.Close()
	app3, _, _ := newTargetApp(t, app3storage, "", db3, false)
	if _, err := app3.Upload(context.Background(), "c.zip", bytes.NewReader(chatsOnly)); err != nil {
		t.Fatal(err)
	}
	if _, err := app3.Confirm(context.Background(), ConfirmRequest{
		Mode: "extend", Categories: []valueobject.BackupCategory{valueobject.BackupMemory},
	}); !isErr(err, ErrInvalidChoice) {
		t.Fatalf("want ErrInvalidChoice for undeclared category, got %v", err)
	}
	if _, err := app3.Confirm(context.Background(), ConfirmRequest{
		Mode: "extend", Categories: []valueobject.BackupCategory{valueobject.BackupChats},
	}); err != nil {
		t.Fatalf("declared category rejected: %v", err)
	}
	// restoreOwnerPassword without an "ask" outcome (target has none but
	// archive HAS one → outcome IS ask; use ownerHas=true for the negative).
	app2storage, _, db2 := storageTree(t, false, false)
	defer db2.Close()
	app2, _, _ := newTargetApp(t, app2storage, "", db2, true) // target HAS password → outcome kept
	if _, err := app2.Upload(context.Background(), "b.zip", bytes.NewReader(archive)); err != nil {
		t.Fatal(err)
	}
	if _, err := app2.Confirm(context.Background(), ConfirmRequest{Mode: "replace", RestoreOwnerPassword: true}); !isErr(err, ErrInvalidChoice) {
		t.Fatalf("want ErrInvalidChoice, got %v", err)
	}
}

func isErr(err, sentinel error) bool { return errors.Is(err, sentinel) }

func TestConfirmStagesAndRestarts(t *testing.T) {
	storage, configPath, db := storageTree(t, false, false)
	targetDB := db
	targetDB.Close()
	archive, _ := sourceArchive(t, false, "", false, allCats(), "")
	app, rs, before := newTargetApp(t, storage, configPath, nil, false)

	prog, err := app.Confirm(context.Background(), ConfirmRequest{Mode: "replace"})
	_ = prog
	// need a ready intake first — upload then confirm
	if err != nil {
		// Confirm before upload → not ready; upload now and retry.
		if !isErr(err, ErrNotReady) {
			t.Fatal(err)
		}
	}
	if _, err := app.Upload(context.Background(), "b.zip", bytes.NewReader(archive)); err != nil {
		t.Fatal(err)
	}
	prog, err = app.Confirm(context.Background(), ConfirmRequest{Mode: "replace"})
	if err != nil {
		t.Fatal(err)
	}
	if prog.State != "running" || prog.Phase != PhaseStage {
		t.Fatalf("opening progress %+v", prog)
	}
	final := waitConfirm(t, app)
	if final.State != "succeeded" {
		t.Fatalf("confirm %s: %s", final.State, final.Error)
	}
	if rs.calls != 1 || rs.restartMode != "process" {
		t.Fatalf("restarter calls=%d mode=%q", rs.calls, rs.restartMode)
	}
	if !*before {
		t.Fatal("BeforeRestart should run in process mode")
	}
	// Staged layout: root/ + config.json + pending.json; archive.zip gone.
	staging := reporestore.Dir(storage)
	for _, p := range []string{
		filepath.Join(staging, "root"),
		filepath.Join(staging, "config.json"),
		reporestore.PendingPath(staging),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s missing: %v", p, err)
		}
	}
	if _, err := os.Stat(reporestore.ArchivePath(staging)); !os.IsNotExist(err) {
		t.Fatal("archive.zip should be deleted")
	}
	// pending.json has no password material.
	raw, _ := os.ReadFile(reporestore.PendingPath(staging))
	if bytes.Contains(raw, []byte("sekret")) || bytes.Contains(raw, []byte("password\":")) {
		t.Fatalf("marker leaks: %s", raw)
	}
	var marker valueobject.RestoreMarker
	if err := json.Unmarshal(raw, &marker); err != nil {
		t.Fatal(err)
	}
	if marker.State != valueobject.RestoreMarkerStaged || marker.Mode != "replace" {
		t.Fatalf("marker %+v", marker)
	}
}

func TestConfirmRestartErrorCleansUp(t *testing.T) {
	storage, _, db := storageTree(t, false, false)
	db.Close()
	archive, _ := sourceArchive(t, false, "", false, allCats(), "")
	rs := &fakeRestarter{mode: "process", err: errRestart}
	app := New(Deps{
		StorageDir: storage, Rooms: fakeRooms{}, Threads: fakeThreads{},
		Owner: fakeOwner{}, BinaryMigration: 100, Lifetime: context.Background(),
		Restarter: rs, RestartLead: time.Millisecond,
	})
	if _, err := app.Upload(context.Background(), "b.zip", bytes.NewReader(archive)); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Confirm(context.Background(), ConfirmRequest{Mode: "replace"}); err != nil {
		t.Fatal(err)
	}
	final := waitConfirm(t, app)
	if final.State != "failed" {
		t.Fatalf("confirm %s", final.State)
	}
	if rs.calls != 1 {
		t.Fatalf("restarter calls=%d", rs.calls)
	}
	// pending.json AND staging gone — a later boot must not apply it.
	if _, err := os.Stat(reporestore.Dir(storage)); !os.IsNotExist(err) {
		t.Fatal("staging should be removed after restart failure")
	}
	// intake back to idle.
	intake, _, _ := app.State(context.Background())
	if intake.State != StateIdle {
		t.Fatalf("intake %s", intake.State)
	}
}

var errRestart = errorString("restart failed")

type errorString string

func (e errorString) Error() string { return string(e) }

func TestConfirmServiceModeSkipsBarrier(t *testing.T) {
	storage, _, db := storageTree(t, false, false)
	db.Close()
	archive, _ := sourceArchive(t, false, "", false, allCats(), "")
	rs := &fakeRestarter{mode: "service"}
	beforeCalled := false
	app := New(Deps{
		StorageDir: storage, Rooms: fakeRooms{}, Threads: fakeThreads{},
		Owner: fakeOwner{}, BinaryMigration: 100, Lifetime: context.Background(),
		Restarter: rs, RestartLead: time.Millisecond,
		BeforeRestart: func(context.Context) error { beforeCalled = true; return nil },
	})
	if _, err := app.Upload(context.Background(), "b.zip", bytes.NewReader(archive)); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Confirm(context.Background(), ConfirmRequest{Mode: "replace"}); err != nil {
		t.Fatal(err)
	}
	final := waitConfirm(t, app)
	if final.State != "succeeded" || final.Restart != "service" {
		t.Fatalf("progress %+v", final)
	}
	if beforeCalled {
		t.Fatal("BeforeRestart must not run in service mode")
	}
}

func TestConfirmBusy(t *testing.T) {
	storage, _, db := storageTree(t, false, false)
	db.Close()
	archive, _ := sourceArchive(t, false, "", false, allCats(), "")
	rs := &fakeRestarter{mode: "process"}
	app := New(Deps{
		StorageDir: storage, Rooms: fakeRooms{}, Threads: fakeThreads{},
		Owner: fakeOwner{}, BinaryMigration: 100, Lifetime: context.Background(),
		Restarter: rs, RestartLead: 50 * time.Millisecond,
	})
	if _, err := app.Upload(context.Background(), "b.zip", bytes.NewReader(archive)); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Confirm(context.Background(), ConfirmRequest{Mode: "replace"}); err != nil {
		t.Fatal(err)
	}
	// Second confirm while running → busy.
	if _, err := app.Confirm(context.Background(), ConfirmRequest{Mode: "replace"}); !isErr(err, ErrBusy) {
		t.Fatalf("want ErrBusy, got %v", err)
	}
	waitConfirm(t, app)
}

// --- STEP 0: uploading state ----------------------------------------------

func TestUploadUploadingState(t *testing.T) {
	storage, _, db := storageTree(t, false, false)
	db.Close()
	t.Setenv("TMPDIR", t.TempDir())
	archive, _ := sourceArchive(t, false, "", false, allCats(), "")
	app := newApp(t, storage, nil, false)

	pr, pw := io.Pipe()
	defer pr.Close()
	finishUpload := make(chan struct{})
	go func() {
		defer pw.Close()
		split := min(4096, len(archive))
		if _, err := pw.Write(archive[:split]); err != nil {
			return
		}
		select {
		case <-finishUpload:
			_, _ = pw.Write(archive[split:])
		case <-t.Context().Done():
		}
	}()

	type result struct {
		intake Intake
		err    error
	}
	done := make(chan result, 1)
	go func() {
		i, err := app.Upload(context.Background(), "b.zip", pr)
		done <- result{i, err}
	}()

	// While streaming: state is uploading, bytesReceived grows, reads
	// don't block on the mutex.
	var sawUploading bool
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		intake, _, err := app.State(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if intake.State == StateUploading && intake.BytesReceived > 0 {
			sawUploading = true
			// Second upload / unlock / confirm during upload → busy.
			if _, err := app.Upload(context.Background(), "x", strings.NewReader("y")); !isErr(err, ErrBusy) {
				t.Fatalf("second upload: want ErrBusy got %v", err)
			}
			if _, err := app.Unlock(context.Background(), "pw"); !isErr(err, ErrBusy) {
				t.Fatalf("unlock during upload: want ErrBusy got %v", err)
			}
			if _, err := app.Confirm(context.Background(), ConfirmRequest{Mode: "replace"}); !isErr(err, ErrBusy) {
				t.Fatalf("confirm during upload: want ErrBusy got %v", err)
			}
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !sawUploading {
		t.Fatal("never observed upload progress")
	}
	close(finishUpload)

	res := <-done
	if res.err != nil {
		t.Fatal(res.err)
	}
	if res.intake.State != StateReady {
		t.Fatalf("final state %s", res.intake.State)
	}
}

func TestDiscardCancelsUpload(t *testing.T) {
	storage, _, db := storageTree(t, false, false)
	db.Close()
	t.Setenv("TMPDIR", t.TempDir())
	app := newApp(t, storage, nil, false)

	pr, pw := io.Pipe()
	defer pw.Close()
	done := make(chan Intake, 1)
	go func() {
		i, _ := app.Upload(context.Background(), "b.zip", pr)
		done <- i
	}()
	// Let the upload start, then discard — the stream must abort.
	deadline := time.Now().Add(5 * time.Second)
	for {
		intake, _, _ := app.State(context.Background())
		if intake.State == StateUploading {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("upload never started")
		}
		time.Sleep(time.Millisecond)
	}
	app.Discard()
	select {
	case i := <-done:
		if i.State != StateIdle {
			t.Fatalf("intake after discard-cancel %s", i.State)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("upload did not abort after Discard")
	}
	if _, err := os.Stat(reporestore.Dir(storage)); !os.IsNotExist(err) {
		t.Fatal("staging should be gone after discard")
	}
}
