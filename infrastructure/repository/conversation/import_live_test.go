package repoconversation

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// liveImportVersion reads the incarnation a preview would have captured:
// generation minted if the room predates it, then the stored record's
// timestamps and count.
func liveImportVersion(t *testing.T, repo *ConversationRepository, id string) *drepo.RoomImportVersion {
	t.Helper()
	if _, err := repo.RoomGeneration(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	m, err := repo.readMeta(id)
	if err != nil {
		t.Fatal(err)
	}
	return &drepo.RoomImportVersion{
		Generation: m.Generation, CreatedAt: m.CreatedAt,
		UpdatedAt: m.UpdatedAt, MessageCount: m.MessageCount,
	}
}

func importStatus(t *testing.T, err error) (int, string) {
	t.Helper()
	ae := apperror.As(err)
	if ae == nil {
		t.Fatalf("error is not an app error: %v", err)
	}
	return ae.StatusCode(), ae.Code()
}

func TestImportLiveCreatesAndReopens(t *testing.T) {
	repo := newRepo(t).(*ConversationRepository)
	at := time.UnixMilli(1700000000201).UTC()
	messages := []entity.Message{
		testMessage(t, "m_one", "user", "hello", at),
		testMessage(t, "m_two", "assistant", "world", at.Add(time.Second)),
	}
	room := testRoom("c_live_new1", messages)
	if err := repo.ImportLive(t.Context(), room, nil); err != nil {
		t.Fatalf("ImportLive create: %v", err)
	}

	info, err := repo.Info(t.Context(), room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if info.MessageCount != 2 || info.Generation == "" {
		t.Fatalf("created room info = %+v", info)
	}
	msgs, err := repo.LoadAt(t.Context(), room.ID, 0, 0)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("LoadAt = %d messages, %v", len(msgs), err)
	}
	if !msgs[0].CreatedAt().Equal(at) || !msgs[1].CreatedAt().Equal(at.Add(time.Second)) {
		t.Fatalf("message times not preserved: %v %v", msgs[0].CreatedAt(), msgs[1].CreatedAt())
	}

	// A fresh repository on the same directory sees the same incarnation —
	// the generation is durable, not process state.
	reopened := NewConversationRepository(repo.path)
	again, err := reopened.Info(t.Context(), room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Generation != info.Generation {
		t.Fatalf("reopened generation = %q, want %q", again.Generation, info.Generation)
	}
}

func TestImportLiveOverwriteMatchingVersion(t *testing.T) {
	repo := newRepo(t).(*ConversationRepository)
	oldAt := time.UnixMilli(1700000000201).UTC()
	oldMsgs := []entity.Message{testMessage(t, "m_old", "user", "before", oldAt)}
	if err := repo.Import(t.Context(), testRoom("c_live_ovw1", oldMsgs)); err != nil {
		t.Fatal(err)
	}
	version := liveImportVersion(t, repo, "c_live_ovw1")

	newMsgs := []entity.Message{
		testMessage(t, "m_new1", "user", "after", oldAt.Add(time.Hour)),
		testMessage(t, "m_new2", "assistant", "reply", oldAt.Add(time.Hour+time.Second)),
	}
	room := testRoom("c_live_ovw1", newMsgs)
	room.Title = "Replaced"
	if err := repo.ImportLive(t.Context(), room, version); err != nil {
		t.Fatalf("ImportLive overwrite: %v", err)
	}

	info, err := repo.Info(t.Context(), room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if info.Title != "Replaced" || info.MessageCount != 2 {
		t.Fatalf("overwritten room = %+v", info)
	}
	if info.Generation == version.Generation {
		t.Fatal("overwrite must mint a fresh generation, not reuse the old one")
	}
	msgs, err := repo.LoadAt(t.Context(), room.ID, 0, 0)
	if err != nil || len(msgs) != 2 || msgs[0].ID() != "m_new1" {
		t.Fatalf("overwritten history = %d messages, %v", len(msgs), err)
	}
	if leftovers := stagingEntries(t, repo, room.ID); len(leftovers) != 0 {
		t.Fatalf("staging leftovers after overwrite: %v", leftovers)
	}
}

func TestImportLiveRefusesStaleAndOccupied(t *testing.T) {
	repo := newRepo(t).(*ConversationRepository)
	msgs := []entity.Message{testMessage(t, "m_one", "user", "hi", time.Now())}
	if err := repo.Import(t.Context(), testRoom("c_live_stale", msgs)); err != nil {
		t.Fatal(err)
	}
	version := liveImportVersion(t, repo, "c_live_stale")
	digestBefore, err := repo.ImportDigest(t.Context(), "c_live_stale")
	if err != nil {
		t.Fatal(err)
	}

	room := testRoom("c_live_stale", msgs)

	// A version whose count no longer matches is stale.
	wrong := *version
	wrong.MessageCount++
	if _, code := importStatus(t, repo.ImportLive(t.Context(), room, &wrong)); code != "conversation_import_stale" {
		t.Fatalf("count mismatch code = %q", code)
	}
	// A version for a room that does not exist is stale, not not-found.
	absent := *version
	if _, code := importStatus(t, repo.ImportLive(t.Context(), testRoom("c_live_absent", msgs), &absent)); code != "conversation_import_stale" {
		t.Fatalf("absent expected room code = %q", code)
	}
	// A free-id claim on a taken id is stale and changes nothing.
	if _, code := importStatus(t, repo.ImportLive(t.Context(), room, nil)); code != "conversation_import_stale" {
		t.Fatalf("occupied id code = %q", code)
	}

	digestAfter, err := repo.ImportDigest(t.Context(), "c_live_stale")
	if err != nil {
		t.Fatal(err)
	}
	if digestBefore != digestAfter {
		t.Fatal("refused imports must leave the stored room byte-identical")
	}
}

func TestImportLiveRejectsBadInput(t *testing.T) {
	repo := newRepo(t).(*ConversationRepository)
	msgs := []entity.Message{testMessage(t, "m_one", "user", "hi", time.Now())}

	if status, _ := importStatus(t, repo.ImportLive(t.Context(), testRoom("../escape", msgs), nil)); status != 400 {
		t.Fatalf("unsafe id status = %d", status)
	}
	bad := testRoom("c_live_badlabel", msgs)
	bad.Label = "bad_label!"
	if status, _ := importStatus(t, repo.ImportLive(t.Context(), bad, nil)); status != 400 {
		t.Fatalf("invalid label status = %d", status)
	}
}

func TestImportLiveRefusesNonDirectoryName(t *testing.T) {
	repo := newRepo(t).(*ConversationRepository)
	if err := os.MkdirAll(repo.path, 0o700); err != nil {
		t.Fatal(err)
	}
	occupied := repo.convDir("c_live_file1")
	if err := os.WriteFile(occupied, []byte("not a room"), 0o600); err != nil {
		t.Fatal(err)
	}
	msgs := []entity.Message{testMessage(t, "m_one", "user", "hi", time.Now())}
	room := testRoom("c_live_file1", msgs)

	if _, code := importStatus(t, repo.ImportLive(t.Context(), room, nil)); code != "conversation_import_stale" {
		t.Fatalf("non-dir occupant code = %q", code)
	}
	version := &drepo.RoomImportVersion{}
	if _, code := importStatus(t, repo.ImportLive(t.Context(), room, version)); code != "conversation_import_stale" {
		t.Fatalf("non-dir occupant with expected code = %q", code)
	}
	raw, err := os.ReadFile(occupied)
	if err != nil || string(raw) != "not a room" {
		t.Fatalf("non-dir occupant changed: %q %v", raw, err)
	}
}

// A room that belongs to a live worker role is never replaced, whatever
// version the caller holds.
func TestImportLiveProtectsWorkerRooms(t *testing.T) {
	for _, field := range []string{"resident", "watchOf", "reviewOf", "workerOf", "sidekickOf", "build"} {
		t.Run(field, func(t *testing.T) {
			repo := newRepo(t).(*ConversationRepository)
			id := "c_live_" + field
			dir := repo.convDir(id)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			m := metaRecord{
				ID: id, Environment: "local",
				CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
			}
			switch field {
			case "resident":
				m.Resident = true
			case "watchOf":
				m.WatchOf = "w1"
			case "reviewOf":
				m.ReviewOf = "r1"
			case "workerOf":
				m.WorkerOf = "w1"
			case "sidekickOf":
				m.SidekickOf = "s1"
			case "build":
				m.Build = &skillBuildRecord{Source: "owner"}
			}
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, metaFile), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, activeFile), nil, 0o600); err != nil {
				t.Fatal(err)
			}

			version := liveImportVersion(t, repo, id)
			msgs := []entity.Message{testMessage(t, "m_one", "user", "hi", time.Now())}
			room := testRoom(id, msgs)
			if _, code := importStatus(t, repo.ImportLive(t.Context(), room, version)); code != "conversation_import_protected" {
				t.Fatalf("%s room code = %q", field, code)
			}
		})
	}
}

