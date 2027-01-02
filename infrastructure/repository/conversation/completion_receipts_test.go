package repoconversation

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// appendReceiptMsg stores one user line carrying the given completion
// receipts — the shape a reminder line takes once a turn commits the
// occurrences it rendered.
func appendReceiptMsg(t *testing.T, repo *ConversationRepository, convID, text string, receipts ...valueobject.CompletionReceipt) entity.Message {
	t.Helper()
	m, err := entity.NewMessage(enum.RoleUser, text)
	if err != nil {
		t.Fatal(err)
	}
	m.SetCompletionReceipts(receipts)
	if _, err := repo.AppendMessage(t.Context(), convID, m); err != nil {
		t.Fatal(err)
	}
	return m
}

func receiptOf(c valueobject.Completion) valueobject.CompletionReceipt {
	return valueobject.CompletionReceipt{Source: c.Source, ID: c.ID, Occurrence: c.Occurrence}
}

// The receipts ride the message record additively: one occurrence and two
// distinct occurrences on one line both survive the store and come back
// attached to the same message, and a line without them writes no field.
func TestCompletionReceiptsRoundtrip(t *testing.T) {
	r, root := completionRoom(t)
	ctx := t.Context()
	c1 := valueobject.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t1", Status: "completed"}
	c2 := valueobject.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t2", Status: "completed"}
	appendReceiptMsg(t, r, "c_finish", "reminder one", receiptOf(c1))
	appendReceiptMsg(t, r, "c_finish", "reminder two", receiptOf(c1), receiptOf(c2),
		valueobject.CompletionReceipt{Source: "session", ID: "7"})
	plain, err := entity.NewMessage(enum.RoleUser, "no receipts")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.AppendMessage(ctx, "c_finish", plain); err != nil {
		t.Fatal(err)
	}

	conv, err := r.Load(ctx, "c_finish")
	if err != nil {
		t.Fatal(err)
	}
	msgs := conv.Messages()
	if len(msgs) != 3 {
		t.Fatalf("history = %d messages, want 3", len(msgs))
	}
	got1 := msgs[0].CompletionReceipts()
	if len(got1) != 1 || got1[0] != receiptOf(c1) {
		t.Fatalf("one receipt roundtrip = %+v", got1)
	}
	got2 := msgs[1].CompletionReceipts()
	if len(got2) != 3 || got2[0] != receiptOf(c1) || got2[1] != receiptOf(c2) ||
		got2[2] != (valueobject.CompletionReceipt{Source: "session", ID: "7"}) {
		t.Fatalf("three receipts roundtrip = %+v", got2)
	}
	if r := msgs[2].CompletionReceipts(); len(r) != 0 {
		t.Fatalf("plain message carried receipts: %+v", r)
	}

	// The stored shape is additive metadata on the message record —
	// source/id/occurrence per value, omitted entirely when empty.
	raw, err := os.ReadFile(filepath.Join(root, "c_finish", activeFile))
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
	var recs [3][]valueobject.CompletionReceipt
	for i, l := range lines {
		var lr lineRecord
		if err := json.Unmarshal(l, &lr); err != nil {
			t.Fatalf("line %d: %v", i, err)
		}
		recs[i] = lr.Data.CompletionReceipts
	}
	if len(recs[0]) != 1 || recs[0][0].Occurrence != "turn:t1" {
		t.Fatalf("stored receipts line 1 = %+v", recs[0])
	}
	if len(recs[1]) != 3 {
		t.Fatalf("stored receipts line 2 = %+v", recs[1])
	}
	if len(recs[2]) != 0 {
		t.Fatalf("plain line stored receipts: %+v", recs[2])
	}
	if !strings.Contains(string(lines[1]), `"completionReceipts"`) {
		t.Fatalf("receipt metadata missing from stored line:\n%s", lines[1])
	}
	if strings.Contains(string(lines[2]), `"completionReceipts"`) {
		t.Fatalf("empty receipts must be omitted:\n%s", lines[2])
	}
}

// The crash window: a reminder line committed carrying occurrence t1's
// receipt, but the acknowledgement never landed. The receipt alone says t1 was
// read, while occurrences with no committed reminder stay deliverable.
func TestPendingCompletionsRecoversCommittedReceipts(t *testing.T) {
	r, root := completionRoom(t)
	ctx := t.Context()
	pending := []valueobject.Completion{
		{Source: "sidekick", ID: "c_side", Occurrence: "turn:t1", Status: "completed"},
		{Source: "sidekick", ID: "c_side", Occurrence: "turn:t2", Status: "completed"},
		{Source: "session", ID: "7", Status: "exited"},
	}
	if _, err := r.SaveCompletions(ctx, "c_finish", pending); err != nil {
		t.Fatal(err)
	}
	// Only t1's reminder reached history; its ack died with the process.
	appendReceiptMsg(t, r, "c_finish", "reminder", receiptOf(pending[0]))

	// A fresh repository over the same tree is the restart.
	got, err := NewConversationRepository(root).PendingCompletions(ctx, "c_finish")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Occurrence != "turn:t2" || got[1].ID != "7" {
		t.Fatalf("pending after reconcile = %+v, want t2 and session 7 still deliverable", got)
	}
	// A producer replay of t1 must not park it again.
	again, err := r.SaveCompletions(ctx, "c_finish", []valueobject.Completion{pending[0]})
	if err != nil || again {
		t.Fatalf("committed occurrence re-parked: recorded=%v err=%v", again, err)
	}
}

