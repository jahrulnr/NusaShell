package restore

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	appbackup "github.com/jahrulnr/nusashell/application/backup"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	backup "github.com/jahrulnr/nusashell/infrastructure/repository/backup"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repofilemigration "github.com/jahrulnr/nusashell/infrastructure/repository/filemigration"
	repoleaderboard "github.com/jahrulnr/nusashell/infrastructure/repository/leaderboard"
	repoplugin "github.com/jahrulnr/nusashell/infrastructure/repository/plugin"
	project "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// releasedWorkerMetaFor is a 0.2.1 worker room's meta.json for the given id
// (the field set git show 0.2.1:infrastructure/repository/conversation/record.go
// wrote), cut mid-turn with autoContinue on.
func releasedWorkerMetaFor(id string) string {
	return `{"id":"` + id + `","title":"Released worker","providerId":"gw1","modelId":"m1",` +
		`"workerOf":"c_alpha","workerGroup":"audit","workerEnvelope":"read","workerNotify":true,` +
		`"environment":"local","usage":{"inputTokens":5,"cacheReadTokens":0,"cacheWriteTokens":0,"outputTokens":2},` +
		`"messageCount":1,"activeCount":1,"sealedSegments":0,` +
		`"createdAt":"2026-12-20T10:00:00Z","updatedAt":"2026-12-20T10:01:00Z",` +
		`"terminal":"interrupted","interruption":{"cause":"restart","at":"2026-12-20T10:05:00Z"},"autoContinue":"on"}`
}

const releasedWorkerLine = `{"type":"message","data":{"id":"m_w1","role":"assistant","content":"cut mid task","createdAt":"2026-12-20T10:00:30Z"}}` + "\n"

// workerArchiveSnapshotter puts a released worker-shaped room where the
// backup's own snapshotter would (the fixture's fakeSnapshotter writes only
// stubs, so this is how an install holding a 0.2.1 worker room archives).
type workerArchiveSnapshotter struct{}

func (workerArchiveSnapshotter) RoomIDs(context.Context) ([]string, error) {
	return []string{"c_alpha", "c_beta", "c_gamma"}, nil
}

func (workerArchiveSnapshotter) SnapshotRoom(_ context.Context, id, dst string) error {
	if err := os.MkdirAll(filepath.Join(dst, "tool-output"), 0o700); err != nil {
		return err
	}
	meta := `{"id":"` + id + `"}`
	history := `{"type":"msg"}` + "\n"
	if id == "c_gamma" {
		meta, history = releasedWorkerMetaFor(id), releasedWorkerLine
	}
	if err := os.WriteFile(filepath.Join(dst, "meta.json"), []byte(meta), 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dst, "active.jsonl"), []byte(history), 0o600)
}

