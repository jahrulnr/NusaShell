package appconversation

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// A worker room 0.2.1 cut mid-turn is stored interrupted with autoContinue on,
// so the harness would have resumed it. The worker takeout sets autoContinue
// off (and clears the worker link): the room loads as an ordinary thread and
// the eligibility gate refuses automatic continuation even when
// conversation.auto_continue is true — an interrupted ex-worker must not
// resume by itself with full tools. An ordinary interrupted room stays
// eligible.
func TestMigratedWorkerRoomIsNotEligibleForAutoContinue(t *testing.T) {
	storageDir := t.TempDir()
	convRoot := filepath.Join(storageDir, "conversations")
	write := func(id, meta string) {
		t.Helper()
		dir := filepath.Join(convRoot, id)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(meta), 0o600); err != nil {
			t.Fatal(err)
		}
		line := `{"type":"message","data":{"id":"m_1","role":"assistant","content":"partial","createdAt":"2026-12-20T10:00:00Z"}}` + "\n"
		if err := os.WriteFile(filepath.Join(dir, "active.jsonl"), []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	outcome := `"terminal":"interrupted","interruption":{"cause":"restart","at":"2026-12-20T10:05:00Z"}`
	meta := func(id, workerKeys, autoContinue string) string {
		return fmt.Sprintf(`{"id":%q,"title":"Cut room","providerId":"gw","modelId":"m1",%s"environment":"local",`+
			`"usage":{"inputTokens":1,"cacheReadTokens":0,"cacheWriteTokens":0,"outputTokens":1},`+
			`"messageCount":1,"activeCount":1,"sealedSegments":0,`+
			`"createdAt":"2026-12-20T10:00:00Z","updatedAt":"2026-12-20T10:01:00Z",%s%s}`, id, workerKeys, outcome, autoContinue)
	}
	// A worker room 0.2.1 carried autoContinue on; an ordinary room named none.
	write("w_cut", meta("w_cut", `"workerOf":"c_parent","workerGroup":"audit","workerEnvelope":"read","workerNotify":false,`, `,"autoContinue":"on"`))
	write("c_plain", meta("c_plain", "", ""))

	var step func(ctx context.Context, storageDir, backupDir string) error
	for _, s := range repoconversation.FileMigrationSteps() {
		if s.Name == "worker_takeout" {
			step = s.Apply
		}
	}
	if step == nil {
		t.Fatal("worker_takeout step is not registered")
	}
	if err := step(t.Context(), storageDir, filepath.Join(t.TempDir(), "backup")); err != nil {
		t.Fatal(err)
	}

	repo := repoconversation.NewConversationRepository(convRoot)
	worker, err := repo.Info(t.Context(), "w_cut")
	if err != nil {
		t.Fatal(err)
	}
	if worker.AutoContinue != enum.AutoContinueOff {
		t.Fatalf("migrated worker autoContinue = %q, want off", worker.AutoContinue)
	}
	if continueInfoEligible(worker, true) {
		t.Fatal("a migrated interrupted worker is still eligible for automatic continuation")
	}
	plain, err := repo.Info(t.Context(), "c_plain")
	if err != nil {
		t.Fatal(err)
	}
	if !continueInfoEligible(plain, true) {
		t.Fatal("an ordinary interrupted room must stay eligible when auto_continue is true")
	}
}