// Even when the metadata half of AppendMessage fails, the committed line's
// receipt says the occurrence was read.
func TestCompletionReceiptSurvivesMetaWriteFailure(t *testing.T) {
	r, _ := completionRoom(t)
	ctx := t.Context()
	c1 := valueobject.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t1", Status: "completed"}
	if _, err := r.SaveCompletions(ctx, "c_finish", []valueobject.Completion{c1}); err != nil {
		t.Fatal(err)
	}
	blockAtomicWrites(t, metaFile)
	m, err := entity.NewMessage(enum.RoleUser, "reminder")
	if err != nil {
		t.Fatal(err)
	}
	m.SetCompletionReceipts([]valueobject.CompletionReceipt{receiptOf(c1)})
	persisted, err := r.AppendMessage(ctx, "c_finish", m)
	if err == nil || !persisted {
		t.Fatalf("AppendMessage = (%t, %v), want committed line plus metadata error", persisted, err)
	}
	pending, err := r.PendingCompletions(ctx, "c_finish")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("pending = %+v, want the receipted occurrence recovered", pending)
	}
}

// A compaction seals a finish together with the receipt that read it. Here the
// meta write fails after active.jsonl was already rewritten — the crash window
// between the two — and neither is in the active tail. Pending keeps only what
// no reminder ever carried.
func TestCompactSealsReadCompletionsWithTheirReceipts(t *testing.T) {
	r, root := completionRoom(t)
	ctx := t.Context()
	c1 := valueobject.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t1", Status: "completed"}
	c2 := valueobject.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t2", Status: "completed"}
	if _, err := r.SaveCompletions(ctx, "c_finish", []valueobject.Completion{c1, c2}); err != nil {
		t.Fatal(err)
	}
	appendMsgs(t, r, "c_finish", "first")
	appendReceiptMsg(t, r, "c_finish", "reminder", receiptOf(c1))
	appendMsgs(t, r, "c_finish", "second")

	blockAtomicWrites(t, metaFile)
	sum, err := entity.NewMessage(enum.RoleUser, "S")
	if err != nil {
		t.Fatal(err)
	}
	if err := compactAt(t, r, "c_finish", sum, 2); err == nil {
		t.Fatal("compact must fail while the meta write is blocked")
	}

	// The receipt line sealed into 0.jsonl; the active tail no longer
	// carries it.
	dir := filepath.Join(root, "c_finish")
	sealed, err := os.ReadFile(filepath.Join(dir, "0.jsonl"))
	if err != nil {
		t.Fatalf("sealed segment missing after the crashed compact: %v", err)
	}
	if !strings.Contains(string(sealed), `"completionReceipts"`) {
		t.Fatal("the receipt line did not seal with the prefix")
	}
	active, err := os.ReadFile(filepath.Join(dir, activeFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(active), `"completionReceipts"`) {
		t.Fatal("receipt line still active after compact")
	}

	pending, err := r.PendingCompletions(ctx, "c_finish")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Occurrence != "turn:t2" {
		t.Fatalf("pending after crashed compact = %+v, want only the unreceipted t2", pending)
	}
}

// A rewrite that drops the reminder line still keeps the occurrence read: the
// receipt it drops stays as a line of its own.
func TestRewriteFromKeepsDroppedReceiptsRead(t *testing.T) {
	r, _ := completionRoom(t)
	ctx := t.Context()
	c1 := valueobject.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t1", Status: "completed"}
	c2 := valueobject.Completion{Source: "sidekick", ID: "c_side", Occurrence: "turn:t2", Status: "completed"}
	if _, err := r.SaveCompletions(ctx, "c_finish", []valueobject.Completion{c1, c2}); err != nil {
		t.Fatal(err)
	}
	appendMsgs(t, r, "c_finish", "first", "second")
	// The reminder lands after the edit target, so the cut drops it.
	appendReceiptMsg(t, r, "c_finish", "reminder", receiptOf(c1))
	ids := msgIDs(t, r, "c_finish")

	if err := r.RewriteFrom(ctx, "c_finish", ids[1], valueobject.UserInput{Text: "second*"}); err != nil {
		t.Fatal(err)
	}
	pending, err := r.PendingCompletions(ctx, "c_finish")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Occurrence != "turn:t2" {
		t.Fatalf("pending after rewrite = %+v, want only the unreceipted t2", pending)
	}
}