func TestImportLivePublishFailureRestoresOldRoom(t *testing.T) {
	repo := newRepo(t).(*ConversationRepository)
	msgs := []entity.Message{testMessage(t, "m_one", "user", "before", time.Now())}
	if err := repo.Import(t.Context(), testRoom("c_live_pubfail", msgs)); err != nil {
		t.Fatal(err)
	}
	version := liveImportVersion(t, repo, "c_live_pubfail")
	digestBefore, err := repo.ImportDigest(t.Context(), "c_live_pubfail")
	if err != nil {
		t.Fatal(err)
	}
	infoBefore, err := repo.Info(t.Context(), "c_live_pubfail")
	if err != nil {
		t.Fatal(err)
	}

	dir := repo.convDir("c_live_pubfail")
	restore := failRename(t, func(from, to string) bool {
		return strings.Contains(from, stagedMark) && to == dir
	})
	defer restore()

	room := testRoom("c_live_pubfail", []entity.Message{
		testMessage(t, "m_new", "user", "after", time.Now()),
	})
	if err := repo.ImportLive(t.Context(), room, version); err == nil {
		t.Fatal("a publish that fails must report the error")
	}

	infoAfter, err := repo.Info(t.Context(), "c_live_pubfail")
	if err != nil {
		t.Fatalf("room unreadable after failed publish: %v", err)
	}
	if infoAfter.MessageCount != infoBefore.MessageCount || infoAfter.Generation != infoBefore.Generation {
		t.Fatalf("room changed by failed publish: %+v vs %+v", infoAfter, infoBefore)
	}
	digestAfter, err := repo.ImportDigest(t.Context(), "c_live_pubfail")
	if err != nil {
		t.Fatal(err)
	}
	if digestBefore != digestAfter {
		t.Fatal("failed publish changed stored bytes")
	}
	if leftovers := stagingEntries(t, repo, "c_live_pubfail"); len(leftovers) != 0 {
		t.Fatalf("staging leftovers: %v", leftovers)
	}
}

