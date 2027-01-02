package repoconversation

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

func TestRoomIDs(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	if err := repo.Save(t.Context(), newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), newConv(t, "c2")); err != nil {
		t.Fatal(err)
	}
	ids, err := repo.RoomIDs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(ids, "c1") || !slices.Contains(ids, "c2") || len(ids) != 2 {
		t.Fatalf("RoomIDs = %v", ids)
	}
}

func TestSnapshotRoom(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	repo := NewConversationRepository(root)
	if err := repo.Save(ctx, newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	appendMsgs(t, repo, "c1", "one", "two")
	if err := repo.BeginReplyStream(ctx, "c1", streamTestHead(), textPieces("watched")); err != nil {
		t.Fatal(err)
	}

	// A spilled tool-output file is room content and must come along.
	toolOut, err := NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := toolOut.Keep(ctx, "c1", "call-1", "image/png", []byte("png-bytes")); err != nil {
		t.Fatal(err)
	}
	spillEntries, err := os.ReadDir(filepath.Join(root, "c1", toolOutputDir))
	if err != nil || len(spillEntries) != 1 {
		t.Fatalf("tool-output dir: %v, %d entries", err, len(spillEntries))
	}
	toolFile := filepath.Join(root, "c1", toolOutputDir, spillEntries[0].Name())

	// Store debris at the room root: the lock name, a staged rewrite
	// payload, a parked segment, an atomic-write temp, a partial. None of
	// it is room content.
	convDir := filepath.Join(root, "c1")
	for name, body := range map[string]string{
		".lock":                "debris",
		"active.jsonl.rewrite": "debris",
		"0.jsonl.rewrite-old":  "debris",
		"meta.json.tmp-12345":  "debris",
		"pending.part":         "debris",
	} {
		if err := os.WriteFile(filepath.Join(convDir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	snapParent := t.TempDir()
	dst := filepath.Join(snapParent, "c1")
	if err := repo.SnapshotRoom(ctx, "c1", dst); err != nil {
		t.Fatalf("SnapshotRoom: %v", err)
	}

	// The copy holds the room's records and the spilled file…
	for _, rel := range []string{metaFile, activeFile} {
		if _, err := os.Stat(filepath.Join(dst, rel)); err != nil {
			t.Fatalf("snapshot missing %s: %v", rel, err)
		}
	}
	got, err := os.ReadFile(toolFile)
	if err != nil {
		t.Fatalf("tool output source: %v", err)
	}
	copied, err := os.ReadFile(filepath.Join(dst, toolOutputDir, spillEntries[0].Name()))
	if err != nil {
		t.Fatalf("snapshot missing tool-output file: %v", err)
	}
	if string(copied) != string(got) {
		t.Fatal("tool-output copy differs")
	}
	// …and none of the debris.
	for _, name := range []string{".lock", "active.jsonl.rewrite", "0.jsonl.rewrite-old", "meta.json.tmp-12345", "pending.part"} {
		if _, err := os.Stat(filepath.Join(dst, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("debris %q copied into snapshot", name)
		}
	}

	// The copy is a state the store itself loads: a fresh repository over
	// the snapshot parent reads the room back whole.
	snapRepo := NewConversationRepository(snapParent)
	loaded, err := snapRepo.Load(ctx, "c1")
	if err != nil {
		t.Fatalf("snapshot Load: %v", err)
	}
	if n := len(loaded.Messages()); n != 2 {
		t.Fatalf("snapshot holds %d messages, want 2", n)
	}
	streams, err := snapRepo.OpenReplyStreams(ctx, "c1")
	if err != nil {
		t.Fatalf("snapshot open streams: %v", err)
	}
	if len(streams) != 1 || len(streams[0].Pieces) != 1 || streams[0].Pieces[0].Part.Text != "watched" {
		t.Fatalf("snapshot open streams = %+v", streams)
	}
}

func TestSnapshotRoomConcurrentAppends(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	repo := NewConversationRepository(root)
	if err := repo.Save(ctx, newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	appendMsgs(t, repo, "c1", "seed-0", "seed-1")

	// One writer appends for the whole test; snapshots interleave under
	// the same store lock, so each copy is a consistent prefix of the
	// stream — meta and active.jsonl can never disagree.
	stop := make(chan struct{})
	writerDone := make(chan struct{})
	var committed atomic.Int64
	go func() {
		defer close(writerDone)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			m, err := entity.NewMessage(enum.RoleUser, "w-"+strconv.Itoa(i))
			if err != nil {
				return
			}
			if _, err := repo.AppendMessage(ctx, "c1", m); err == nil {
				committed.Add(1)
			}
		}
	}()
	defer func() {
		close(stop)
		<-writerDone
		if committed.Load() == 0 {
			t.Error("writer never committed — the concurrency premise is untested")
		}
	}()

	snapRoot := t.TempDir()
	for i := range 10 {
		base := filepath.Join(snapRoot, strconv.Itoa(i))
		dst := filepath.Join(base, "c1")
		if err := repo.SnapshotRoom(ctx, "c1", dst); err != nil {
			t.Fatalf("SnapshotRoom #%d: %v", i, err)
		}
		snapRepo := NewConversationRepository(base)
		loaded, err := snapRepo.Load(ctx, "c1")
		if err != nil {
			t.Fatalf("snapshot %d Load: %v", i, err)
		}
		msgs := loaded.Messages()
		if len(msgs) < 2 {
			t.Fatalf("snapshot %d holds %d messages", i, len(msgs))
		}
		if msgs[0].Content() != "seed-0" || msgs[1].Content() != "seed-1" {
			t.Fatalf("snapshot %d prefix = %q, %q", i, msgs[0].Content(), msgs[1].Content())
		}
		// Every appended message after the seeds must be the next in
		// sequence: a torn or reordered copy fails here even when Load
		// accepts the files.
		for k, m := range msgs[2:] {
			if want := "w-" + strconv.Itoa(k); m.Content() != want {
				t.Fatalf("snapshot %d message %d = %q, want %q", i, k+2, m.Content(), want)
			}
		}
	}
}

func TestSnapshotRoomRefusals(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	repo := NewConversationRepository(root)
	if err := repo.Save(ctx, newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}

	if err := repo.SnapshotRoom(ctx, "ghost", filepath.Join(t.TempDir(), "g")); !errors.Is(err, drepo.ErrRoomGone) {
		t.Fatalf("unknown room = %v, want ErrRoomGone", err)
	}
	// A directory that holds files but no meta.json is not a room — the
	// same rule List applies.
	bare := filepath.Join(root, "bare")
	if err := os.MkdirAll(bare, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bare, "active.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := repo.SnapshotRoom(ctx, "bare", filepath.Join(t.TempDir(), "b")); !errors.Is(err, drepo.ErrRoomGone) {
		t.Fatalf("meta-less directory = %v, want ErrRoomGone", err)
	}
	if err := repo.SnapshotRoom(ctx, "../escape", filepath.Join(t.TempDir(), "e")); err == nil {
		t.Fatal("SnapshotRoom accepted an invalid id")
	}
}

// A snapshot taken while the room is being deleted reports ErrRoomGone,
// not a partial copy: the store lock serializes the two.
func TestSnapshotRoomAfterDelete(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	repo := NewConversationRepository(root)
	if err := repo.Save(ctx, newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	appendMsgs(t, repo, "c1", "one")
	if err := repo.Delete(ctx, "c1"); err != nil {
		t.Fatal(err)
	}
	if err := repo.SnapshotRoom(ctx, "c1", filepath.Join(t.TempDir(), "gone")); !errors.Is(err, drepo.ErrRoomGone) {
		t.Fatalf("deleted room = %v, want ErrRoomGone", err)
	}
}
