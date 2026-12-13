package repoconversation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A delivery patch folds onto its message when the history loads: files
// add up without repeats, a receipt only moves forward, and a rewrite that
// carries the message keeps what it recorded.
func TestRecordDelivery(t *testing.T) {
	repo := newRepo(t)
	ctx := t.Context()
	if err := repo.Save(ctx, newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	appendMsgs(t, repo, "c1", "u1", "u2")
	ids := msgIDs(t, repo, "c1")
	file, err := valueobject.NewAttachment("upload://up_1", "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	file.SetName("notes.txt")
	for _, step := range []struct {
		files   []valueobject.Attachment
		receipt valueobject.Receipt
	}{
		{[]valueobject.Attachment{file}, valueobject.ReceiptNone},
		{nil, valueobject.ReceiptRead},
		{[]valueobject.Attachment{file}, valueobject.ReceiptDelivered},
	} {
		if err := repo.RecordDelivery(ctx, "c1", ids[0], step.files, step.receipt); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.RecordDelivery(ctx, "c1", "msg_gone", nil, valueobject.ReceiptRead); err != nil {
		t.Fatal(err) // a patch for a message no longer here stays inert
	}
	all, err := repo.LoadAt(ctx, "c1", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := all[0]; len(got.SentFiles()) != 1 || got.SentFiles()[0].Name() != "notes.txt" || got.Receipt() != valueobject.ReceiptRead {
		t.Fatalf("delivery = %v %q", got.SentFiles(), got.Receipt())
	}
	if all[1].Receipt() != valueobject.ReceiptNone || len(all[1].SentFiles()) != 0 {
		t.Fatal("the patch landed on another message")
	}
	// Rewriting the later line re-encodes the kept one with its delivery.
	if err := repo.RewriteFrom(ctx, "c1", ids[1], valueobject.UserInput{Text: "u2*"}); err != nil {
		t.Fatal(err)
	}
	if all, _ = repo.LoadAt(ctx, "c1", 0, 0); all[0].Receipt() != valueobject.ReceiptRead || len(all[0].SentFiles()) != 1 {
		t.Fatalf("after rewrite = %v %q", all[0].SentFiles(), all[0].Receipt())
	}
}

// A refused chat is part of the reply's own record: failures append in
// order, a second refusal of the same channel and chat replaces the reason,
// and a rewrite that keeps the message re-encodes them with it.
func TestRecordDeliveryFailure(t *testing.T) {
	repo := newRepo(t)
	ctx := t.Context()
	if err := repo.Save(ctx, newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	appendMsgs(t, repo, "c1", "u1", "u2")
	ids := msgIDs(t, repo, "c1")
	fail := func(channel, chat, reason string) {
		t.Helper()
		if err := repo.RecordDeliveryFailure(ctx, "c1", ids[0], valueobject.DeliveryFailure{Channel: channel, Chat: chat, Reason: reason}); err != nil {
			t.Fatal(err)
		}
	}
	fail("telegram", "42", "rate limited")
	fail("whatsapp", "", "connection reset")
	fail("telegram", "42", "blocked")
	if err := repo.RecordDeliveryFailure(ctx, "c1", "msg_gone", valueobject.DeliveryFailure{Channel: "telegram", Reason: "x"}); err == nil {
		t.Fatal("a failure for a message no longer in the live tail must report not found")
	}
	all, err := repo.LoadAt(ctx, "c1", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := all[0].DeliveryFailures()
	if len(got) != 2 {
		t.Fatalf("failures = %v", got)
	}
	if got[0].Channel != "telegram" || got[0].Chat != "42" || got[0].Reason != "blocked" {
		t.Fatalf("first failure = %+v", got[0])
	}
	if got[1].Channel != "whatsapp" || got[1].Reason != "connection reset" {
		t.Fatalf("second failure = %+v", got[1])
	}
	if n := len(all[1].DeliveryFailures()); n != 0 {
		t.Fatal("the failure landed on another message")
	}
	if err := repo.RewriteFrom(ctx, "c1", ids[1], valueobject.UserInput{Text: "u2*"}); err != nil {
		t.Fatal(err)
	}
	if all, _ = repo.LoadAt(ctx, "c1", 0, 0); len(all[0].DeliveryFailures()) != 2 || all[0].DeliveryFailures()[0].Reason != "blocked" {
		t.Fatalf("after rewrite = %v", all[0].DeliveryFailures())
	}
}

// A stored failure with no reason is a corrupt record: the room cannot say
// what refused the reply, so the history refuses to load it.
func TestDeliveryFailureRecordValidation(t *testing.T) {
	repo := newRepo(t)
	ctx := t.Context()
	if err := repo.Save(ctx, newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	r := repo.(*ConversationRepository)
	line := `{"type":"message","data":{"id":"m1","role":"assistant","content":"the reply","createdAt":"2025-01-01T00:00:00Z","deliveryFailures":[{"channel":"telegram","chat":"42","reason":""}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(r.convDir("c1"), activeFile), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.LoadAt(ctx, "c1", 0, 0); err == nil || !strings.Contains(err.Error(), "delivery failure") {
		t.Fatalf("LoadAt = %v, want the corrupt failure refused", err)
	}
}
