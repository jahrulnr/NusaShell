package repoconversation

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// completionRoom stores one empty room and answers its handle plus the tree root.
func completionRoom(t *testing.T) (*ConversationRepository, string) {
	t.Helper()
	root := t.TempDir()
	r := NewConversationRepository(root)
	conv, err := aggregate.NewConversation("c_finish")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	return r, root
}

// The finishes wait in the room's history: a turn's Save leaves them alone, and
// a process that restarts must still find what it has not read.
func TestPendingCompletionsSurviveARestart(t *testing.T) {
	r, root := completionRoom(t)
	recorded, err := r.SaveCompletions(t.Context(), "c_finish", []valueobject.Completion{
		{Source: "session", ID: "7", Status: "exited", Detail: "exit 0"},
	})
	if err != nil || !recorded {
		t.Fatalf("record the finish: recorded=%v err=%v", recorded, err)
	}
	// The turn that ended while the exit was reported saves the room.
	conv, err := r.Load(t.Context(), "c_finish")
	if err != nil {
		t.Fatal(err)
	}
	conv.SetTitle("a turn that ran while the session finished")
	if err := r.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	// A fresh repository over the same tree is the restart: a new process opens
	// the room's directory and must read the finish it never saw.
	pending, err := NewConversationRepository(root).PendingCompletions(t.Context(), "c_finish")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].ID != "7" || pending[0].Detail != "exit 0" || pending[0].At.IsZero() {
		t.Fatalf("pending after restart: %+v", pending)
	}
}

// One exit is one record: the second report of the same source+id is not news,
// and after the room read the first it must not park it again.
func TestCompletionsDedupeByValue(t *testing.T) {
	r, _ := completionRoom(t)
	ctx := t.Context()
	first, err := r.SaveCompletions(ctx, "c_finish", []valueobject.Completion{{Source: "session", ID: "9", Status: "exited"}})
	if err != nil || !first {
		t.Fatalf("first report: recorded=%v err=%v", first, err)
	}
	again, err := r.SaveCompletions(ctx, "c_finish", []valueobject.Completion{{Source: "session", ID: "9", Status: "exited"}})
	if err != nil || again {
		t.Fatalf("a repeated report was recorded again: %v %v", again, err)
	}
	other, err := r.SaveCompletions(ctx, "c_finish", []valueobject.Completion{{Source: "session", ID: "10", Status: "failed"}})
	if err != nil || !other {
		t.Fatalf("a different finish: recorded=%v err=%v", other, err)
	}
	if pending, err := r.PendingCompletions(ctx, "c_finish"); err != nil || len(pending) != 2 || pending[0].ID != "9" || pending[1].ID != "10" {
		t.Fatalf("arrival order: %+v (err %v)", pending, err)
	}
	// The room reads both; a replay of either is still the same record.
	if err := r.AcknowledgeCompletions(ctx, "c_finish", []valueobject.Completion{
		{Source: "session", ID: "9"}, {Source: "session", ID: "10"},
	}); err != nil {
		t.Fatal(err)
	}
	if pending, err := r.PendingCompletions(ctx, "c_finish"); err != nil || len(pending) != 0 {
		t.Fatalf("a read record is still pending: %+v (err %v)", pending, err)
	}
	replay, err := r.SaveCompletions(ctx, "c_finish", []valueobject.Completion{{Source: "session", ID: "9", Status: "exited"}})
	if err != nil || replay {
		t.Fatalf("a replayed exit was parked again: recorded=%v err=%v", replay, err)
	}
}

// A room that no longer exists has nowhere to park a finish: the report is
// refused, not written into a directory nobody reads.
func TestSaveCompletionsOnAMissingRoomIsRefused(t *testing.T) {
	r, _ := completionRoom(t)
	recorded, err := r.SaveCompletions(t.Context(), "c_gone", []valueobject.Completion{{Source: "session", ID: "1", Status: "exited"}})
	if recorded {
		t.Fatal("a missing room accepted a finish")
	}
	// The refusal is "there is no such room", not "the disk failed": the caller
	// reads it as a deleted room, not as something to retry.
	if apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("a missing room answered %v, want not found", err)
	}
}

