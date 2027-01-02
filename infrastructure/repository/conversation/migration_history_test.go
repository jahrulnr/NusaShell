package repoconversation

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const (
	oldReplyHead = `{"head":{"messageId":"m_old","author":{"agentId":"agent-1","providerId":"prov-1","modelId":"model-1"},"createdAt":"2025-01-02T03:04:05Z"},"part":{"kind":"text","text":"halo "}}`
	oldToolHead  = `{"head":{"messageId":"m_calls","author":{},"createdAt":"2025-01-02T03:04:05Z","toolCallId":"call-1"},"callId":"call-1","output":"baris satu\n"}`
)

// oldRoom is a room as a released version left it: a question, a reply waiting
// for its calls' output, and the files beside the history.
func oldRoom(t *testing.T, journal, book string) (r *ConversationRepository, storageDir string) {
	t.Helper()
	storageDir = t.TempDir()
	r = NewConversationRepository(filepath.Join(storageDir, "conversations"))
	if err := r.Save(t.Context(), newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	appendMsgs(t, r, "c1", "question")
	msg := streamAssistantMsg(t, "")
	msg.SetID("m_calls")
	msg.AddToolCall(*streamCall(t, "call-1", `{}`))
	if _, err := r.AppendMessage(t.Context(), "c1", msg); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{storedStreamJournal: journal, storedCompletionBook: book} {
		if body != "" {
			if err := os.WriteFile(filepath.Join(r.convDir("c1"), name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return r, storageDir
}

func migrateOld(t *testing.T, r *ConversationRepository, storageDir string) (backup string) {
	t.Helper()
	backup = t.TempDir()
	if err := migrateOneHistory(t.Context(), storageDir, backup); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{storedStreamJournal, storedCompletionBook} {
		if _, err := os.Stat(filepath.Join(r.convDir("c1"), name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s is still there: %v", name, err)
		}
	}
	after := activeText(t, r, "c1")
	if err := migrateOneHistory(t.Context(), storageDir, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if activeText(t, r, "c1") != after {
		t.Fatal("a second run changed the history")
	}
	return backup
}

// A reply a crash cut under the released version is an open stream under this
// one, its tokens joined, its torn last line gone.
func TestOneHistoryMovesAnInterruptedReply(t *testing.T) {
	r, storageDir := oldRoom(t, strings.Join([]string{
		oldReplyHead,
		`{"part":{"kind":"text","text":"tuan, "}}`,
		`{"part":{"kind":"text","text":"ini isinya"}}`,
		`{"part":{"kind":"reasoning","text":"hmm"}}`,
		`{"call":{"id":"x1","name":"exec","input":"{}","type":"origin"}}`,
		`{"callId":"x1","output":"a"}`,
		`{"callId":"x1","output":"b"}`,
		`{"callId":"x1","result":false}`,
		`{"part":{"kind":"te`,
	}, "\n"), "")
	backup := migrateOld(t, r, storageDir)
	got := openStreams(t, r, "c1")
	if len(got) != 1 || got[0].Head.MessageID != "m_old" || got[0].Head.Author.ModelID != "model-1" || got[0].Head.CreatedAt.IsZero() {
		t.Fatalf("open streams = %+v", got)
	}
	p := got[0].Pieces
	if len(p) != 5 || p[0].Part.Text != "halo tuan, ini isinya" || p[1].Part.Text != "hmm" || p[2].Call.ID() != "x1" || p[3].Output != "ab" || p[4].Result == nil {
		t.Fatalf("pieces = %+v", p)
	}
	for _, name := range []string{activeFile, storedStreamJournal} {
		if _, err := os.Stat(filepath.Join(backup, "c1", name)); err != nil {
			t.Fatalf("no backup of %s: %v", name, err)
		}
	}
	if msgs := history(t, r, "c1"); len(msgs) != 2 {
		t.Fatalf("history = %d messages", len(msgs))
	}
}

func TestOneHistoryMovesAnInterruptedToolOutput(t *testing.T) {
	r, storageDir := oldRoom(t, oldToolHead+"\n"+`{"callId":"call-1","output":"baris dua"}`+"\n", "")
	migrateOld(t, r, storageDir)
	got := openStreams(t, r, "c1")
	if len(got) != 1 || got[0].Head.ToolCallID != "call-1" || len(got[0].Pieces) != 1 || got[0].Pieces[0].Output != "baris satu\nbaris dua" {
		t.Fatalf("open streams = %+v", got)
	}
}

// A journal whose reply or output reached the history was only waiting to be
// removed.
func TestOneHistoryDropsACommittedJournal(t *testing.T) {
	for name, journal := range map[string]string{"reply": oldReplyHead, "output": oldToolHead, "empty": " \n", "torn": `{"head":{"mess`} {
		t.Run(name, func(t *testing.T) {
			r, storageDir := oldRoom(t, journal, "")
			msg := streamAssistantMsg(t, "halo tuan")
			msg.SetID("m_old")
			if _, err := r.AppendMessage(t.Context(), "c1", msg); err != nil {
				t.Fatal(err)
			}
			if err := r.UpdateToolCallOutput(t.Context(), "c1", patchCall(t, "call-1", "selesai")); err != nil {
				t.Fatal(err)
			}
			before := activeText(t, r, "c1")
			migrateOld(t, r, storageDir)
			if activeText(t, r, "c1") != before {
				t.Fatalf("history changed:\n%s", activeText(t, r, "c1"))
			}
		})
	}
}

// A journal damaged in the middle kept the released version from starting. It
// is said, and nothing is touched.
func TestOneHistoryRefusesADamagedJournal(t *testing.T) {
	for name, journal := range map[string]string{
		"middle":  oldReplyHead + "\n{broken\n" + `{"part":{"kind":"text","text":"x"}}` + "\n",
		"no head": `{"part":{"kind":"text","text":"x"}}` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			r, storageDir := oldRoom(t, journal, "")
			before := activeText(t, r, "c1")
			if err := migrateOneHistory(t.Context(), storageDir, t.TempDir()); err == nil {
				t.Fatal("a damaged journal was moved")
			}
			if raw, err := os.ReadFile(filepath.Join(r.convDir("c1"), storedStreamJournal)); err != nil || string(raw) != journal {
				t.Fatalf("journal = %q, %v", raw, err)
			}
			if activeText(t, r, "c1") != before {
				t.Fatal("history changed")
			}
		})
	}
}

func TestOneHistoryMovesTheCompletions(t *testing.T) {
	r, storageDir := oldRoom(t, "", `{
  "seen":[{"source":"session","id":"read"},{"source":"sidekick","id":"s","occurrence":"turn:1"},{"source":"session","id":"receipted"}],
  "pending":[{"source":"session","id":"waiting","status":"exited","detail":"exit 0","at":"2025-01-02T03:04:05Z"},
             {"source":"sidekick","id":"s","occurrence":"turn:2","status":"completed","at":"2025-01-02T03:04:06Z"},
             {"source":"session","id":"receipted","status":"exited","at":"2025-01-02T03:04:07Z"}]}`)
	// The reminder that read this one landed, its acknowledgement did not.
	appendReceiptMsg(t, r, "c1", "reminder", valueobject.CompletionReceipt{Source: "session", ID: "receipted"})
	backup := migrateOld(t, r, storageDir)
	if _, err := os.Stat(filepath.Join(backup, "c1", storedCompletionBook)); err != nil {
		t.Fatal(err)
	}
	for _, repo := range []*ConversationRepository{r, NewConversationRepository(r.path)} {
		pending, err := repo.PendingCompletions(t.Context(), "c1")
		if err != nil || len(pending) != 2 || pending[0].ID != "waiting" || pending[0].Detail != "exit 0" || pending[1].Occurrence != "turn:2" {
			t.Fatalf("pending = %+v, %v", pending, err)
		}
		for _, c := range []valueobject.Completion{
			{Source: "session", ID: "read"}, {Source: "sidekick", ID: "s", Occurrence: "turn:1"},
			{Source: "session", ID: "receipted"}, {Source: "session", ID: "waiting"},
		} {
			if added, err := repo.SaveCompletions(t.Context(), "c1", []valueobject.Completion{c}); err != nil || added {
				t.Fatalf("%s was parked again: %v %v", c.Key(), added, err)
			}
		}
	}
}

// A crash between the rewrite and the removal leaves both. The rerun only
// removes.
func TestOneHistoryRerunAfterACrashAddsNothing(t *testing.T) {
	book := `{"seen":[{"source":"session","id":"read"}],"pending":[{"source":"session","id":"waiting","status":"exited","at":"2025-01-02T03:04:05Z"}]}`
	r, storageDir := oldRoom(t, oldReplyHead, book)
	migrateOld(t, r, storageDir)
	after := activeText(t, r, "c1")
	for name, body := range map[string]string{storedStreamJournal: oldReplyHead, storedCompletionBook: book} {
		if err := os.WriteFile(filepath.Join(r.convDir("c1"), name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	migrateOld(t, r, storageDir)
	if activeText(t, r, "c1") != after {
		t.Fatalf("history changed:\n%s", activeText(t, r, "c1"))
	}
}
