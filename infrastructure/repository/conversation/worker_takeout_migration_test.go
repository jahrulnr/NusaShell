package repoconversation

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// releasedWorkerMeta is one worker room's meta.json in the field set 0.2.1
// wrote (git show 0.2.1:infrastructure/repository/conversation/record.go).
// The keys appear in the order that struct marshals them.
func releasedWorkerMeta(id, title string, interrupted bool) string {
	outcome := `"terminal":"completed"`
	if interrupted {
		outcome = `"terminal":"interrupted","interruption":{"cause":"restart","at":"2026-12-20T10:05:00Z"},"continueChain":1`
	}
	return `{"id":"` + id + `","title":"` + title + `","providerId":"gw","modelId":"m1",` +
		`"workerOf":"c_parent","workerGroup":"audit","workerEnvelope":"read","workerNotify":true,` +
		`"environment":"local","usage":{"inputTokens":120,"cacheReadTokens":30,"cacheWriteTokens":0,"outputTokens":40},` +
		`"messageCount":2,"activeCount":2,"sealedSegments":0,` +
		`"createdAt":"2026-12-20T10:00:00Z","updatedAt":"2026-12-20T10:01:00Z",` + outcome + `,"autoContinue":"on"}`
}

// releasedPlainMeta is an ordinary 0.2.1 room — the parent or any thread the
// migration must not touch.
func releasedPlainMeta(id, title string) string {
	return `{"id":"` + id + `","title":"` + title + `","providerId":"gw","modelId":"m1",` +
		`"environment":"local","usage":{"inputTokens":5,"cacheReadTokens":0,"cacheWriteTokens":0,"outputTokens":2},` +
		`"messageCount":1,"activeCount":1,"sealedSegments":0,` +
		`"createdAt":"2026-12-20T09:00:00Z","updatedAt":"2026-12-20T09:00:00Z","terminal":"completed"}`
}

func releasedMessageLine(id, content string) string {
	return `{"type":"message","data":{"id":"` + id + `","role":"user","content":"` + content + `","createdAt":"2026-12-20T10:00:00Z"}}` + "\n"
}