// Occurrence is the dedupe's third part: one sidekick room reports every
// handoff turn and parked request under the same id, and each must be its own
// record — while a replay of the same occurrence still is not news. Records
// without one keep the released source+id identity.
func TestOccurrenceSeparatesSharedProducerIDs(t *testing.T) {
	r, _ := completionRoom(t)
	ctx := t.Context()
	first, err := r.SaveCompletions(ctx, "c_finish", []valueobject.Completion{
		{Source: "sidekick", ID: "c_side", Occurrence: "turn:t1", Status: "completed"},
		{Source: "sidekick", ID: "c_side", Occurrence: "question:q1", Status: "waiting_on_question"},
	})
	if err != nil || !first {
		t.Fatalf("record the finishes: %v %v", first, err)
	}
	// The same turn reported again is one record; a new occurrence is another.
	again, err := r.SaveCompletions(ctx, "c_finish", []valueobject.Completion{
		{Source: "sidekick", ID: "c_side", Occurrence: "turn:t1", Status: "completed"},
		{Source: "sidekick", ID: "c_side", Occurrence: "turn:t2", Status: "failed"},
	})
	if err != nil || !again {
		t.Fatalf("record the new finish: %v %v", again, err)
	}
	pending, err := r.PendingCompletions(ctx, "c_finish")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 3 {
		t.Fatalf("pending = %+v, want the two occurrences plus the new turn", pending)
	}
	// Clearing by key keeps the occurrence: a rendered turn:t1 never re-parks,
	// and turn:t2's record goes with its own key.
	if err := r.AcknowledgeCompletions(ctx, "c_finish", []valueobject.Completion{
		{Source: "sidekick", ID: "c_side", Occurrence: "turn:t1"},
		{Source: "sidekick", ID: "c_side", Occurrence: "question:q1"},
	}); err != nil {
		t.Fatal(err)
	}
	pending, err = r.PendingCompletions(ctx, "c_finish")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Occurrence != "turn:t2" {
		t.Fatalf("pending after clear = %+v, want only turn:t2", pending)
	}
	replay, err := r.SaveCompletions(ctx, "c_finish", []valueobject.Completion{
		{Source: "sidekick", ID: "c_side", Occurrence: "turn:t1", Status: "completed"},
	})
	if err != nil || replay {
		t.Fatalf("a rendered occurrence re-parked: %v %v", replay, err)
	}
	// And the released form is untouched: source+id still dedupes alone.
	plain, err := r.SaveCompletions(ctx, "c_finish", []valueobject.Completion{
		{Source: "session", ID: "7", Status: "exited"},
	})
	if err != nil || !plain {
		t.Fatalf("plain record: %v %v", plain, err)
	}
	dup, err := r.SaveCompletions(ctx, "c_finish", []valueobject.Completion{
		{Source: "session", ID: "7", Status: "exited"},
	})
	if err != nil || dup {
		t.Fatalf("plain dedupe broke: %v %v", dup, err)
	}
}

// A finish costs one line, however many came before it, and the file a released
// version kept beside the history never comes back.
func TestACompletionAppendsOneLine(t *testing.T) {
	r, root := completionRoom(t)
	ctx := t.Context()
	active := filepath.Join(root, "c_finish", activeFile)
	appendMsgs(t, r, "c_finish", "hello")
	size := func() int64 {
		fi, err := os.Stat(active)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Size()
	}
	var first int64
	for i := range 50 {
		before := size()
		c := valueobject.Completion{Source: "session", ID: fmt.Sprintf("s%02d", i), Status: "exited"}
		if _, err := r.SaveCompletions(ctx, "c_finish", []valueobject.Completion{c}); err != nil {
			t.Fatal(err)
		}
		if err := r.AcknowledgeCompletions(ctx, "c_finish", []valueobject.Completion{c}); err != nil {
			t.Fatal(err)
		}
		grew := size() - before
		if i == 0 {
			first = grew
		} else if grew > first+16 { // the timestamp's own width varies
			t.Fatalf("finish %d wrote %d bytes, the first wrote %d", i, grew, first)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "c_finish", storedCompletionBook)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a second file holds the finishes: %v", err)
	}
	conv, err := r.Load(ctx, "c_finish")
	if err != nil {
		t.Fatal(err)
	}
	if len(conv.Messages()) != 1 {
		t.Fatalf("finishes read as %d messages", len(conv.Messages())-1)
	}
}

// The acknowledgement can land before the report it names: the report is then
// already read and must not wait for a turn.
func TestAcknowledgedBeforeReportedNeverWaits(t *testing.T) {
	r, root := completionRoom(t)
	ctx := t.Context()
	c := valueobject.Completion{Source: "session", ID: "1", Status: "exited"}
	if err := r.AcknowledgeCompletions(ctx, "c_finish", []valueobject.Completion{c}); err != nil {
		t.Fatal(err)
	}
	for _, repo := range []*ConversationRepository{r, NewConversationRepository(root)} {
		if added, err := repo.SaveCompletions(ctx, "c_finish", []valueobject.Completion{c}); err != nil || added {
			t.Fatalf("a finish already read was parked: %v %v", added, err)
		}
	}
}

