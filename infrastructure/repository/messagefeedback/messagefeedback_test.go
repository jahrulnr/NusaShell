package repomessagefeedback

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func open(t *testing.T) (*Repository, func()) {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	return New(db), func() { db.Close() }
}

func rating(t *testing.T, verdict, reason string, at time.Time) valueobject.MessageFeedback {
	t.Helper()
	fb, err := valueobject.NewMessageFeedback(verdict, reason, at)
	if err != nil {
		t.Fatal(err)
	}
	return fb
}

func TestSetGetReplace(t *testing.T) {
	ctx := t.Context()
	r, done := open(t)
	defer done()
	key := drepo.MessageFeedbackKey{ConversationID: "c_1", MessageID: "m_1"}

	if _, err := r.Get(ctx, key); !errors.Is(err, drepo.ErrMessageFeedbackNotFound) {
		t.Fatalf("missing rating: %v", err)
	}

	first := rating(t, "like", "clear answer", time.UnixMilli(1_000))
	if err := r.Set(ctx, key, first); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if got.Verdict().String() != "like" || got.Reason() != "clear answer" || !got.UpdatedAt().Equal(first.UpdatedAt()) {
		t.Fatalf("stored rating = %q/%q @%v", got.Verdict(), got.Reason(), got.UpdatedAt())
	}
	if !got.Pending() {
		t.Fatal("a fresh rating with a reason must be pending")
	}

	// A replaced rating moves updated_at and resets processed_at: the
	// changed verdict must be read again.
	if err := r.MarkProcessed(ctx, []drepo.MessageFeedbackKey{key}, time.UnixMilli(2_000)); err != nil {
		t.Fatal(err)
	}
	second := rating(t, "dislike", "missed the point", time.UnixMilli(3_000))
	if err := r.Set(ctx, key, second); err != nil {
		t.Fatal(err)
	}
	got, err = r.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if got.Verdict().String() != "dislike" || got.Reason() != "missed the point" {
		t.Fatalf("replaced rating = %q/%q", got.Verdict(), got.Reason())
	}
	if !got.UpdatedAt().Equal(second.UpdatedAt()) || !got.ProcessedAt().IsZero() || !got.Pending() {
		t.Fatalf("replace kept old stamps: updated=%v processed=%v", got.UpdatedAt(), got.ProcessedAt())
	}
	// created_at stays the first rating's stamp across a replace.
	var created int64
	if err := r.db.QueryRow(`SELECT created_at FROM message_feedback
		WHERE conversation_id = ? AND message_id = ?`, key.ConversationID, key.MessageID).Scan(&created); err != nil {
		t.Fatal(err)
	}
	if created != first.UpdatedAt().UnixMilli() {
		t.Fatalf("created_at moved to %d on replace", created)
	}
}