func writeRoomFixture(t *testing.T, convRoot, id, meta string, lines ...string) {
	t.Helper()
	dir := filepath.Join(convRoot, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, metaFile), []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
	if len(lines) > 0 {
		if err := os.WriteFile(filepath.Join(dir, activeFile), []byte(strings.Join(lines, "")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// The worker takeout converts released worker rooms into ordinary threads: the
// four worker keys go, autoContinue turns off, message files stay byte for byte
// untouched, and the stored .workers.json index is backed up and retired. A
// room that never was a worker is neither written nor backed up.
func TestWorkerTakeoutMigration(t *testing.T) {
	storageDir := t.TempDir()
	convRoot := filepath.Join(storageDir, "conversations")
	backup := filepath.Join(t.TempDir(), "backup")

	parentMeta := releasedPlainMeta("c_parent", "Parent")
	plainMeta := releasedPlainMeta("c_plain", "Plain")
	w1 := releasedWorkerMeta("w_one", "Worker one", false)
	w2 := releasedWorkerMeta("w_two", "Worker two", true)
	emptyWorker := strings.Replace(releasedPlainMeta("c_blank", "Blank worker"), `"terminal"`, `"workerOf":"","terminal"`, 1)
	writeRoomFixture(t, convRoot, "c_parent", parentMeta, releasedMessageLine("m_p1", "parent says hi"))
	writeRoomFixture(t, convRoot, "c_plain", plainMeta, releasedMessageLine("m_l1", "plain says hi"))
	writeRoomFixture(t, convRoot, "w_one", w1, releasedMessageLine("m_w1", "task one"), releasedMessageLine("m_w2", "done one"))
	writeRoomFixture(t, convRoot, "w_two", w2, releasedMessageLine("m_w3", "task two"))
	writeRoomFixture(t, convRoot, "c_blank", emptyWorker, releasedMessageLine("m_b1", "blank says hi"))
	index := `{"rooms":{"c_parent":["w_one","w_two"]}}`
	if err := os.WriteFile(filepath.Join(convRoot, storedWorkerIndex), []byte(index), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func(path string) []byte {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	if err := migrateWorkerTakeout(t.Context(), storageDir, backup); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ id, meta string }{
		{"c_parent", parentMeta}, {"c_plain", plainMeta}, {"c_blank", emptyWorker},
	} {
		if got := string(read(filepath.Join(convRoot, tc.id, metaFile))); got != tc.meta {
			t.Fatalf("%s meta changed:\n got %s\nwant %s", tc.id, got, tc.meta)
		}
		if _, err := os.Stat(filepath.Join(backup, tc.id)); !os.IsNotExist(err) {
			t.Fatalf("backup written for untouched room %s", tc.id)
		}
	}
	for _, id := range []string{"w_one", "w_two"} {
		path := filepath.Join(convRoot, id, metaFile)
		pairs, err := metaObjectPairs(read(path))
		if err != nil {
			t.Fatal(err)
		}
		order := make([]string, 0, len(pairs))
		for _, p := range pairs {
			order = append(order, p.key)
			switch p.key {
			case "workerOf", "workerGroup", "workerEnvelope", "workerNotify":
				t.Fatalf("%s keeps worker key %q", id, p.key)
			case "autoContinue":
				if string(p.val) != `"off"` {
					t.Fatalf("%s autoContinue = %s, want \"off\"", id, p.val)
				}
			}
		}
		// Every other key keeps its place and order.
		wantOrder := []string{"id", "title", "providerId", "modelId", "environment", "usage", "messageCount", "activeCount", "sealedSegments", "createdAt", "updatedAt", "terminal"}
		if id == "w_two" {
			wantOrder = append(wantOrder, "interruption", "continueChain")
		}
		wantOrder = append(wantOrder, "autoContinue")
		if !slices.Equal(order, wantOrder) {
			t.Fatalf("%s key order = %v, want %v", id, order, wantOrder)
		}
		// The backup holds the pre-migration file.
		original := w1
		if id == "w_two" {
			original = w2
		}
		if got := string(read(filepath.Join(backup, id, metaFile))); got != original {
			t.Fatalf("%s backup = %s, want the original", id, got)
		}
	}
	// Message files are not touched.
	if got := string(read(filepath.Join(convRoot, "w_one", activeFile))); got != releasedMessageLine("m_w1", "task one")+releasedMessageLine("m_w2", "done one") {
		t.Fatalf("w_one history changed: %s", got)
	}
	if got := string(read(filepath.Join(convRoot, "w_two", activeFile))); got != releasedMessageLine("m_w3", "task two") {
		t.Fatalf("w_two history changed: %s", got)
	}
	// The index is gone and its original bytes are beside the backups.
	if _, err := os.Stat(filepath.Join(convRoot, storedWorkerIndex)); !os.IsNotExist(err) {
		t.Fatal("the worker index still exists")
	}
	if got := string(read(filepath.Join(backup, storedWorkerIndex))); got != index {
		t.Fatalf("index backup = %s, want the original", got)
	}

	// Both ex-workers load as ordinary rooms with their whole history, list
	// beside their parent, and carry autoContinue off.
	repo := NewConversationRepository(convRoot)
	for _, tc := range []struct {
		id    string
		lines []string
	}{{"w_one", []string{"task one", "done one"}}, {"w_two", []string{"task two"}}} {
		conv, err := repo.Load(t.Context(), tc.id)
		if err != nil {
			t.Fatalf("load %s: %v", tc.id, err)
		}
		if conv.AutoContinue() != enum.AutoContinueOff {
			t.Fatalf("%s autoContinue = %q, want off", tc.id, conv.AutoContinue())
		}
		if len(conv.Messages()) != len(tc.lines) {
			t.Fatalf("%s messages = %d, want %d", tc.id, len(conv.Messages()), len(tc.lines))
		}
		for i, want := range tc.lines {
			if conv.Messages()[i].Content() != want {
				t.Fatalf("%s message %d = %q, want %q", tc.id, i, conv.Messages()[i].Content(), want)
			}
		}
	}
	infos, err := repo.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, info := range infos {
		ids[info.ID] = true
	}
	for _, want := range []string{"c_parent", "c_plain", "w_one", "w_two"} {
		if !ids[want] {
			t.Fatalf("List lacks %s: %v", want, ids)
		}
	}

	// A second run changes nothing and keeps the original backups.
	snapshot := map[string][]byte{}
	filepath.Walk(convRoot, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			snapshot[path] = read(path)
		}
		return nil
	})
	if err := migrateWorkerTakeout(t.Context(), storageDir, backup); err != nil {
		t.Fatal(err)
	}
	for path, before := range snapshot {
		if got := read(path); !bytes.Equal(got, before) {
			t.Fatalf("second run changed %s", path)
		}
	}
	if got := string(read(filepath.Join(backup, "w_one", metaFile))); got != w1 {
		t.Fatalf("second run overwrote the w_one backup: %s", got)
	}

	// Crash simulation: one room converted, the other not yet, the index still
	// present. The next run finishes the rest and leaves the converted room.
	storage2 := t.TempDir()
	conv2 := filepath.Join(storage2, "conversations")
	backup2 := filepath.Join(t.TempDir(), "backup2")
	writeRoomFixture(t, conv2, "w_one", w1, releasedMessageLine("m_w1", "task one"))
	writeRoomFixture(t, conv2, "w_two", w2, releasedMessageLine("m_w3", "task two"))
	if err := os.WriteFile(filepath.Join(conv2, storedWorkerIndex), []byte(index), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrateConversationWorkerTakeout(filepath.Join(conv2, "w_one"), backup2, "w_one"); err != nil {
		t.Fatal(err)
	}
	convertedOne := read(filepath.Join(conv2, "w_one", metaFile))
	if err := migrateWorkerTakeout(t.Context(), storage2, backup2); err != nil {
		t.Fatal(err)
	}
	if got := read(filepath.Join(conv2, "w_one", metaFile)); !bytes.Equal(got, convertedOne) {
		t.Fatal("the crash rerun rewrote the already-converted room")
	}
	if got := string(read(filepath.Join(conv2, "w_two", metaFile))); strings.Contains(got, "workerOf") {
		t.Fatalf("the crash rerun left w_two unconverted: %s", got)
	}
	if _, err := os.Stat(filepath.Join(conv2, storedWorkerIndex)); !os.IsNotExist(err) {
		t.Fatal("the crash rerun left the index behind")
	}
}

// A meta.json that does not parse fails the step, as it does in the other
// meta steps: the boot reports the corrupt room instead of skipping it.
func TestWorkerTakeoutCorruptMetaFails(t *testing.T) {
	storageDir := t.TempDir()
	convRoot := filepath.Join(storageDir, "conversations")
	writeRoomFixture(t, convRoot, "w_bad", `{"id":"w_bad","workerOf":`)
	err := migrateWorkerTakeout(t.Context(), storageDir, filepath.Join(t.TempDir(), "b"))
	if err == nil || !strings.Contains(err.Error(), "conversation w_bad") || !strings.Contains(err.Error(), "meta.json") {
		t.Fatalf("err = %v, want the corrupt room's meta.json failure", err)
	}
}

// The step is registered at version 8, after dispatch_provenance.
func TestWorkerTakeoutStepRegistered(t *testing.T) {
	steps := FileMigrationSteps()
	var found bool
	for _, s := range steps {
		if s.Version == 8 {
			found = s.Name == "worker_takeout" && s.Apply != nil
		}
	}
	if !found {
		t.Fatalf("no version 8 worker_takeout step in %v", steps)
	}
}