// Compaction seals what was read and keeps what was not, and a replay of a
// sealed finish is still not news, also to a process that never saw it live.
func TestCompactKeepsUnreadCompletions(t *testing.T) {
	r, root := completionRoom(t)
	ctx := t.Context()
	read := valueobject.Completion{Source: "session", ID: "read", Status: "exited"}
	waiting := valueobject.Completion{Source: "session", ID: "waiting", Status: "exited"}
	appendMsgs(t, r, "c_finish", "one")
	if _, err := r.SaveCompletions(ctx, "c_finish", []valueobject.Completion{read, waiting}); err != nil {
		t.Fatal(err)
	}
	if err := r.AcknowledgeCompletions(ctx, "c_finish", []valueobject.Completion{read}); err != nil {
		t.Fatal(err)
	}
	appendMsgs(t, r, "c_finish", "two", "three")
	sum, err := entity.NewMessage(enum.RoleUser, "S")
	if err != nil {
		t.Fatal(err)
	}
	if err := compactAt(t, r, "c_finish", sum, 2); err != nil {
		t.Fatal(err)
	}
	active, err := os.ReadFile(filepath.Join(root, "c_finish", activeFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(active), `"id":"read"`) || !strings.Contains(string(active), `"id":"waiting"`) {
		t.Fatalf("active after compact:\n%s", active)
	}
	for _, repo := range []*ConversationRepository{r, NewConversationRepository(root)} {
		pending, err := repo.PendingCompletions(ctx, "c_finish")
		if err != nil || len(pending) != 1 || pending[0].ID != "waiting" {
			t.Fatalf("pending after compact = %+v, %v", pending, err)
		}
		if added, err := repo.SaveCompletions(ctx, "c_finish", []valueobject.Completion{read, waiting}); err != nil || added {
			t.Fatalf("a known finish was parked again: %v %v", added, err)
		}
	}
}

// Two processes share a store: each must see what the other appended, and a
// file another one replaced is read again.
func TestTailFollowsAnotherProcess(t *testing.T) {
	a, root := completionRoom(t)
	b := NewConversationRepository(root)
	ctx := t.Context()
	c := func(id string) []valueobject.Completion {
		return []valueobject.Completion{{Source: "session", ID: id, Status: "exited"}}
	}
	ids := func(r *ConversationRepository) string {
		t.Helper()
		pending, err := r.PendingCompletions(ctx, "c_finish")
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range pending {
			out = append(out, p.ID)
		}
		return strings.Join(out, ",")
	}
	appendMsgs(t, a, "c_finish", "one", "two")
	if _, err := a.SaveCompletions(ctx, "c_finish", c("1")); err != nil {
		t.Fatal(err)
	}
	if got := ids(b); got != "1" {
		t.Fatalf("b sees %q", got)
	}
	if _, err := b.SaveCompletions(ctx, "c_finish", c("2")); err != nil {
		t.Fatal(err)
	}
	if got := ids(a); got != "1,2" {
		t.Fatalf("a sees %q", got)
	}
	// b cuts the history back to its first message: a's memory of the file is
	// worth nothing now.
	if err := b.RewriteFrom(ctx, "c_finish", msgIDs(t, b, "c_finish")[0], valueobject.UserInput{Text: "one*"}); err != nil {
		t.Fatal(err)
	}
	if err := b.AcknowledgeCompletions(ctx, "c_finish", c("1")); err != nil {
		t.Fatal(err)
	}
	if got := ids(a); got != "2" {
		t.Fatalf("a sees %q after b replaced the file", got)
	}
}

// A crash cuts the last line short. It is not a finish, and the next one lands
// on a clean line.
func TestTornCompletionLineIsNotAFinish(t *testing.T) {
	r, root := completionRoom(t)
	ctx := t.Context()
	one := []valueobject.Completion{{Source: "session", ID: "1", Status: "exited"}}
	if _, err := r.SaveCompletions(ctx, "c_finish", one); err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(root, "c_finish", activeFile)
	f, err := os.OpenFile(active, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"completion","completion":{"source":"ses`); err != nil {
		t.Fatal(err)
	}
	f.Close()
	for _, repo := range []*ConversationRepository{r, NewConversationRepository(root)} {
		if pending, err := repo.PendingCompletions(ctx, "c_finish"); err != nil || len(pending) != 1 {
			t.Fatalf("pending over a torn line = %+v, %v", pending, err)
		}
	}
	if added, err := r.SaveCompletions(ctx, "c_finish", []valueobject.Completion{{Source: "session", ID: "2", Status: "exited"}}); err != nil || !added {
		t.Fatalf("save after a torn line: %v %v", added, err)
	}
	for _, repo := range []*ConversationRepository{r, NewConversationRepository(root)} {
		if pending, err := repo.PendingCompletions(ctx, "c_finish"); err != nil || len(pending) != 2 {
			t.Fatalf("pending after the torn line = %+v, %v", pending, err)
		}
	}
}

// Damage in the middle is said out loud: a finish nobody can read must never
// look like a room that finished nothing.
func TestPendingCompletionsReportsACorruptHistory(t *testing.T) {
	r, root := completionRoom(t)
	path := filepath.Join(root, "c_finish", activeFile)
	if err := os.WriteFile(path, []byte("{not json\n{\"type\":\"completion_read\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.PendingCompletions(t.Context(), "c_finish"); err == nil {
		t.Fatal("a corrupt history read as empty")
	}
}