func TestImportLiveRollbackFailureKeepsParkedAndRecovers(t *testing.T) {
	repo := newRepo(t).(*ConversationRepository)
	msgs := []entity.Message{testMessage(t, "m_one", "user", "before", time.Now())}
	if err := repo.Import(t.Context(), testRoom("c_live_rollback", msgs)); err != nil {
		t.Fatal(err)
	}
	version := liveImportVersion(t, repo, "c_live_rollback")
	infoBefore, err := repo.Info(t.Context(), "c_live_rollback")
	if err != nil {
		t.Fatal(err)
	}

	dir := repo.convDir("c_live_rollback")
	restore := failRename(t, func(from, to string) bool {
		return (strings.Contains(from, stagedMark) && to == dir) ||
			(strings.Contains(from, parkedMark) && to == dir)
	})

	room := testRoom("c_live_rollback", []entity.Message{
		testMessage(t, "m_new", "user", "after", time.Now()),
	})
	err = repo.ImportLive(t.Context(), room, version)
	restore()
	if err == nil {
		t.Fatal("a publish that cannot roll back must fail")
	}
	if !errors.Is(err, errInjectedRename) || !strings.Contains(err.Error(), "parked") {
		t.Fatalf("rollback failure not reported with both errors: %v", err)
	}
	if _, statErr := os.Lstat(dir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("room directory after failed rollback: %v", statErr)
	}
	leftovers := stagingEntries(t, repo, "c_live_rollback")
	if len(leftovers) != 1 || !strings.Contains(leftovers[0], parkedMark) {
		t.Fatalf("parked copy after failed rollback = %v", leftovers)
	}

	// The next read restores the parked old room — the failure cost the
	// import, not the history.
	infoAfter, err := repo.Info(t.Context(), "c_live_rollback")
	if err != nil {
		t.Fatalf("room not restored after failed rollback: %v", err)
	}
	if infoAfter.MessageCount != infoBefore.MessageCount || infoAfter.Generation != infoBefore.Generation {
		t.Fatalf("restored room = %+v, before %+v", infoAfter, infoBefore)
	}
}