// workerArchive builds a replace archive whose one room is a 0.2.1 worker
// room, with the archive database's ledger at the 0.2.1 state.
func workerArchive(t *testing.T) []byte {
	t.Helper()
	srcStorage, srcConfig, srcDB := storageTree(t, false, false)
	for v, name := range []string{"injection_to_reminder", "steer_part_identity", "agent_options_map_to_list", "browser_recording_takeout", "leaderboard_rekey"} {
		if _, err := srcDB.ExecContext(context.Background(),
			`INSERT INTO file_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
			v+1, name, "2026-12-20T00:00:00Z"); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TMPDIR", t.TempDir())
	src := backup.NewSource(backup.SourceConfig{
		StorageDir: srcStorage, ConfigPath: srcConfig, Rooms: workerArchiveSnapshotter{},
		Domains: &backup.DomainSources{Projects: project.New(srcDB)},
	})
	b := appbackup.New(appbackup.Deps{
		Source: src, Threads: fakeThreads{}, AppVersion: "test", Lifetime: context.Background(),
	})
	if _, err := b.Start(appbackup.Request{Categories: allCats(), Password: ""}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		p := b.Progress()
		if p.State == appbackup.StateSucceeded {
			break
		}
		if p.State == appbackup.StateFailed || p.State == appbackup.StateCanceled {
			t.Fatalf("backup %s: %s", p.State, p.Error)
		}
		if time.Now().After(deadline) {
			t.Fatal("backup did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
	d, err := b.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Done()
	raw, err := io.ReadAll(d.File)
	if err != nil {
		t.Fatal(err)
	}
	srcDB.Close()
	return raw
}

// composeSteps is the merged file-migration list the serve boot runs after
// the storage lease: every store's steps, ordered by version.
func composeSteps() []repofilemigration.Step {
	steps := append(repoconversation.FileMigrationSteps(), repoleaderboard.FileMigrationSteps()...)
	steps = append(steps, repoplugin.FileMigrationSteps()...)
	sort.Slice(steps, func(i, j int) bool { return steps[i].Version < steps[j].Version })
	return steps
}

// A 0.2.1 archive applied with replace is followed, in the same boot, by the
// server's file steps over the restored tree: the archived worker room is
// converted into an ordinary thread, its history kept, autoContinue off, and
// the ledger records step 8.
func TestRestoreReplaceConvertsReleasedWorkerRoom(t *testing.T) {
	archive := workerArchive(t)
	targetStorage, targetConfig, targetDB := storageTree(t, false, false)
	targetDB.Close()
	app, _, _ := newTargetApp(t, targetStorage, targetConfig, nil, false)
	prog := stageArchive(t, app, archive, "worker.zip", false)
	if prog.State != "succeeded" {
		t.Fatalf("confirm %s: %s", prog.State, prog.Error)
	}
	outcome := Apply(context.Background(), applyDepsFor(targetStorage, targetConfig, nil))
	if !outcome.Applied || outcome.RolledBack || outcome.Result.State != valueobject.RestoreSucceeded {
		t.Fatalf("outcome %+v", outcome)
	}

	// The same boot's compose runs the file steps over the restored db.
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(targetStorage, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := repofilemigration.Run(ctx, db, targetStorage, composeSteps()); err != nil {
		t.Fatal(err)
	}
	var ledgerName string
	if err := db.QueryRowContext(ctx, `SELECT name FROM file_migrations WHERE version = 8`).Scan(&ledgerName); err != nil || ledgerName != "worker_takeout" {
		t.Fatalf("ledger row 8 = %q (%v), want worker_takeout", ledgerName, err)
	}

	roomDir := filepath.Join(targetStorage, "conversations", "c_gamma")
	meta, err := os.ReadFile(filepath.Join(roomDir, "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(meta), "workerOf") || strings.Contains(string(meta), "workerEnvelope") || strings.Contains(string(meta), "workerGroup") || strings.Contains(string(meta), "workerNotify") {
		t.Fatalf("restored worker room still carries worker keys: %s", meta)
	}
	if !strings.Contains(string(meta), `"autoContinue":"off"`) {
		t.Fatalf("restored worker room autoContinue not off: %s", meta)
	}
	if history, err := os.ReadFile(filepath.Join(roomDir, "active.jsonl")); err != nil || string(history) != releasedWorkerLine {
		t.Fatalf("restored worker history = %q (%v), want it untouched", history, err)
	}
	if backup, err := os.ReadFile(filepath.Join(targetStorage, "backups", "file-migrations", "8_worker_takeout", "c_gamma", "meta.json")); err != nil || string(backup) != releasedWorkerMetaFor("c_gamma") {
		t.Fatalf("backup = %q (%v), want the archived worker record", backup, err)
	}
	repo := repoconversation.NewConversationRepository(filepath.Join(targetStorage, "conversations"))
	conv, err := repo.Load(ctx, "c_gamma")
	if err != nil {
		t.Fatalf("restored room does not load: %v", err)
	}
	if conv.AutoContinue() != enum.AutoContinueOff || len(conv.Messages()) != 1 || conv.Messages()[0].Content() != "cut mid task" {
		t.Fatalf("restored room = autoContinue %q messages %d", conv.AutoContinue(), len(conv.Messages()))
	}
}

// Extend merges rooms into an install whose ledger already names every step,
// so the next boot skips them. The apply itself converts what it takes from an
// older archive: a released worker room arrives as an ordinary thread that
// does not start a turn by itself.
func TestRestoreExtendConvertsReleasedWorkerRoom(t *testing.T) {
	storage := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(storage, 0o700); err != nil {
		t.Fatal(err)
	}
	const roomID = "c_old_w"
	stageExtend(t, storage, map[string]string{
		"conversations/" + roomID + "/meta.json":    releasedWorkerMetaFor(roomID),
		"conversations/" + roomID + "/active.jsonl": releasedWorkerLine,
	}, []valueobject.BackupCategory{valueobject.BackupChats}, nil)
	ctx := context.Background()
	outcome := ApplyExtend(ctx, extendDepsFor(storage, nil, fixedNow(), nil))
	if !outcome.Applied {
		t.Fatalf("extend outcome %+v result %+v", outcome, outcome.Result)
	}

	roomDir := filepath.Join(storage, "conversations", roomID)
	meta, err := os.ReadFile(filepath.Join(roomDir, "meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(meta), `"worker`) || !strings.Contains(string(meta), `"autoContinue":"off"`) {
		t.Fatalf("extended worker room not converted: %s", meta)
	}
	if history, err := os.ReadFile(filepath.Join(roomDir, "active.jsonl")); err != nil || string(history) != releasedWorkerLine {
		t.Fatalf("extended worker history = %q (%v), want it untouched", history, err)
	}
	conv, err := repoconversation.NewConversationRepository(filepath.Join(storage, "conversations")).Load(ctx, roomID)
	if err != nil {
		t.Fatalf("extended room does not load: %v", err)
	}
	if conv.AutoContinue() != enum.AutoContinueOff || len(conv.Messages()) != 1 || conv.Messages()[0].Content() != "cut mid task" {
		t.Fatalf("extended room = autoContinue %q messages %d", conv.AutoContinue(), len(conv.Messages()))
	}
}
