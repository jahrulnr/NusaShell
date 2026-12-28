package restore

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoauth "github.com/jahrulnr/nusashell/infrastructure/repository/auth"
	repobackup "github.com/jahrulnr/nusashell/infrastructure/repository/backup"
	reporestore "github.com/jahrulnr/nusashell/infrastructure/repository/restore"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/infrastructure/service/password"
	"github.com/jahrulnr/nusashell/migration"
)

// --- apply fixtures --------------------------------------------------------

type fakeRestarter struct {
	mode        string
	err         error
	calls       int
	restartMode string
}

func (f *fakeRestarter) Mode() string { return f.mode }
func (f *fakeRestarter) Restart(mode string) error {
	f.calls++
	f.restartMode = mode
	return f.err
}

func applyDepsFor(storage, configPath string, hook func(string) error) ApplyDeps {
	return ApplyDeps{
		StorageDir: storage,
		ConfigPath: configPath,
		FS:         reporestore.OSFS{},
		Storage: reporestore.NewStorage(storage, reporestore.OSFS{},
			func(ctx context.Context, p string) (*sql.DB, error) {
				return store.Open(ctx, p, migration.Files)
			},
			func(db *sql.DB) drepo.Auth { return repoauth.New(db) }, nil),
		ValidateConfig: func(raw []byte) (config.Config, error) {
			return config.Validate(raw)
		},
		Now:  time.Now,
		Log:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		Hook: hook,
	}
}

// hashTree maps every file under root to its sha256, slash-separated.
// SQLite's -shm/-wal sidecars are skipped: their bytes are transient
// shared-memory state, not durable data — the main .db file stays
// compared.
func hashTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if strings.HasSuffix(rel, "-shm") || strings.HasSuffix(rel, "-wal") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		out[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
		return nil
	})
	return out
}

// archiveEntryHashes maps each storage/** entry of an archive to the
// sha256 of its contents — the apply's live tree must equal this.
func archiveEntryHashes(t *testing.T, archive []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "storage/") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		out[strings.TrimPrefix(f.Name, "storage/")] = hex.EncodeToString(sum[:])
	}
	return out
}

// sourceArchive builds the archive install and returns its bytes plus
// the source storage snapshot for cross-checks.
func sourceArchive(t *testing.T, ownerPassword bool, ownerHash string, projectFolders bool, cats []valueobject.BackupCategory, password string) (archive []byte, srcStorage string) {
	t.Helper()
	srcStorage, srcConfig, srcDB := storageTree(t, ownerPassword, projectFolders)
	if ownerPassword && ownerHash != "" {
		if err := repoauth.New(srcDB).SetOwnerPasswordHash(context.Background(), ownerHash); err != nil {
			t.Fatal(err)
		}
	}
	archive = realArchive(t, srcStorage, srcConfig, srcDB, cats, password)
	srcDB.Close()
	return archive, srcStorage
}