func TestPendingOrderLimitAndMarkProcessed(t *testing.T) {
	ctx := t.Context()
	r, done := open(t)
	defer done()

	rows := []struct {
		key  drepo.MessageFeedbackKey
		fb   valueobject.MessageFeedback
		want bool // pending after seeding
	}{
		{drepo.MessageFeedbackKey{ConversationID: "c_1", MessageID: "m_old"}, rating(t, "dislike", "oldest", time.UnixMilli(1_000)), true},
		{drepo.MessageFeedbackKey{ConversationID: "c_1", MessageID: "m_mid"}, rating(t, "like", "middle", time.UnixMilli(2_000)), true},
		{drepo.MessageFeedbackKey{ConversationID: "c_1", MessageID: "m_new"}, rating(t, "like", "newest", time.UnixMilli(3_000)), true},
		{drepo.MessageFeedbackKey{ConversationID: "c_1", MessageID: "m_noreason"}, rating(t, "like", "", time.UnixMilli(500)), false},
		{drepo.MessageFeedbackKey{ConversationID: "c_2", MessageID: "m_other"}, rating(t, "dislike", "other thread", time.UnixMilli(250)), false},
	}
	for _, row := range rows {
		if err := r.Set(ctx, row.key, row.fb); err != nil {
			t.Fatal(err)
		}
	}
	// Pending spans threads; process the other thread's rating so only
	// c_1's three reasoned ratings are pending.
	if err := r.MarkProcessed(ctx, []drepo.MessageFeedbackKey{rows[4].key}, time.UnixMilli(4_000)); err != nil {
		t.Fatal(err)
	}

	pending, err := r.Pending(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 2 {
		t.Fatalf("pending limit = %d rows", len(pending))
	}
	if pending[0].Key.MessageID != "m_old" || pending[1].Key.MessageID != "m_mid" {
		t.Fatalf("pending order = %s, %s", pending[0].Key.MessageID, pending[1].Key.MessageID)
	}
	if pending[0].Key.ConversationID != "c_1" || !pending[0].Feedback.Pending() {
		t.Fatalf("pending row = %+v", pending[0])
	}

	all, err := r.Pending(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[2].Key.MessageID != "m_new" {
		t.Fatalf("pending all = %d rows, last %s", len(all), all[len(all)-1].Key.MessageID)
	}

	at := time.UnixMilli(9_000)
	if err := r.MarkProcessed(ctx, []drepo.MessageFeedbackKey{all[0].Key, all[1].Key}, at); err != nil {
		t.Fatal(err)
	}
	pending, err = r.Pending(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Key.MessageID != "m_new" {
		t.Fatalf("after mark pending = %+v", pending)
	}
	got, err := r.Get(ctx, all[0].Key)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ProcessedAt().Equal(at) || got.Pending() {
		t.Fatalf("marked rating processed=%v pending=%v", got.ProcessedAt(), got.Pending())
	}
	// Marking a key with no rating is a no-op, not an error.
	if err := r.MarkProcessed(ctx, []drepo.MessageFeedbackKey{drepo.MessageFeedbackKey{ConversationID: "c_1", MessageID: "m_missing"}}, at); err != nil {
		t.Fatal(err)
	}
	if err := r.MarkProcessed(ctx, nil, at); err != nil {
		t.Fatal(err)
	}
}

func TestForConversationAndDelete(t *testing.T) {
	ctx := t.Context()
	r, done := open(t)
	defer done()

	for _, key := range []drepo.MessageFeedbackKey{
		drepo.MessageFeedbackKey{ConversationID: "c_1", MessageID: "m_1"}, drepo.MessageFeedbackKey{ConversationID: "c_1", MessageID: "m_2"}, drepo.MessageFeedbackKey{ConversationID: "c_2", MessageID: "m_9"},
	} {
		if err := r.Set(ctx, key, rating(t, "like", "", time.UnixMilli(1_000))); err != nil {
			t.Fatal(err)
		}
	}
	got, err := r.ForConversation(ctx, "c_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["m_1"].Verdict().String() != "like" || got["m_2"].Verdict().String() != "like" {
		t.Fatalf("for conversation = %+v", got)
	}
	if _, ok := got["m_9"]; ok {
		t.Fatal("other thread's rating leaked")
	}

	// Deleting a missing rating is not an error.
	if err := r.Delete(ctx, drepo.MessageFeedbackKey{ConversationID: "c_1", MessageID: "m_missing"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(ctx, drepo.MessageFeedbackKey{ConversationID: "c_1", MessageID: "m_1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Get(ctx, drepo.MessageFeedbackKey{ConversationID: "c_1", MessageID: "m_1"}); !errors.Is(err, drepo.ErrMessageFeedbackNotFound) {
		t.Fatalf("deleted rating still there: %v", err)
	}

	n, err := r.DeleteConversation(ctx, "c_1")
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("DeleteConversation removed %d, want 1", n)
	}
	got, err = r.ForConversation(ctx, "c_1")
	if err != nil || len(got) != 0 {
		t.Fatalf("after delete = %+v (%v)", got, err)
	}
	if _, err := r.Get(ctx, drepo.MessageFeedbackKey{ConversationID: "c_2", MessageID: "m_9"}); err != nil {
		t.Fatalf("other thread's rating lost: %v", err)
	}
	n, err = r.DeleteConversation(ctx, "c_1")
	if err != nil || n != 0 {
		t.Fatalf("second DeleteConversation = %d (%v)", n, err)
	}
}