// A create must never publish over a room a crashed swap left parked:
// recovery runs before the occupancy decision, so the free-id claim
// finds the restored room and is stale — the saved history is kept,
// not discarded by the new room's later recovery.
func TestImportLiveCreateRecoversParkedRoom(t *testing.T) {
	repo := newRepo(t).(*ConversationRepository)
	msgs := []entity.Message{testMessage(t, "m_one", "user", "before", time.Now())}
	if err := repo.Import(t.Context(), testRoom("c_live_parked", msgs)); err != nil {
		t.Fatal(err)
	}
	version := liveImportVersion(t, repo, "c_live_parked")
	digestBefore, err := repo.ImportDigest(t.Context(), "c_live_parked")
	if err != nil {
		t.Fatal(err)
	}

	// Leave the store in the state a crashed overwrite rollback leaves:
	// the name empty, the old room parked in staging.
	dir := repo.convDir("c_live_parked")
	restore := failRename(t, func(from, to string) bool {
		return (strings.Contains(from, stagedMark) && to == dir) ||
			(strings.Contains(from, parkedMark) && to == dir)
	})
	room := testRoom("c_live_parked", []entity.Message{
		testMessage(t, "m_new", "user", "after", time.Now()),
	})
	if err := repo.ImportLive(t.Context(), room, version); err == nil {
		t.Fatal("a publish that cannot roll back must fail")
	}
	restore()
	if _, statErr := os.Lstat(dir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("room directory after failed rollback: %v", statErr)
	}

	// The free-id claim is stale — and the parked room is already back.
	fresh := testRoom("c_live_parked", []entity.Message{
		testMessage(t, "m_fresh", "user", "new", time.Now()),
	})
	if _, code := importStatus(t, repo.ImportLive(t.Context(), fresh, nil)); code != "conversation_import_stale" {
		t.Fatalf("create over parked room code = %q", code)
	}
	if _, statErr := os.Lstat(dir); statErr != nil {
		t.Fatalf("room not restored by the refused create: %v", statErr)
	}
	info, err := repo.Info(t.Context(), "c_live_parked")
	if err != nil {
		t.Fatalf("room unreadable after refused create: %v", err)
	}
	if info.MessageCount != 1 || info.Generation == "" {
		t.Fatalf("restored room = %+v", info)
	}
	digestAfter, err := repo.ImportDigest(t.Context(), "c_live_parked")
	if err != nil {
		t.Fatal(err)
	}
	if digestBefore != digestAfter {
		t.Fatal("refused create changed the restored room's bytes")
	}
	if leftovers := stagingEntries(t, repo, "c_live_parked"); len(leftovers) != 0 {
		t.Fatalf("staging leftovers: %v", leftovers)
	}
}

func TestImportLiveLabelConflict(t *testing.T) {
	repo := newRepo(t).(*ConversationRepository)
	msgs := []entity.Message{testMessage(t, "m_one", "user", "hi", time.Now())}
	if err := repo.Import(t.Context(), testRoom("c_live_labela", msgs)); err != nil {
		t.Fatal(err)
	}
	b := testRoom("c_live_labelb", msgs)
	b.Label = "cat"
	if err := repo.Import(t.Context(), b); err != nil {
		t.Fatal(err)
	}

	// Taking another room's handle is a stale conflict on both paths.
	steal := testRoom("c_live_labelc", msgs)
	steal.Label = "fox"
	if _, code := importStatus(t, repo.ImportLive(t.Context(), steal, nil)); code != "conversation_import_stale" {
		t.Fatalf("create with taken label code = %q", code)
	}
	overwrite := testRoom("c_live_labelb", msgs)
	overwrite.Label = "fox"
	version := liveImportVersion(t, repo, "c_live_labelb")
	if _, code := importStatus(t, repo.ImportLive(t.Context(), overwrite, version)); code != "conversation_import_stale" {
		t.Fatalf("overwrite with taken label code = %q", code)
	}

	// Keeping the room's own handle is not a conflict.
	keep := testRoom("c_live_labelb", msgs)
	keep.Label = "cat"
	keep.Title = "Still mine"
	if err := repo.ImportLive(t.Context(), keep, version); err != nil {
		t.Fatalf("overwrite keeping own label: %v", err)
	}
}

func TestImportLiveStudioFieldsRoundTrip(t *testing.T) {
	repo := newRepo(t).(*ConversationRepository)
	opts, err := valueobject.NewMediaOptions("", map[string]any{"quality": "hd"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	params, err := valueobject.NewStudioParams("16:9", "", "", 1, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	msgs := []entity.Message{testMessage(t, "m_one", "user", "hi", time.Now())}
	room := testRoom("c_live_studio1", msgs)
	room.Studio = enum.ModelTypeVideo
	room.StudioOptions = opts
	room.StudioParams = params
	if err := repo.ImportLive(t.Context(), room, nil); err != nil {
		t.Fatal(err)
	}

	m, err := repo.readMeta(room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.Studio != "video" {
		t.Fatalf("studio = %q", m.Studio)
	}
	if m.StudioOptions == nil || m.StudioOptions.Options["quality"] != "hd" {
		t.Fatalf("studioOptions = %+v", m.StudioOptions)
	}
	if m.StudioParams == nil || m.StudioParams.AspectRatio != "16:9" || m.StudioParams.Count != 1 {
		t.Fatalf("studioParams = %+v", m.StudioParams)
	}
}
