package repoconversation

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The folder is private, a link planted at a name is replaced and never
// written through, and no name reaches outside it.
func TestHistoryFolderStaysInItsRoom(t *testing.T) {
	root := t.TempDir()
	repo, err := NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	room := filepath.Join(root, "c1")
	if err := os.MkdirAll(filepath.Join(room, toolOutputDir), 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := repo.History(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(outside, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir.Path(), "index.md")); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"index.md": "one", "files/1-1-exec.txt": "two"} {
		if err := dir.Write(name, []byte(text)); err != nil {
			t.Fatal(err)
		}
		if got, err := dir.Read(name); err != nil || string(got) != text {
			t.Fatalf("%s = %q, %v", name, got, err)
		}
		if info, err := os.Stat(filepath.Join(dir.Path(), name)); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
			t.Fatalf("%s is not private: %v, %v", name, info, err)
		}
	}
	if got, _ := os.ReadFile(outside); string(got) != "untouched" {
		t.Fatalf("a write went through the planted link: %q", got)
	}
	for _, name := range []string{"../meta.json", "files/../../meta.json", "/etc/x"} {
		if err := dir.Write(name, []byte("x")); err == nil {
			t.Fatalf("%s was written", name)
		}
	}
	names, err := dir.Names()
	slices.Sort(names)
	if err != nil || !slices.Equal(names, []string{"files/1-1-exec.txt", "index.md"}) {
		t.Fatalf("names = %v, %v", names, err)
	}

	spill := filepath.Join(room, toolOutputDir, "nusashell-exec-1.log")
	if err := os.WriteFile(spill, []byte("whole"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := dir.Kept(spill); got != "../tool-output/nusashell-exec-1.log" {
		t.Fatalf("kept = %q", got)
	}
	// A fork's calls still name the room they were copied from.
	if got := dir.Kept(filepath.Join(root, "c2", toolOutputDir, "nusashell-exec-1.log")); got != "../tool-output/nusashell-exec-1.log" {
		t.Fatalf("a fork's own copy was not found: %q", got)
	}
	for _, path := range []string{"", ".", "..", "/", outside, spill + "-gone"} {
		if got := dir.Kept(path); got != "" {
			t.Fatalf("Kept(%q) = %q, want none", path, got)
		}
	}

	if err := os.RemoveAll(dir.Path()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), dir.Path()); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.History(context.Background(), "c1"); err == nil {
		t.Fatal("a history folder that is a link was accepted")
	}
}

// An edit, a clear, a fork, a backup, and a delete each leave no copy of the
// past behind that the thread itself no longer has or owns.
func TestHistoryFolderNeverOutlivesWhatItWasWrittenFrom(t *testing.T) {
	root := t.TempDir()
	repo := NewConversationRepository(root)
	outputs, err := NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	room := func(id string) (*aggregate.Conversation, []entity.Message) {
		t.Helper()
		conv, err := aggregate.NewConversation(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.Save(ctx, conv); err != nil {
			t.Fatal(err)
		}
		var msgs []entity.Message
		for _, text := range []string{"one", "two", "three"} {
			m, err := entity.NewMessage(enum.RoleUser, text)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := repo.AppendMessage(ctx, id, m); err != nil {
				t.Fatal(err)
			}
			msgs = append(msgs, m)
		}
		dir, err := outputs.History(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if err := dir.Write("part-001.md", []byte("OLD WORDS")); err != nil {
			t.Fatal(err)
		}
		return conv, msgs
	}
	gone := func(what, dir string) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(dir, historyDir)); !os.IsNotExist(err) {
			t.Fatalf("%s: the history folder is still there (%v)", what, err)
		}
	}

	_, msgs := room("live")
	if err := repo.RewriteFrom(ctx, "live", msgs[1].ID(), valueobject.UserInput{Text: "changed"}); err != nil {
		t.Fatal(err)
	}
	gone("edit in the live tail", filepath.Join(root, "live"))

	_, msgs = room("sealed")
	summary, err := entity.NewMessage(enum.RoleUser, "summary")
	if err != nil {
		t.Fatal(err)
	}
	summary.SetUserType(enum.LLMUserTypeCompaction)
	if err := repo.Compact(ctx, "sealed", summary, 2, msgs[2:]); err != nil {
		t.Fatal(err)
	}
	if err := repo.RewriteFrom(ctx, "sealed", msgs[0].ID(), valueobject.UserInput{Text: "changed"}); err != nil {
		t.Fatal(err)
	}
	gone("edit in sealed history", filepath.Join(root, "sealed"))

	conv, _ := room("cleared")
	conv.ClearHistory()
	if err := repo.Clear(ctx, conv); err != nil {
		t.Fatal(err)
	}
	gone("clear", filepath.Join(root, "cleared"))

	room("source")
	copied, err := aggregate.NewConversation("copy")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Fork(ctx, "source", copied); err != nil {
		t.Fatal(err)
	}
	gone("fork", filepath.Join(root, "copy"))

	backup := filepath.Join(t.TempDir(), "source")
	before, err := RoomContentSize(filepath.Join(root, "source"))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SnapshotRoom(ctx, "source", backup); err != nil {
		t.Fatal(err)
	}
	gone("backup", backup)
	if after, err := RoomContentSize(backup); err != nil || after != before {
		t.Fatalf("the backup holds %d bytes, its listing said %d (%v)", after, before, err)
	}

	if err := repo.Delete(ctx, "source"); err != nil {
		t.Fatal(err)
	}
	gone("delete", filepath.Join(root, "source"))
}

// The one-file snapshot of released versions goes; everything else stays.
func TestTranscriptSnapshotTakeout(t *testing.T) {
	storage := t.TempDir()
	dir := filepath.Join(storage, "conversations", "c1", toolOutputDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(storage, "conversations", "c2"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"transcript.jsonl", "nusashell-exec-1.log"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 { // a crash before the ledger row runs the step again
		if err := migrateTranscriptSnapshotTakeout(context.Background(), storage, t.TempDir()); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "nusashell-exec-1.log" {
		t.Fatalf("tool-output = %v, %v", entries, err)
	}
}
