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
	if err := conv.SetSideOf(enum.RoomSidekick, lead); err != nil {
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
	info, ok, err := repo.SideRoom(t.Context(), "lead", enum.RoomSidekick)
	if err != nil || !ok || info.ID != "side" || info.Marks.SidekickOf != "lead" {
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
	if err := conv.SetSideOf(enum.RoomSidekick, "lead"); err != nil {
		t.Fatal(err)
	}
	err := repo.Save(t.Context(), conv)
	if err == nil || apperror.As(err).StatusCode() != 409 {
		t.Fatalf("second sidekick err = %v, want 409", err)
	}
	info, ok, err := repo.SideRoom(t.Context(), "lead", enum.RoomSidekick)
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
			if err := conv.SetSideOf(enum.RoomSidekick, "lead"); err != nil {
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
	if _, ok, err := repo.SideRoom(t.Context(), "lead", enum.RoomSidekick); err != nil || !ok {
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
	if err := os.Remove(filepath.Join(repo.path, sideIndexFile(enum.RoomSidekick))); err != nil {
		t.Fatal(err)
	}
	if info, ok, err := repo.SideRoom(t.Context(), "lead", enum.RoomSidekick); err != nil || !ok || info.ID != "side" {
		t.Fatalf("rebuilt lookup = %+v ok=%v err=%v", info, ok, err)
	}
	// A crash between deleting the room and writing the index leaves a stale
	// value. The validating lookup drops it instead of naming a ghost.
	if err := os.RemoveAll(repo.convDir("side")); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := repo.SideRoom(t.Context(), "lead", enum.RoomSidekick); err != nil || ok {
		t.Fatalf("stale lookup ok=%v err=%v", ok, err)
	}
	raw, err := os.ReadFile(filepath.Join(repo.path, sideIndexFile(enum.RoomSidekick)))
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
	if err := repo.DetachSide(t.Context(), "side", "lead", enum.RoomSidekick, at); err != nil {
		t.Fatal(err)
	}

	info, err := repo.Info(t.Context(), "side")
	if err != nil || !info.SideDetachedAt.Equal(at) || info.Marks.SidekickOf != "lead" {
		t.Fatalf("detached info = %+v err=%v", info, err)
	}
	if _, ok, err := repo.SideRoom(t.Context(), "lead", enum.RoomSidekick); err != nil || ok {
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
	if err := repo.DetachSide(t.Context(), "old", "lead", enum.RoomSidekick, first); err != nil {
		t.Fatal(err)
	}
	if err := repo.DetachSide(t.Context(), "old", "lead", enum.RoomSidekick, first.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	info, err := repo.Info(t.Context(), "old")
	if err != nil || !info.SideDetachedAt.Equal(first) {
		t.Fatalf("timestamp moved: %+v err=%v", info, err)
	}
	// Even when the first index write is lost, rebuilding excludes the marked
	// room; a fresh sidekick can claim the lead while the old files remain.
	if err := os.Remove(filepath.Join(repo.path, sideIndexFile(enum.RoomSidekick))); err != nil {
		t.Fatal(err)
	}
	saveSidekick(t, repo, "new", "lead")
	info, ok, err := repo.SideRoom(t.Context(), "lead", enum.RoomSidekick)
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
	if err := repo.DetachSide(t.Context(), "side", "lead", enum.RoomSidekick, at); err != nil {
		t.Fatal(err)
	}
	conv := newConv(t, "side")
	if err := conv.SetSideOf(enum.RoomSidekick, "lead"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	info, err := repo.Info(t.Context(), "side")
	if err != nil || !info.SideDetachedAt.Equal(at) {
		t.Fatalf("save erased detached mark: %+v err=%v", info, err)
	}
	if _, ok, err := repo.SideRoom(t.Context(), "lead", enum.RoomSidekick); err != nil || ok {
		t.Fatalf("save restored live lookup ok=%v err=%v", ok, err)
	}
}

func TestLeadRetainedSidekickPointerRoundTrips(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	lead := newConv(t, "lead")
	expires := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	if err := lead.SetRetainedSide(enum.RoomSidekick, "side", expires); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), lead); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Load(t.Context(), "lead")
	if err != nil {
		t.Fatal(err)
	}
	retained := got.RetainedSide(enum.RoomSidekick)
	if retained.ID() != "side" || !retained.ExpiresAt().Equal(expires) {
		t.Fatalf("retained pointer = %+v", retained)
	}
}

func savePreparedSidekick(t *testing.T, repo *ConversationRepository, id, lead string) {
	t.Helper()
	conv := newConv(t, id)
	if err := conv.SetSideOf(enum.RoomSidekick, lead); err != nil {
		t.Fatal(err)
	}
	if err := conv.MarkSidePrepared(); err != nil {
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
	if err != nil || !info.SidePrepared || info.Marks.SidekickOf != "lead" {
		t.Fatalf("prepared info = %+v err=%v", info, err)
	}
	if got, ok, err := repo.SideRoom(t.Context(), "lead", enum.RoomSidekick); err != nil || !ok || got.ID != "side" || !got.SidePrepared {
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
	if err != nil || !info.SidePrepared || info.MessageCount != 0 {
		t.Fatalf("rejected input changed prepared room: %+v err=%v", info, err)
	}

	first := handoffMessage(t, enum.HandoffFirst, "lead", "first brief")
	written, err := repo.AppendMessage(t.Context(), "side", first)
	if err != nil || !written {
		t.Fatalf("first append written=%v err=%v", written, err)
	}
	info, err = repo.Info(t.Context(), "side")
	if err != nil || info.SidePrepared || info.MessageCount != 1 {
		t.Fatalf("activated info = %+v err=%v", info, err)
	}
	loaded, err := repo.Load(t.Context(), "side")
	if err != nil || len(loaded.Messages()) != 1 || loaded.SidePrepared() {
		t.Fatalf("activated load messages=%d prepared=%v err=%v", len(loaded.Messages()), loaded.SidePrepared(), err)
	}

	// A later save of an older aggregate must not resurrect preparation, and
	// reopening the store sees the same lifecycle state.
	stale := newConv(t, "side")
	if err := stale.SetSideOf(enum.RoomSidekick, "lead"); err != nil {
		t.Fatal(err)
	}
	if err := stale.MarkSidePrepared(); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), stale); err != nil {
		t.Fatal(err)
	}
	reopened := NewConversationRepository(root)
	info, err = reopened.Info(t.Context(), "side")
	if err != nil || info.SidePrepared {
		t.Fatalf("reopened info after stale save = %+v err=%v", info, err)
	}
	if _, err := reopened.Load(t.Context(), "side"); err != nil {
		t.Fatalf("reopened activated load err=%v", err)
	}
}

func saveSide(t *testing.T, repo *ConversationRepository, id, lead string, role enum.RoomRole) {
	t.Helper()
	conv := newConv(t, id)
	if err := conv.SetSideOf(role, lead); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
}

// A lead holds one live room of each side role at once: each role has its
// own index file, so claiming the critic never collides with the
// sidekick's claim, and a second room of the same role is still the 409.
func TestOneLiveRoomPerSideRole(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	if err := repo.Save(t.Context(), newConv(t, "lead")); err != nil {
		t.Fatal(err)
	}
	for _, role := range enum.SideRoles() {
		saveSide(t, repo, role.String()+"-1", "lead", role)
	}
	for _, role := range enum.SideRoles() {
		info, ok, err := repo.SideRoom(t.Context(), "lead", role)
		if err != nil || !ok || info.ID != role.String()+"-1" || info.Role() != role {
			t.Fatalf("%s lookup = %+v ok=%v err=%v", role, info, ok, err)
		}
	}
	// A second room of an already-held role is refused; the other role's
	// room is untouched.
	dup := newConv(t, "critic-2")
	if err := dup.SetSideOf(enum.RoomCritic, "lead"); err != nil {
		t.Fatal(err)
	}
	err := repo.Save(t.Context(), dup)
	if err == nil || apperror.As(err).StatusCode() != 409 {
		t.Fatalf("second critic err = %v, want 409", err)
	}
	if !strings.Contains(err.Error(), "critic") {
		t.Fatalf("conflict text %q does not name the role", err.Error())
	}
	info, ok, err := repo.SideRoom(t.Context(), "lead", enum.RoomCritic)
	if err != nil || !ok || info.ID != "critic-1" {
		t.Fatalf("critic index after conflict = %+v ok=%v err=%v", info, ok, err)
	}
	info, ok, err = repo.SideRoom(t.Context(), "lead", enum.RoomSidekick)
	if err != nil || !ok || info.ID != "sidekick-1" {
		t.Fatalf("sidekick index after critic conflict = %+v ok=%v err=%v", info, ok, err)
	}
}

// Each role's index rebuilds from the room records when its file is gone,
// and a stale entry — a detached room still indexed — drops on lookup.
func TestSideIndexRebuildsPerRole(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	if err := repo.Save(t.Context(), newConv(t, "lead")); err != nil {
		t.Fatal(err)
	}
	for _, role := range enum.SideRoles() {
		saveSide(t, repo, role.String()+"-room", "lead", role)
		if err := os.Remove(filepath.Join(repo.path, sideIndexFile(role))); err != nil {
			t.Fatal(err)
		}
		info, ok, err := repo.SideRoom(t.Context(), "lead", role)
		if err != nil || !ok || info.ID != role.String()+"-room" {
			t.Fatalf("%s rebuilt lookup = %+v ok=%v err=%v", role, info, ok, err)
		}
		if err := os.RemoveAll(repo.convDir(role.String() + "-room")); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := repo.SideRoom(t.Context(), "lead", role); err != nil || ok {
			t.Fatalf("%s stale lookup ok=%v err=%v", role, ok, err)
		}
	}
}

// Detach marks the room of that role only: the other role's live room and
// index are untouched, and the detached room's retained pointer round-trips
// on the lead under its own key.
func TestDetachSidePerRoleAndRetainedPointer(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	lead := newConv(t, "lead")
	if err := repo.Save(t.Context(), lead); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	expires := at.Add(24 * time.Hour)
	for _, role := range enum.SideRoles() {
		saveSide(t, repo, role.String()+"-room", "lead", role)
	}
	for i, role := range enum.SideRoles() {
		id := role.String() + "-room"
		if err := repo.DetachSide(t.Context(), id, "lead", role, at.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
		info, err := repo.Info(t.Context(), id)
		if err != nil || info.SideDetachedAt.IsZero() || info.Marks.Parent() != "lead" {
			t.Fatalf("%s detached info = %+v err=%v", role, info, err)
		}
		if _, ok, err := repo.SideRoom(t.Context(), "lead", role); err != nil || ok {
			t.Fatalf("%s detached lookup ok=%v err=%v", role, ok, err)
		}
		// The roles not yet detached are still live.
		for _, other := range enum.SideRoles()[i+1:] {
			if _, ok, err := repo.SideRoom(t.Context(), "lead", other); err != nil || !ok {
				t.Fatalf("%s lookup after %s detach ok=%v err=%v", other, role, ok, err)
			}
		}
	}
	// Retained pointers: one per role on the lead, each naming its room.
	lead = newConv(t, "lead")
	for _, role := range enum.SideRoles() {
		if err := lead.SetRetainedSide(role, role.String()+"-room", expires); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.Save(t.Context(), lead); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Load(t.Context(), "lead")
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range enum.SideRoles() {
		retained := got.RetainedSide(role)
		if retained.ID() != role.String()+"-room" || !retained.ExpiresAt().Equal(expires) {
			t.Fatalf("%s retained = %+v", role, retained)
		}
	}
}