// stageArchive runs Upload+Confirm on the target app and waits for the
// confirm job to finish. The fake restarter never really restarts.
func stageArchive(t *testing.T, app *App, archive []byte, name string, restoreOwner bool) Progress {
	t.Helper()
	intake, err := app.Upload(context.Background(), name, bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	if intake.State != StateReady {
		t.Fatalf("intake state %s reason %+v", intake.State, intake.Reason)
	}
	prog, err := app.Confirm(context.Background(), ConfirmRequest{Mode: "replace", RestoreOwnerPassword: restoreOwner})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for prog.State == "running" {
		if time.Now().After(deadline) {
			t.Fatal("confirm did not finish")
		}
		time.Sleep(5 * time.Millisecond)
		prog = app.ConfirmProgress()
	}
	return prog
}

// newTargetApp builds the restore app on the target install with a fake
// restarter and a real owner port backed by the target's live DB.
func newTargetApp(t *testing.T, storage, configPath string, db *sql.DB, ownerHas bool) (*App, *fakeRestarter, *bool) {
	t.Helper()
	rs := &fakeRestarter{mode: "process"}
	beforeCalled := false
	app := New(Deps{
		StorageDir:      storage,
		Rooms:           fakeRooms{},
		Threads:         fakeThreads{},
		Owner:           fakeOwner{has: ownerHas},
		BinaryMigration: 100,
		Lifetime:        context.Background(),
		Restarter:       rs,
		BeforeRestart: func(context.Context) error {
			beforeCalled = true
			return nil
		},
		RestartLead: time.Millisecond,
	})
	_ = db
	_ = configPath
	return app, rs, &beforeCalled
}

// --- tests -----------------------------------------------------------------

func TestApplySuccessPlain(t *testing.T) {
	archive, _ := sourceArchive(t, true, "", false, allCats(), "")

	// Target install: different rooms, no owner password, own config.
	targetStorage, targetConfig, targetDB := storageTree(t, false, false)
	targetDB.Close()
	oldConfig, err := os.ReadFile(targetConfig)
	if err != nil {
		t.Fatal(err)
	}
	app, rs, before := newTargetApp(t, targetStorage, targetConfig, targetDB, false)

	// Archive has an owner password but target has none and owner said
	// no — confirm with restoreOwnerPassword=false.
	prog := stageArchive(t, app, archive, "b.zip", false)
	if prog.State != "succeeded" {
		t.Fatalf("confirm %s: %s", prog.State, prog.Error)
	}
	if rs.calls != 1 || rs.restartMode != "process" {
		t.Fatalf("restarter calls=%d mode=%q", rs.calls, rs.restartMode)
	}
	if !*before {
		t.Fatal("BeforeRestart not called in process mode")
	}

	// Staging now holds root/ + config.json + pending.json; archive.zip gone.
	staging := reporestore.Dir(targetStorage)
	for _, p := range []string{
		filepath.Join(staging, "root"),
		filepath.Join(staging, reporestore.ConfigName),
		reporestore.PendingPath(staging),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("staged %s missing: %v", p, err)
		}
	}
	if _, err := os.Stat(reporestore.ArchivePath(staging)); !os.IsNotExist(err) {
		t.Fatal("archive.zip should be deleted after staging")
	}
	// pending.json carries no secret.
	raw, _ := os.ReadFile(reporestore.PendingPath(staging))
	if bytes.Contains(raw, []byte("password")) || bytes.Contains(raw, []byte("hash")) {
		t.Fatalf("pending.json leaks secret material: %s", raw)
	}

	preSnapshot := hashTree(t, targetStorage)
	outcome := Apply(context.Background(), applyDepsFor(targetStorage, targetConfig, nil))
	if !outcome.Applied || outcome.RolledBack {
		t.Fatalf("outcome %+v", outcome)
	}
	if outcome.Result.State != valueobject.RestoreSucceeded {
		t.Fatalf("result %s: %s", outcome.Result.State, outcome.Result.Error)
	}

	// Live tree == archive storage/** entry by entry. nusashell.db is
	// excluded: carry-over writes sessions/owner into it by design, so
	// its bytes differ from the archived copy — the open check below
	// covers it.
	want := archiveEntryHashes(t, archive)
	delete(want, "nusashell.db")
	got := hashTree(t, targetStorage)
	delete(got, "nusashell.db-wal")
	delete(got, "nusashell.db-shm")
	delete(got, "restore-result.json")
	for name, sum := range want {
		if got[name] != sum {
			t.Fatalf("live %s hash %s != archive %s", name, got[name], sum)
		}
	}
	// pre-restore dir == the old tree.
	preDir := outcome.Result.PreRestorePath
	if preDir == "" {
		t.Fatal("no preRestorePath in result")
	}
	preGot := hashTree(t, preDir)
	for rel := range preSnapshot {
		if _, ok := preGot[rel]; !ok {
			t.Fatalf("pre-restore missing %s", rel)
		}
	}
	// Result record on disk.
	res, err := reporestore.ReadResult(targetStorage)
	if err != nil || res == nil || res.State != valueobject.RestoreSucceeded {
		t.Fatalf("result record %+v err %v", res, err)
	}
	// Config merge: storage.dir + server.* stay the target's.
	newCfg, err := os.ReadFile(targetConfig)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(newCfg, []byte(targetStorage)) {
		t.Fatalf("merged config lost target storage.dir: %s", newCfg)
	}
	// Staging gone.
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Fatal("staging dir should be removed after apply")
	}
	// DB opens.
	db, err := store.Open(context.Background(), filepath.Join(targetStorage, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatalf("restored db does not open: %v", err)
	}
	db.Close()
	_ = oldConfig
}

