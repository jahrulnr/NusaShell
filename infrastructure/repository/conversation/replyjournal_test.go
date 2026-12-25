package repoconversation

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func streamTestHead() drepo.ReplyStreamHead {
	return drepo.ReplyStreamHead{
		MessageID: "m_stream1",
		Author: valueobject.Author{
			AgentID:    "agent-1",
			ProviderID: "prov-1",
			ModelID:    "model-1",
		},
		CreatedAt: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
	}
}

func TestReplyStreamRoundtrip(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()
	head := streamTestHead()

	if err := r.BeginReplyStream(ctx, id, head, drepo.ReplyStreamPiece{
		Part: &entity.MessagePart{Kind: entity.MessagePartText, Text: "hello"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.AppendReplyStream(ctx, id, drepo.ReplyStreamPiece{
		Part: &entity.MessagePart{Kind: entity.MessagePartReasoning, Text: "thinking"},
	}); err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("call-1", "search", `{"q":"x"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	call.SetTitle("Search files")
	call.SetKind("read")
	call.SetOptionalContent("gemini.thought_signature", "sig123")
	if err := r.AppendReplyStream(ctx, id, drepo.ReplyStreamPiece{Call: &call}); err != nil {
		t.Fatal(err)
	}
	if err := r.AppendReplyStream(ctx, id, drepo.ReplyStreamPiece{CallID: "call-1", Output: "found 3"}); err != nil {
		t.Fatal(err)
	}
	failed := false
	if err := r.AppendReplyStream(ctx, id, drepo.ReplyStreamPiece{CallID: "call-1", Result: &failed}); err != nil {
		t.Fatal(err)
	}

	// A fresh repository reads the typed journal back from disk.
	gotHead, pieces, err := NewConversationRepository(r.path).ReadReplyStream(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if gotHead.MessageID != head.MessageID || !gotHead.CreatedAt.Equal(head.CreatedAt) ||
		gotHead.Author != head.Author {
		t.Fatalf("head = %+v, want %+v", gotHead, head)
	}
	if len(pieces) != 5 {
		t.Fatalf("pieces = %d, want 5", len(pieces))
	}
	if p := pieces[0].Part; p == nil || p.Kind != entity.MessagePartText || p.Text != "hello" {
		t.Fatalf("piece 0 = %+v", pieces[0])
	}
	if p := pieces[1].Part; p == nil || p.Kind != entity.MessagePartReasoning || p.Text != "thinking" {
		t.Fatalf("piece 1 = %+v", pieces[1])
	}
	c := pieces[2].Call
	if c == nil {
		t.Fatal("piece 2 lost the tool call")
	}
	if c.ID() != "call-1" || c.Name() != "search" || c.Type() != enum.TooltypeOrigin ||
		c.Title() != "Search files" || c.Kind() != "read" || c.Input() != `{"q":"x"}` ||
		c.OptionalContent()["gemini.thought_signature"] != "sig123" {
		t.Fatalf("call piece = %+v", *c)
	}
	if pieces[2].Part != nil || pieces[2].CallID != "" || pieces[2].Output != "" || pieces[2].Result != nil {
		t.Fatalf("call piece carries stray fields: %+v", pieces[2])
	}
	if pieces[3].CallID != "call-1" || pieces[3].Output != "found 3" || pieces[3].Result != nil || pieces[3].Part != nil {
		t.Fatalf("output piece = %+v", pieces[3])
	}
	if pieces[4].CallID != "call-1" || pieces[4].Result == nil || *pieces[4].Result != false ||
		pieces[4].Output != "" || pieces[4].Part != nil {
		t.Fatalf("result piece = %+v", pieces[4])
	}

	// The wire shape: one head+piece record, then one record per piece.
	raw, err := r.ReadStreamJournal(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 5 {
		t.Fatalf("journal records = %d, want 5", len(raw))
	}
	var first map[string]any
	if err := json.Unmarshal(raw[0], &first); err != nil {
		t.Fatal(err)
	}
	if _, ok := first["head"]; !ok {
		t.Fatalf("first record lacks head: %s", raw[0])
	}
	if _, ok := first["part"]; !ok {
		t.Fatalf("first record lacks its piece: %s", raw[0])
	}
}

func TestReplyStreamAbsentReadsEmpty(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()
	head, pieces, err := r.ReadReplyStream(ctx, id)
	if err != nil || head.MessageID != "" || pieces != nil {
		t.Fatalf("ReadReplyStream on absent journal = %+v, %v, %v", head, pieces, err)
	}
}

func TestReplyStreamRejectsInvalidWrites(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()
	head := streamTestHead()
	goodPart := &entity.MessagePart{Kind: entity.MessagePartText, Text: "x"}
	goodCall, err := entity.NewToolCall("call-1", "search", `{}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	tru := true

	badHeads := []drepo.ReplyStreamHead{
		{MessageID: "", Author: head.Author, CreatedAt: head.CreatedAt},
		{MessageID: "a/b", Author: head.Author, CreatedAt: head.CreatedAt},
		{MessageID: "m_ok", Author: head.Author}, // zero CreatedAt
	}
	for i, h := range badHeads {
		if err := r.BeginReplyStream(ctx, id, h, drepo.ReplyStreamPiece{Part: goodPart}); err == nil {
			t.Fatalf("Begin accepted bad head %d", i)
		}
	}
	if _, err := os.Stat(journalPath(r, id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected Begin left a journal: %v", err)
	}

	badPieces := map[string]drepo.ReplyStreamPiece{
		"empty":         {},
		"part+callID":   {Part: goodPart, CallID: "x"},
		"call+output":   {Call: &goodCall, Output: "o"},
		"part+result":   {Part: goodPart, Result: &tru},
		"bare callID":   {CallID: "x"},
		"output+result": {CallID: "x", Output: "o", Result: &tru},
		"output alone":  {Output: "o"},
		"result alone":  {Result: &tru},
	}
	if err := r.BeginReplyStream(ctx, id, head, drepo.ReplyStreamPiece{Part: goodPart}); err != nil {
		t.Fatal(err)
	}
	for name, p := range badPieces {
		if err := r.AppendReplyStream(ctx, id, p); err == nil {
			t.Fatalf("Append accepted %s", name)
		}
	}
	// A bad first piece refuses the Begin the same way.
	if err := r.ClearStreamJournal(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := r.BeginReplyStream(ctx, id, head, drepo.ReplyStreamPiece{}); err == nil {
		t.Fatal("Begin accepted an empty first piece")
	}
	if _, err := os.Stat(journalPath(r, id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected Begin left a journal: %v", err)
	}

	// And the untouched journal still reads as the single good record.
	if err := r.BeginReplyStream(ctx, id, head, drepo.ReplyStreamPiece{Part: goodPart}); err != nil {
		t.Fatal(err)
	}
	_, pieces, err := r.ReadReplyStream(ctx, id)
	if err != nil || len(pieces) != 1 {
		t.Fatalf("journal after rejected appends: %v pieces, %v", len(pieces), err)
	}
}

func TestReplyStreamReadMalformed(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()
	path := journalPath(r, id)

	goodHead := `"head":{"messageId":"m1","author":{"agentId":"a"},"createdAt":"2025-01-02T03:04:05Z"}`
	goodPart := `"part":{"kind":"text","text":"x"}`
	write := func(content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Absent and empty journals read as an empty stream, not an error.
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	head, pieces, err := r.ReadReplyStream(ctx, id)
	if err != nil || head.MessageID != "" || pieces != nil {
		t.Fatalf("absent journal = %+v, %v, %v", head, pieces, err)
	}
	write("")
	if _, _, err := r.ReadReplyStream(ctx, id); err != nil {
		t.Fatalf("empty journal: %v", err)
	}

	first := `{` + goodHead + `,` + goodPart + `}`
	cases := map[string]string{
		"piece before head":      `{"part":{"kind":"text","text":"x"}}`,
		"head without piece":     `{` + goodHead + `}`,
		"empty object":           `{}`,
		"second head":            first + "\n" + `{` + goodHead + `,` + goodPart + `}`,
		"empty record mid":       first + "\n{}\n" + `{"part":{"kind":"text","text":"y"}}`,
		"empty record last":      first + "\n{}",
		"bad messageId":          `{"head":{"messageId":"a/b","author":{},"createdAt":"2025-01-02T03:04:05Z"},"part":{"kind":"text","text":"x"}}`,
		"zero createdAt":         `{"head":{"messageId":"m1","author":{},"createdAt":"0001-01-01T00:00:00Z"},"part":{"kind":"text","text":"x"}}`,
		"bare callId":            first + "\n" + `{"callId":"c1"}`,
		"output and result":      first + "\n" + `{"callId":"c1","output":"o","result":true}`,
		"output without callId":  first + "\n" + `{"output":"o"}`,
		"result without callId":  first + "\n" + `{"result":false}`,
		"part mixed with callId": first + "\n" + `{"part":{"kind":"text","text":"y"},"callId":"c1"}`,
		"part mixed with output": first + "\n" + `{"part":{"kind":"text","text":"y"},"output":"o"}`,
		"call mixed with result": first + "\n" + `{"call":{"id":"c1","name":"n","input":"{}","type":"origin"},"result":true}`,
		"empty output chunk":     first + "\n" + `{"callId":"c1","output":""}`,
	}
	for name, content := range cases {
		write(content)
		if _, _, err := r.ReadReplyStream(ctx, id); err == nil {
			t.Fatalf("%s: ReadReplyStream accepted the journal", name)
		}
	}
}

func streamAssistantMsg(t *testing.T, text string) entity.Message {
	t.Helper()
	m, err := entity.NewMessage(enum.RoleAssistant, text)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestPersistStreamMessageIdempotent(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()

	// One user line first so the counters have somewhere to sit.
	user, err := entity.NewMessage(enum.RoleUser, "question")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.AppendMessage(ctx, id, user); err != nil {
		t.Fatal(err)
	}

	msg := streamAssistantMsg(t, "streamed reply")
	inserted, err := r.PersistStreamMessage(ctx, id, msg)
	if err != nil || !inserted {
		t.Fatalf("PersistStreamMessage = %v, %v; want inserted", inserted, err)
	}
	info, err := r.Info(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if info.MessageCount != 2 || info.ActiveCount != 2 {
		t.Fatalf("counts after persist = %d/%d, want 2/2", info.MessageCount, info.ActiveCount)
	}

	// A retry carrying the same id but different content is the same
	// canonical message: no second line, original bytes kept.
	dupe := streamAssistantMsg(t, "different text")
	dupe.SetID(msg.ID())
	inserted, err = r.PersistStreamMessage(ctx, id, dupe)
	if err != nil || inserted {
		t.Fatalf("retry = %v, %v; want inserted=false, nil", inserted, err)
	}
	msgs, err := r.LoadAt(ctx, id, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("history = %d messages, want 2", len(msgs))
	}
	if msgs[1].ID() != msg.ID() || msgs[1].Content() != "streamed reply" {
		t.Fatalf("canonical message = %q %q, want original id+content", msgs[1].ID(), msgs[1].Content())
	}
	info, err = r.Info(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if info.MessageCount != 2 || info.ActiveCount != 2 {
		t.Fatalf("counts after retry = %d/%d, want 2/2", info.MessageCount, info.ActiveCount)
	}
}

func TestPersistStreamMessageRepairsCounts(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()

	user, err := entity.NewMessage(enum.RoleUser, "question")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.AppendMessage(ctx, id, user); err != nil {
		t.Fatal(err)
	}

	// Simulate the crash between the history append and the metadata
	// write: the assistant line is in active.jsonl, meta still counts one.
	msg := streamAssistantMsg(t, "streamed reply")
	dir := r.convDir(id)
	if err := appendLine(filepath.Join(dir, activeFile), lineRecord{
		Type: lineMessage,
		Data: messageEnvelope(msg),
	}); err != nil {
		t.Fatal(err)
	}
	inserted, err := r.PersistStreamMessage(ctx, id, msg)
	if err != nil || inserted {
		t.Fatalf("repair persist = %v, %v; want inserted=false, nil", inserted, err)
	}
	info, err := r.Info(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if info.MessageCount != 2 || info.ActiveCount != 2 {
		t.Fatalf("counts after repair = %d/%d, want 2/2", info.MessageCount, info.ActiveCount)
	}
	msgs, err := r.LoadAt(ctx, id, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[1].ID() != msg.ID() {
		t.Fatalf("history after repair = %d messages, want the one canonical reply", len(msgs))
	}
}

func TestPersistStreamMessageRejectsBadInput(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()

	if _, err := r.PersistStreamMessage(ctx, id, streamAssistantMsg(t, "ok")); err != nil {
		t.Fatalf("persist on fresh room: %v", err)
	}
	user, err := entity.NewMessage(enum.RoleUser, "not assistant")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.PersistStreamMessage(ctx, id, user); err == nil {
		t.Fatal("PersistStreamMessage accepted a non-assistant message")
	}
	bad := streamAssistantMsg(t, "bad id")
	bad.SetID("a/b")
	if _, err := r.PersistStreamMessage(ctx, id, bad); err == nil {
		t.Fatal("PersistStreamMessage accepted an invalid message id")
	}
	if _, err := r.PersistStreamMessage(ctx, "a/b", streamAssistantMsg(t, "x")); err == nil {
		t.Fatal("PersistStreamMessage accepted an invalid conv id")
	}
	if _, err := r.PersistStreamMessage(ctx, "ghost", streamAssistantMsg(t, "x")); err == nil {
		t.Fatal("PersistStreamMessage accepted a missing room")
	}
}

func TestPersistStreamMessageRejectsInconsistentMeta(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()

	// One real line so active.jsonl exists — readMeta insists on it once
	// the metadata claims active messages.
	user, err := entity.NewMessage(enum.RoleUser, "question")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.AppendMessage(ctx, id, user); err != nil {
		t.Fatal(err)
	}

	// Corrupt the stored counts by hand: metadata claiming more active
	// messages than the tail holds must refuse, not paper over.
	meta, err := r.readMeta(id)
	if err != nil {
		t.Fatal(err)
	}
	meta.ActiveCount = 5
	meta.MessageCount = 5
	if err := r.writeMeta(id, meta); err != nil {
		t.Fatal(err)
	}
	if _, err := r.PersistStreamMessage(ctx, id, streamAssistantMsg(t, "x")); err == nil {
		t.Fatal("persist accepted an undercounted active tail")
	}

	// A negative sealed derivation is inconsistent metadata too.
	meta, err = r.readMeta(id)
	if err != nil {
		t.Fatal(err)
	}
	meta.MessageCount = 0
	meta.ActiveCount = 0
	if err := r.writeMeta(id, meta); err != nil {
		t.Fatal(err)
	}
	// Now fake sealed-negative: fewer total than active by hand is not
	// reachable through writeMeta callers, so write the raw file instead.
	raw, err := os.ReadFile(filepath.Join(r.convDir(id), metaFile))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc["messageCount"] = 1
	doc["activeCount"] = 5
	fixed, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.convDir(id), metaFile), fixed, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.PersistStreamMessage(ctx, id, streamAssistantMsg(t, "x")); err == nil {
		t.Fatal("persist accepted a negative sealed derivation")
	}
}

func TestReplyStreamInvisibleToHistoryReaders(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()

	user, err := entity.NewMessage(enum.RoleUser, "question")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.AppendMessage(ctx, id, user); err != nil {
		t.Fatal(err)
	}
	if err := r.BeginReplyStream(ctx, id, streamTestHead(), drepo.ReplyStreamPiece{
		Part: &entity.MessagePart{Kind: entity.MessagePartText, Text: "partial"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.AppendReplyStream(ctx, id, drepo.ReplyStreamPiece{
		Part: &entity.MessagePart{Kind: entity.MessagePartText, Text: " more"},
	}); err != nil {
		t.Fatal(err)
	}

	// Ordinary readers see only canonical history — the journal is the
	// in-flight shadow, never folded into Load/LoadAt/Info counts.
	msgs, err := r.LoadAt(ctx, id, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Role() != enum.RoleUser {
		t.Fatalf("LoadAt folded the journal: %+v", msgs)
	}
	info, err := r.Info(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if info.MessageCount != 1 {
		t.Fatalf("Info counted journal pieces: %d", info.MessageCount)
	}
}

func TestReplyStreamSnapshotRetainsPendingJournal(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()

	if err := r.BeginReplyStream(ctx, id, streamTestHead(), drepo.ReplyStreamPiece{
		Part: &entity.MessagePart{Kind: entity.MessagePartText, Text: "first"},
	}); err != nil {
		t.Fatal(err)
	}

	// Snapshot under the store lock, then keep streaming: the backup must
	// hold the journal exactly as it stood at snapshot time.
	dst := filepath.Join(t.TempDir(), id)
	if err := r.SnapshotRoom(ctx, id, dst); err != nil {
		t.Fatal(err)
	}
	if err := r.AppendReplyStream(ctx, id, drepo.ReplyStreamPiece{
		Part: &entity.MessagePart{Kind: entity.MessagePartText, Text: "second"},
	}); err != nil {
		t.Fatal(err)
	}

	backupRoot := filepath.Dir(dst)
	backup := NewConversationRepository(backupRoot)
	bHead, bPieces, err := backup.ReadReplyStream(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if bHead.MessageID != streamTestHead().MessageID || len(bPieces) != 1 ||
		bPieces[0].Part == nil || bPieces[0].Part.Text != "first" {
		t.Fatalf("backup journal = %+v / %d pieces, want head + first piece only", bHead, len(bPieces))
	}

	// The live room kept both pieces.
	_, pieces, err := r.ReadReplyStream(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(pieces) != 2 {
		t.Fatalf("live journal pieces = %d, want 2", len(pieces))
	}
}

// A tool-preview journal (#302) binds every piece to the head's call:
// output chunks for that call only — no parts, no introductions, no
// verdicts. Begin validates the first piece; Read re-validates the whole
// stream, so a piece that slipped past Append still reads as corruption.
func TestReplyStreamToolPreviewValidation(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()
	head := streamTestHead()
	head.ToolCallID = "call-1"

	badFirst := []drepo.ReplyStreamPiece{
		{CallID: "call-1"},                                     // no output
		{CallID: "call-2", Output: "x"},                        // wrong call
		{CallID: "call-1", Output: "x", Result: boolPtr(true)}, // verdict is canonical-only
		{Part: &entity.MessagePart{Kind: entity.MessagePartText, Text: "x"}},
	}
	for i, p := range badFirst {
		if err := r.BeginReplyStream(ctx, id, head, p); err == nil {
			t.Fatalf("tool Begin accepted bad first piece %d", i)
		}
	}
	if _, err := os.Stat(journalPath(r, id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected tool Begin left a journal: %v", err)
	}

	if err := r.BeginReplyStream(ctx, id, head, drepo.ReplyStreamPiece{CallID: "call-1", Output: "chunk "}); err != nil {
		t.Fatal(err)
	}
	gotHead, pieces, err := r.ReadReplyStream(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if gotHead.ToolCallID != "call-1" || gotHead.MessageID != head.MessageID {
		t.Fatalf("tool head = %+v", gotHead)
	}
	if len(pieces) != 1 || pieces[0].CallID != "call-1" || pieces[0].Output != "chunk " {
		t.Fatalf("tool pieces = %+v", pieces)
	}

	// Pieces that pass generic validation but break the tool contract
	// append fine — Read is the gate that refuses them.
	call, err := entity.NewToolCall("call-9", "exec", `{}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []drepo.ReplyStreamPiece{
		{CallID: "call-2", Output: "wrong call"},
		{Call: &call},
	} {
		if err := r.AppendReplyStream(ctx, id, p); err != nil {
			t.Fatalf("generic Append refused a storable piece: %v", err)
		}
		if _, _, err := r.ReadReplyStream(ctx, id); err == nil {
			t.Fatal("Read accepted a tool-invalid piece")
		}
		if err := r.ClearStreamJournal(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err := r.BeginReplyStream(ctx, id, head, drepo.ReplyStreamPiece{CallID: "call-1", Output: "chunk "}); err != nil {
			t.Fatal(err)
		}
	}
}

func boolPtr(b bool) *bool { return &b }
