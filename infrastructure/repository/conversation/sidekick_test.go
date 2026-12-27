package repoconversation

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func saveSidekick(t *testing.T, repo *ConversationRepository, id, lead string) {
	t.Helper()
	conv := newConv(t, id)
	if err := conv.SetSidekickOf(lead); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
}

func TestSidekickLookupUsesIndexAndIgnoresUnrelatedCorruptMeta(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	if err := repo.Save(t.Context(), newConv(t, "lead")); err != nil {
		t.Fatal(err)
	}
	saveSidekick(t, repo, "side", "lead")
	// An unrelated corrupt record must not break the lead's sidekick lookup:
	// the lookup reads the index and the sidekick's own record, never a scan.
	if err := repo.Save(t.Context(), newConv(t, "other")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo.convDir("other"), metaFile), []byte(`{"id":"other"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	info, ok, err := repo.Sidekick(t.Context(), "lead")
	if err != nil || !ok || info.ID != "side" || info.SidekickOf != "lead" {
		t.Fatalf("Sidekick = %+v ok=%v err=%v", info, ok, err)
	}
	if _, err := repo.List(t.Context()); err == nil {
		t.Fatal("the corrupt unrelated room still breaks List itself; the lookup must not depend on List")
	}
}

func TestSecondSidekickForOneLeadIsConflict(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	if err := repo.Save(t.Context(), newConv(t, "lead")); err != nil {
		t.Fatal(err)
	}
	saveSidekick(t, repo, "side1", "lead")
	conv := newConv(t, "side2")
	if err := conv.SetSidekickOf("lead"); err != nil {
		t.Fatal(err)
	}
	err := repo.Save(t.Context(), conv)
	if err == nil || apperror.As(err).StatusCode() != 409 {
		t.Fatalf("second sidekick err = %v, want 409", err)
	}
	info, ok, err := repo.Sidekick(t.Context(), "lead")
	if err != nil || !ok || info.ID != "side1" {
		t.Fatalf("index after conflict = %+v ok=%v err=%v", info, ok, err)
	}
}

func TestConcurrentSecondSidekickHasOneWinner(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	if err := repo.Save(t.Context(), newConv(t, "lead")); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, id := range []string{"side1", "side2"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			conv := newConv(t, id)
			if err := conv.SetSidekickOf("lead"); err != nil {
				errs <- err
				return
			}
			errs <- repo.Save(t.Context(), conv)
		}(id)
	}
	wg.Wait()
	close(errs)
	conflicts, successes := 0, 0
	for err := range errs {
		if err == nil {
			successes++
		} else if apperror.As(err).StatusCode() == 409 {
			conflicts++
		} else {
			t.Fatalf("unexpected save error: %v", err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("successes=%d conflicts=%d, want one of each", successes, conflicts)
	}
	if _, ok, err := repo.Sidekick(t.Context(), "lead"); err != nil || !ok {
		t.Fatalf("winner lookup ok=%v err=%v", ok, err)
	}
}

func TestSidekickIndexRebuildsAndDropsStaleEntries(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	if err := repo.Save(t.Context(), newConv(t, "lead")); err != nil {
		t.Fatal(err)
	}
	saveSidekick(t, repo, "side", "lead")
	// Pre-index data: remove the index and let the first lookup derive it
	// from the room records.
	if err := os.Remove(filepath.Join(repo.path, sidekickIndexFile)); err != nil {
		t.Fatal(err)
	}
	if info, ok, err := repo.Sidekick(t.Context(), "lead"); err != nil || !ok || info.ID != "side" {
		t.Fatalf("rebuilt lookup = %+v ok=%v err=%v", info, ok, err)
	}
	// A crash between deleting the room and writing the index leaves a stale
	// value. The validating lookup drops it instead of naming a ghost.
	if err := os.RemoveAll(repo.convDir("side")); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := repo.Sidekick(t.Context(), "lead"); err != nil || ok {
		t.Fatalf("stale lookup ok=%v err=%v", ok, err)
	}
	raw, err := os.ReadFile(filepath.Join(repo.path, sidekickIndexFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "side") {
		t.Fatalf("stale sidekick still indexed: %s", raw)
	}
}

func TestDetachSidekickRetainsFilesButEndsLiveAccess(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	if err := repo.Save(t.Context(), newConv(t, "lead")); err != nil {
		t.Fatal(err)
	}
	saveSidekick(t, repo, "side", "lead")
	line, err := entity.NewMessage(enum.RoleAssistant, "final handoff")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AppendMessage(t.Context(), "side", line); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	if err := repo.DetachSidekick(t.Context(), "side", "lead", at); err != nil {
		t.Fatal(err)
	}

	info, err := repo.Info(t.Context(), "side")
	if err != nil || !info.SidekickDetachedAt.Equal(at) || info.SidekickOf != "lead" {
		t.Fatalf("detached info = %+v err=%v", info, err)
	}
	if _, ok, err := repo.Sidekick(t.Context(), "lead"); err != nil || ok {
		t.Fatalf("detached live lookup ok=%v err=%v", ok, err)
	}
	if _, err := repo.Load(t.Context(), "side"); apperror.As(err).StatusCode() != 410 {
		t.Fatalf("detached Load err=%v, want 410", err)
	}
	if _, err := repo.AppendMessage(t.Context(), "side", line); apperror.As(err).StatusCode() != 410 {
		t.Fatalf("detached AppendMessage err=%v, want 410", err)
	}
	msgs, err := repo.LoadAt(t.Context(), "side", 0, 0)
	if err != nil || len(msgs) != 1 || msgs[0].Content() != "final handoff" {
		t.Fatalf("retained history = %d %v err=%v", len(msgs), msgs, err)
	}
	if _, err := os.Stat(filepath.Join(repo.convDir("side"), activeFile)); err != nil {
		t.Fatalf("detach wiped room files: %v", err)
	}
}

func TestDetachSidekickFirstTimestampWinsAndReplacementCanClaim(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	if err := repo.Save(t.Context(), newConv(t, "lead")); err != nil {
		t.Fatal(err)
	}
	saveSidekick(t, repo, "old", "lead")
	first := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	if err := repo.DetachSidekick(t.Context(), "old", "lead", first); err != nil {
		t.Fatal(err)
	}
	if err := repo.DetachSidekick(t.Context(), "old", "lead", first.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	info, err := repo.Info(t.Context(), "old")
	if err != nil || !info.SidekickDetachedAt.Equal(first) {
		t.Fatalf("timestamp moved: %+v err=%v", info, err)
	}
	// Even when the first index write is lost, rebuilding excludes the marked
	// room; a fresh sidekick can claim the lead while the old files remain.
	if err := os.Remove(filepath.Join(repo.path, sidekickIndexFile)); err != nil {
		t.Fatal(err)
	}
	saveSidekick(t, repo, "new", "lead")
	info, ok, err := repo.Sidekick(t.Context(), "lead")
	if err != nil || !ok || info.ID != "new" {
		t.Fatalf("replacement lookup = %+v ok=%v err=%v", info, ok, err)
	}
	if _, err := os.Stat(repo.convDir("old")); err != nil {
		t.Fatalf("old room removed: %v", err)
	}
}

func TestSaveCannotEraseDetachedMarkOrRestoreIndex(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	if err := repo.Save(t.Context(), newConv(t, "lead")); err != nil {
		t.Fatal(err)
	}
	saveSidekick(t, repo, "side", "lead")
	at := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	if err := repo.DetachSidekick(t.Context(), "side", "lead", at); err != nil {
		t.Fatal(err)
	}
	conv := newConv(t, "side")
	if err := conv.SetSidekickOf("lead"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	info, err := repo.Info(t.Context(), "side")
	if err != nil || !info.SidekickDetachedAt.Equal(at) {
		t.Fatalf("save erased detached mark: %+v err=%v", info, err)
	}
	if _, ok, err := repo.Sidekick(t.Context(), "lead"); err != nil || ok {
		t.Fatalf("save restored live lookup ok=%v err=%v", ok, err)
	}
}

func TestLeadRetainedSidekickPointerRoundTrips(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	lead := newConv(t, "lead")
	expires := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	if err := lead.SetRetainedSidekick("side", expires); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), lead); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Load(t.Context(), "lead")
	if err != nil {
		t.Fatal(err)
	}
	retained := got.RetainedSidekick()
	if retained.ID() != "side" || !retained.ExpiresAt().Equal(expires) {
		t.Fatalf("retained pointer = %+v", retained)
	}
}

func savePreparedSidekick(t *testing.T, repo *ConversationRepository, id, lead string) {
	t.Helper()
	conv := newConv(t, id)
	if err := conv.SetSidekickOf(lead); err != nil {
		t.Fatal(err)
	}
	if err := conv.MarkSidekickPrepared(); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
}

func handoffMessage(t *testing.T, kind enum.HandoffKind, lead, text string) entity.Message {
	t.Helper()
	h := valueobject.NewHandoff(kind, lead, "", "")
	msg, err := entity.NewUserMessage(valueobject.UserInput{Text: text, Handoff: &h})
	if err != nil {
		t.Fatal(err)
	}
	return msg
}

func TestPreparedSidekickWaitsForItsLeadFirstHandoff(t *testing.T) {
	root := t.TempDir()
	repo := NewConversationRepository(root)
	if err := repo.Save(t.Context(), newConv(t, "lead")); err != nil {
		t.Fatal(err)
	}
	savePreparedSidekick(t, repo, "side", "lead")

	info, err := repo.Info(t.Context(), "side")
	if err != nil || !info.SidekickPrepared || info.SidekickOf != "lead" {
		t.Fatalf("prepared info = %+v err=%v", info, err)
	}
	if got, ok, err := repo.Sidekick(t.Context(), "lead"); err != nil || !ok || got.ID != "side" || !got.SidekickPrepared {
		t.Fatalf("raw lookup = %+v ok=%v err=%v", got, ok, err)
	}
	if _, err := repo.Load(t.Context(), "side"); apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "sidekick waits for its first handoff") {
		t.Fatalf("prepared Load err=%v, want 409 first-handoff refusal", err)
	}

	plain, err := entity.NewMessage(enum.RoleUser, "guest input")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AppendMessage(t.Context(), "side", plain); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("plain prepared append err=%v, want 409", err)
	}
	wrongLead := handoffMessage(t, enum.HandoffFirst, "other", "wrong lead")
	if _, err := repo.AppendMessage(t.Context(), "side", wrongLead); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("wrong-lead first append err=%v, want 409", err)
	}
	next := handoffMessage(t, enum.HandoffNext, "lead", "not first")
	if _, err := repo.AppendMessage(t.Context(), "side", next); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("non-first append err=%v, want 409", err)
	}
	info, err = repo.Info(t.Context(), "side")
	if err != nil || !info.SidekickPrepared || info.MessageCount != 0 {
		t.Fatalf("rejected input changed prepared room: %+v err=%v", info, err)
	}

	first := handoffMessage(t, enum.HandoffFirst, "lead", "first brief")
	written, err := repo.AppendMessage(t.Context(), "side", first)
	if err != nil || !written {
		t.Fatalf("first append written=%v err=%v", written, err)
	}
	info, err = repo.Info(t.Context(), "side")
	if err != nil || info.SidekickPrepared || info.MessageCount != 1 {
		t.Fatalf("activated info = %+v err=%v", info, err)
	}
	loaded, err := repo.Load(t.Context(), "side")
	if err != nil || len(loaded.Messages()) != 1 || loaded.SidekickPrepared() {
		t.Fatalf("activated load messages=%d prepared=%v err=%v", len(loaded.Messages()), loaded.SidekickPrepared(), err)
	}

	// A later save of an older aggregate must not resurrect preparation, and
	// reopening the store sees the same lifecycle state.
	stale := newConv(t, "side")
	if err := stale.SetSidekickOf("lead"); err != nil {
		t.Fatal(err)
	}
	if err := stale.MarkSidekickPrepared(); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), stale); err != nil {
		t.Fatal(err)
	}
	reopened := NewConversationRepository(root)
	info, err = reopened.Info(t.Context(), "side")
	if err != nil || info.SidekickPrepared {
		t.Fatalf("reopened info after stale save = %+v err=%v", info, err)
	}
	if _, err := reopened.Load(t.Context(), "side"); err != nil {
		t.Fatalf("reopened activated load err=%v", err)
	}
}