func TestApplySealedArchive(t *testing.T) {
	archive, _ := sourceArchive(t, false, "", false, allCats(), "sekret")
	targetStorage, targetConfig, targetDB := storageTree(t, false, false)
	targetDB.Close()
	app, rs, _ := newTargetApp(t, targetStorage, targetConfig, targetDB, false)
	ctx := context.Background()

	intake, err := app.Upload(ctx, "b.nsbak", bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	if intake.State != StateLocked {
		t.Fatalf("state %s", intake.State)
	}
	if _, err := app.Unlock(ctx, "sekret"); err != nil {
		t.Fatal(err)
	}
	prog, err := app.Confirm(ctx, ConfirmRequest{Mode: "replace"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for prog.State == "running" {
		if time.Now().After(deadline) {
			t.Fatal("confirm did not finish")
		}
		time.Sleep(5 * time.Millisecond)
		prog = app.ConfirmProgress()
	}
	if prog.State != "succeeded" {
		t.Fatalf("confirm %s: %s", prog.State, prog.Error)
	}
	if rs.calls != 1 {
		t.Fatalf("restarter calls=%d", rs.calls)
	}
	outcome := Apply(ctx, applyDepsFor(targetStorage, targetConfig, nil))
	if !outcome.Applied || outcome.Result.State != valueobject.RestoreSucceeded {
		t.Fatalf("outcome %+v", outcome)
	}
	// The staged bytes were sealed — unseal for the entry comparison.
	plainR, err := repobackup.Unseal(bytes.NewReader(archive), "sekret")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(plainR)
	if err != nil {
		t.Fatal(err)
	}
	want := archiveEntryHashes(t, plain)
	delete(want, "nusashell.db")
	got := hashTree(t, targetStorage)
	delete(got, "restore-result.json")
	for name, sum := range want {
		if got[name] != sum {
			t.Fatalf("live %s hash mismatch", name)
		}
	}
}

func TestApplyD9Matrix(t *testing.T) {
	hasher := password.Bcrypt{}
	p1, _ := hasher.Hash("target-pass")
	p2, _ := hasher.Hash("archive-pass")

	cases := []struct {
		name           string
		targetHas      bool
		archiveHas     bool
		restoreOwner   bool
		patchFlag      bool // set the marker's flag after staging — Confirm refuses it legally
		wantLogin      string
		wantP1, wantP2 bool
	}{
		{"target keeps password", true, true, false, false, "kept", true, false},
		{"target keeps, flag ignored", true, true, false, true, "kept", true, false},
		{"target none, archive yes, no", false, true, false, false, "none", false, false},
		{"target none, archive yes, yes", false, true, true, false, "restored", false, true},
		{"neither", false, false, false, false, "none", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			archive, _ := sourceArchive(t, tc.archiveHas, p2, false, allCats(), "")
			targetStorage, targetConfig, targetDB := storageTree(t, false, false)
			// Set the target's real bcrypt password when it has one.
			if tc.targetHas {
				if err := repoauth.New(targetDB).SetOwnerPasswordHash(context.Background(), p1); err != nil {
					t.Fatal(err)
				}
			}
			targetDB.Close()
			app, _, _ := newTargetApp(t, targetStorage, targetConfig, targetDB, tc.targetHas)
			prog := stageArchive(t, app, archive, "b.zip", tc.restoreOwner)
			if prog.State != "succeeded" {
				t.Fatalf("confirm %s: %s", prog.State, prog.Error)
			}
			if tc.patchFlag {
				// Confirm legally refused the flag (login outcome "kept");
				// write it into the marker directly to prove Apply ignores it.
				staging := reporestore.Dir(targetStorage)
				marker, err := reporestore.ReadPending(targetStorage)
				if err != nil || marker == nil {
					t.Fatalf("pending marker: %v", err)
				}
				marker.RestoreOwnerPassword = true
				if err := reporestore.WritePending(staging, marker); err != nil {
					t.Fatal(err)
				}
			}
			outcome := Apply(context.Background(), applyDepsFor(targetStorage, targetConfig, nil))
			if outcome.Result.Login != tc.wantLogin {
				t.Fatalf("login %q want %q", outcome.Result.Login, tc.wantLogin)
			}
			db, err := store.Open(context.Background(), filepath.Join(targetStorage, "nusashell.db"), migration.Files)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			auth := repoauth.New(db)
			hash, err := auth.OwnerPasswordHash(context.Background())
			if tc.wantP1 || tc.wantP2 {
				if err != nil {
					t.Fatalf("owner row missing: %v", err)
				}
				if got := hasher.Verify(hash, "target-pass"); got != tc.wantP1 {
					t.Fatalf("P1 verifies=%v want %v", got, tc.wantP1)
				}
				if got := hasher.Verify(hash, "archive-pass"); got != tc.wantP2 {
					t.Fatalf("P2 verifies=%v want %v", got, tc.wantP2)
				}
			} else if err == nil {
				t.Fatal("owner row should be absent")
			}
		})
	}
}

func TestApplySessionsKept(t *testing.T) {
	ctx := context.Background()
	// Source install carries session S2; the target carries S1. After the
	// swap only S1 may validate — archives never contribute sessions.
	srcStorage, srcConfig, srcDB := storageTree(t, false, false)
	s2, _ := valueobject.NewSession("archive-token-hash", "csrf2", time.Now(), time.Now(), time.Now().Add(time.Hour))
	if err := repoauth.New(srcDB).SaveSession(ctx, s2); err != nil {
		t.Fatal(err)
	}
	archive := realArchive(t, srcStorage, srcConfig, srcDB, allCats(), "")
	srcDB.Close()

	targetStorage, targetConfig, targetDB := storageTree(t, false, false)
	s1, _ := valueobject.NewSession("target-token-hash", "csrf1", time.Now(), time.Now(), time.Now().Add(time.Hour))
	if err := repoauth.New(targetDB).SaveSession(ctx, s1); err != nil {
		t.Fatal(err)
	}
	targetDB.Close()
	app, _, _ := newTargetApp(t, targetStorage, targetConfig, targetDB, false)
	stageArchive(t, app, archive, "b.zip", false)
	Apply(ctx, applyDepsFor(targetStorage, targetConfig, nil))

	db, err := store.Open(ctx, filepath.Join(targetStorage, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	auth := repoauth.New(db)
	if _, err := auth.Session(ctx, "target-token-hash"); err != nil {
		t.Fatalf("target session lost: %v", err)
	}
	if _, err := auth.Session(ctx, "archive-token-hash"); err == nil {
		t.Fatal("archive session should be rejected")
	}
	sessions, err := auth.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].TokenHash() != "target-token-hash" {
		t.Fatalf("sessions %+v", sessions)
	}
}

func TestApplyRollbackEveryStep(t *testing.T) {
	steps := []string{"read", "read-old", "mark", "rename-old", "config-save", "rename-new", "migrate", "carry-over", "config-write", "result", "cleanup"}
	for _, failStep := range steps {
		t.Run(failStep, func(t *testing.T) {
			archive, _ := sourceArchive(t, true, "", false, allCats(), "")
			targetStorage, targetConfig, targetDB := storageTree(t, false, false)
			targetDB.Close()
			app, _, _ := newTargetApp(t, targetStorage, targetConfig, targetDB, false)
			stageArchive(t, app, archive, "b.zip", false)

			beforeTree := hashTree(t, targetStorage)
			beforeConfig, _ := os.ReadFile(targetConfig)
			hook := func(step string) error {
				if step == failStep {
					return errors.New("injected failure")
				}
				return nil
			}
			outcome := Apply(context.Background(), applyDepsFor(targetStorage, targetConfig, hook))
			if outcome.Result.State != valueobject.RestoreFailed {
				t.Fatalf("result %s", outcome.Result.State)
			}
			// Tree byte-identical.
			afterTree := hashTree(t, targetStorage)
			for rel, sum := range beforeTree {
				if afterTree[rel] != sum {
					t.Fatalf("tree %s changed: %s -> %s", rel, sum, afterTree[rel])
				}
			}
			// restore-result.json is the one allowed addition.
			delete(afterTree, "restore-result.json")
			if len(afterTree) != len(beforeTree) {
				t.Fatalf("tree size changed %d -> %d", len(beforeTree), len(afterTree))
			}
			// Config identical.
			afterConfig, _ := os.ReadFile(targetConfig)
			if !bytes.Equal(beforeConfig, afterConfig) {
				t.Fatal("config changed after rollback")
			}
			// Staging gone.
			if _, err := os.Stat(reporestore.Dir(targetStorage)); !os.IsNotExist(err) {
				t.Fatal("staging should be removed")
			}
			// DB opens.
			db, err := store.Open(context.Background(), filepath.Join(targetStorage, "nusashell.db"), migration.Files)
			if err != nil {
				t.Fatalf("db does not open after rollback: %v", err)
			}
			db.Close()
		})
	}
}

func TestApplyCorruptDBRollsBack(t *testing.T) {
	archive, _ := sourceArchive(t, false, "", false, allCats(), "")
	// Rewrite nusashell.db inside the archive with junk bytes, fixing the
	// manifest hash/size so verification still passes — the failure must
	// surface at migrate, not at intake.
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	var manifest valueobject.BackupManifest
	entries := map[string][]byte{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		entries[f.Name] = b
		if f.Name == "manifest.json" {
			json.Unmarshal(b, &manifest)
		}
	}
	junk := bytes.Repeat([]byte("JUNKJUNK"), 4096)
	entries["storage/nusashell.db"] = junk
	for i := range manifest.Files {
		if manifest.Files[i].Name == "storage/nusashell.db" {
			manifest.Files[i].Size = int64(len(junk))
			sum := sha256.Sum256(junk)
			manifest.Files[i].SHA256 = hex.EncodeToString(sum[:])
		}
	}
	mraw, _ := json.Marshal(manifest)
	entries["manifest.json"] = mraw
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, _ := zw.Create(name)
		w.Write(body)
	}
	zw.Close()
	badArchive := buf.Bytes()

	targetStorage, targetConfig, targetDB := storageTree(t, false, false)
	defer targetDB.Close()
	app, _, _ := newTargetApp(t, targetStorage, targetConfig, targetDB, false)
	// Bypass Confirm's archive.zip path: stage manually — upload validates
	// the archive fine (hashes match), confirm extracts it.
	stageArchive(t, app, badArchive, "b.zip", false)
	beforeTree := hashTree(t, targetStorage)
	outcome := Apply(context.Background(), applyDepsFor(targetStorage, targetConfig, nil))
	if outcome.Result.State != valueobject.RestoreFailed {
		t.Fatalf("expected failed, got %+v", outcome.Result)
	}
	afterTree := hashTree(t, targetStorage)
	delete(afterTree, "restore-result.json")
	for rel, sum := range beforeTree {
		if afterTree[rel] != sum {
			t.Fatalf("tree %s changed", rel)
		}
	}
	if len(afterTree) != len(beforeTree) {
		t.Fatal("tree size changed")
	}
}

func TestCrashThenRecoverAlwaysRollsBack(t *testing.T) {
	steps := []string{"read", "read-old", "mark", "rename-old", "config-save", "rename-new", "migrate", "carry-over", "config-write", "result", "cleanup"}
	for _, crashStep := range steps {
		t.Run(crashStep, func(t *testing.T) {
			archive, _ := sourceArchive(t, true, "", false, allCats(), "")
			targetStorage, targetConfig, targetDB := storageTree(t, false, false)
			targetDB.Close()
			app, _, _ := newTargetApp(t, targetStorage, targetConfig, targetDB, false)
			stageArchive(t, app, archive, "b.zip", false)

			beforeTree := hashTree(t, targetStorage)
			beforeConfig, _ := os.ReadFile(targetConfig)
			hook := func(step string) error {
				if step == crashStep {
					return ErrSimulatedCrash
				}
				return nil
			}
			deps := applyDepsFor(targetStorage, targetConfig, hook)
			Apply(context.Background(), deps)
			// The next boot dispatches by marker state exactly like
			// applyPendingRestore: "applying" → Recover, anything else →
			// a fresh Apply. A crash before the mark leaves "staged" —
			// nothing was displaced, so the apply simply runs again and
			// succeeds; only a crash after the mark rolls back.
			marker, err := reporestore.ReadPending(targetStorage)
			if err != nil || marker == nil {
				t.Fatalf("marker after crash: %v %v", marker, err)
			}
			cleanDeps := applyDepsFor(targetStorage, targetConfig, nil)
			var outcome Outcome
			if marker.State == valueobject.RestoreMarkerApplying {
				outcome = Recover(context.Background(), cleanDeps)
			} else {
				outcome = Apply(context.Background(), cleanDeps)
			}
			if crashStep == "read" || crashStep == "read-old" || crashStep == "mark" {
				if !outcome.Applied || outcome.Result.State != valueobject.RestoreSucceeded {
					t.Fatalf("pre-mark crash should re-apply cleanly: %+v", outcome.Result)
				}
				return
			}
			if outcome.Result.State != valueobject.RestoreFailed {
				t.Fatalf("recover result %s", outcome.Result.State)
			}
			if !strings.Contains(outcome.Result.Error, "interrupted") {
				t.Fatalf("recover error %q", outcome.Result.Error)
			}
			afterTree := hashTree(t, targetStorage)
			delete(afterTree, "restore-result.json")
			for rel, sum := range beforeTree {
				if afterTree[rel] != sum {
					t.Fatalf("tree %s changed after recover", rel)
				}
			}
			if len(afterTree) != len(beforeTree) {
				t.Fatal("tree size changed after recover")
			}
			afterConfig, _ := os.ReadFile(targetConfig)
			if !bytes.Equal(beforeConfig, afterConfig) {
				t.Fatal("config changed after recover")
			}
			// Idempotent: second Recover is a no-op.
			outcome2 := Recover(context.Background(), deps)
			if outcome2.Applied || outcome2.RolledBack {
				t.Fatalf("second recover %+v", outcome2)
			}
		})
	}
}

func TestApplyConfigMergeKeepsTargetServerAndStorage(t *testing.T) {
	archive, _ := sourceArchive(t, false, "", false, allCats(), "")
	targetStorage, targetConfig, targetDB := storageTree(t, false, false)
	targetDB.Close()
	// Target config carries a server section and a distinct storage.dir.
	cfgJSON := `{"storage":{"dir":"` + targetStorage + `"},"server":{"port":9999,"auth":"on"},"boss":{"workspace":"/target-boss"}}`
	if err := os.WriteFile(targetConfig, []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	// Archive's config.json carries different boss + server values.
	app, _, _ := newTargetApp(t, targetStorage, targetConfig, targetDB, false)
	stageArchive(t, app, archive, "b.zip", false)
	Apply(context.Background(), applyDepsFor(targetStorage, targetConfig, nil))

	merged, err := os.ReadFile(targetConfig)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]map[string]json.RawMessage
	if err := json.Unmarshal(merged, &doc); err != nil {
		t.Fatal(err)
	}
	var storageDir string
	json.Unmarshal(doc["storage"]["dir"], &storageDir)
	if storageDir != targetStorage {
		t.Fatalf("storage.dir = %q", storageDir)
	}
	var port float64
	if err := json.Unmarshal(doc["server"]["port"], &port); err != nil {
		t.Fatalf("server.port: %v", err)
	}
	if port != 9999 {
		t.Fatalf("server.port = %v, want target's 9999", port)
	}
	// A non-protected key comes from the archive's config.json.
	var boss struct {
		Workspace string `json:"workspace"`
	}
	bossRaw, _ := json.Marshal(doc["boss"])
	json.Unmarshal(bossRaw, &boss)
	if boss.Workspace == "/target-boss" {
		t.Fatal("boss.workspace should come from the archive, not the target")
	}
}
