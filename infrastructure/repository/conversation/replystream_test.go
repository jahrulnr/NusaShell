package repoconversation

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func streamRepo(t *testing.T) (*ConversationRepository, string) {
	t.Helper()
	r := NewConversationRepository(t.TempDir())
	if err := r.Save(t.Context(), newConv(t, "c1")); err != nil {
		t.Fatal(err)
	}
	return r, "c1"
}

func streamTestHead() drepo.ReplyStreamHead {
	return drepo.ReplyStreamHead{
		MessageID: "m_stream1",
		Author:    valueobject.Author{AgentID: "agent-1", ProviderID: "prov-1", ModelID: "model-1"},
		CreatedAt: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
	}
}

func partPiece(kind, text string) drepo.ReplyStreamPiece {
	return drepo.ReplyStreamPiece{Part: &entity.MessagePart{Kind: kind, Text: text}}
}

func textPieces(texts ...string) []drepo.ReplyStreamPiece {
	var out []drepo.ReplyStreamPiece
	for _, text := range texts {
		out = append(out, partPiece(entity.MessagePartText, text))
	}
	return out
}

func mustJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func streamCall(t *testing.T, id, input string) *entity.ToolCall {
	t.Helper()
	call, err := entity.NewToolCall(id, "exec", input, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	return &call
}

// stream records a reply the way a turn does: the head with the first pieces,
// the rest in a later write.
func stream(t *testing.T, r *ConversationRepository, id string, head drepo.ReplyStreamHead, pieces ...drepo.ReplyStreamPiece) {
	t.Helper()
	if err := r.BeginReplyStream(t.Context(), id, head, pieces[:1]); err != nil {
		t.Fatal(err)
	}
	if len(pieces) > 1 {
		if err := r.AppendReplyStream(t.Context(), id, head, pieces[1:]); err != nil {
			t.Fatal(err)
		}
	}
}

func openStreams(t *testing.T, r *ConversationRepository, id string) []drepo.ReplyStream {
	t.Helper()
	out, err := r.OpenReplyStreams(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func activeText(t *testing.T, r *ConversationRepository, id string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(r.convDir(id), activeFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func history(t *testing.T, r *ConversationRepository, id string) []entity.Message {
	t.Helper()
	msgs, err := r.LoadAt(t.Context(), id, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

func commit(t *testing.T, r *ConversationRepository, id string, msg entity.Message) {
	t.Helper()
	if inserted, err := r.PersistStreamMessage(t.Context(), id, msg); err != nil || !inserted {
		t.Fatalf("PersistStreamMessage = %v, %v", inserted, err)
	}
}

func wantSameRecord(t *testing.T, got, want entity.Message) {
	t.Helper()
	g, err := json.Marshal(encodeMessage(got))
	if err != nil {
		t.Fatal(err)
	}
	w, err := json.Marshal(encodeMessage(want))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(g, w) {
		t.Fatalf("stored message differs:\n got %s\nwant %s", g, w)
	}
}

// What is written comes back piece by piece, from a process that never wrote
// it, and the message line closes the stream.
func TestReplyStreamIsOpenUntilItsMessage(t *testing.T) {
	r, id := streamRepo(t)
	head := streamTestHead()
	call := streamCall(t, "call-1", `{"q":"x"}`)
	call.SetTitle("Search files")
	call.SetKind("read")
	call.SetOptionalContent("gemini.thought_signature", "sig123")
	failed := false
	pieces := []drepo.ReplyStreamPiece{
		partPiece(entity.MessagePartText, "hello"),
		partPiece(entity.MessagePartReasoning, "thinking"),
		{Call: call},
		{CallID: "call-1", Output: "found 3"},
		{CallID: "call-1", Result: &failed},
	}
	stream(t, r, id, head, pieces...)

	for _, repo := range []*ConversationRepository{r, NewConversationRepository(r.path)} {
		got := openStreams(t, repo, id)
		if len(got) != 1 {
			t.Fatalf("open streams = %+v", got)
		}
		if h := got[0].Head; h.MessageID != head.MessageID || !h.CreatedAt.Equal(head.CreatedAt) || h.Author != head.Author || h.ToolCallID != "" {
			t.Fatalf("head = %+v, want %+v", h, head)
		}
		if len(got[0].Pieces) != len(pieces) {
			t.Fatalf("pieces = %+v", got[0].Pieces)
		}
		for i, p := range got[0].Pieces {
			want := pieces[i]
			if p.Call != nil && want.Call != nil {
				if mustJSON(encodeToolCall(*p.Call)) != mustJSON(encodeToolCall(*want.Call)) {
					t.Fatalf("call = %+v, want %+v", *p.Call, *want.Call)
				}
				p.Call, want.Call = nil, nil
			}
			if !reflect.DeepEqual(p, want) {
				t.Fatalf("piece %d = %+v, want %+v", i, p, want)
			}
		}
	}
	if msgs := history(t, r, id); len(msgs) != 0 {
		t.Fatalf("an open stream reads as %d messages", len(msgs))
	}
	info, err := r.Info(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if info.MessageCount != 0 {
		t.Fatalf("an open stream counts as %d messages", info.MessageCount)
	}

	msg := streamAssistantMsg(t, "hello")
	msg.SetID(head.MessageID)
	commit(t, r, id, msg)
	for _, repo := range []*ConversationRepository{r, NewConversationRepository(r.path)} {
		if got := openStreams(t, repo, id); len(got) != 0 {
			t.Fatalf("a committed stream is still open: %+v", got)
		}
	}
}

// The message line leaves the text to the lines before it, and reads back as
// exactly the message that was committed, wherever the reader stands.
func TestStreamedReplyIsWrittenOnce(t *testing.T) {
	r, id := streamRepo(t)
	appendMsgs(t, r, id, "question")
	text := strings.Repeat("kalimat panjang dengan — tanda dan \u2028 isi. ", 40)
	thought := strings.Repeat("berpikir dulu sebelum menjawab. ", 40)
	input := `{"command":"` + strings.Repeat("echo sangat-panjang; ", 20) + `"}`
	output := strings.Repeat("baris keluaran\n", 60)
	head := streamTestHead()
	done := false
	var pieces []drepo.ReplyStreamPiece
	runes := []rune(text)
	for i := 0; i < len(runes); i += 97 {
		pieces = append(pieces, partPiece(entity.MessagePartText, string(runes[i:min(i+97, len(runes))])))
	}
	pieces = append(pieces,
		partPiece(entity.MessagePartReasoning, thought),
		drepo.ReplyStreamPiece{Call: streamCall(t, "call-1", input)},
		drepo.ReplyStreamPiece{CallID: "call-1", Output: output[:300]},
		drepo.ReplyStreamPiece{CallID: "call-1", Output: output[300:]},
		drepo.ReplyStreamPiece{CallID: "call-1", Result: &done},
	)
	stream(t, r, id, head, pieces...)

	msg := streamAssistantMsg(t, text+" Selesai.")
	msg.SetID(head.MessageID)
	msg.SetAuthor(head.Author)
	call := streamCall(t, "call-1", input)
	call.SetOutput(output + "exit 0")
	msg.AddToolCall(*call)
	msg.SetParts([]entity.MessagePart{
		{Kind: entity.MessagePartText, Text: text},
		{Kind: entity.MessagePartReasoning, Text: thought},
		{Kind: entity.MessagePartToolCall, ToolCallID: "call-1"},
		{Kind: entity.MessagePartText, Text: " Selesai."},
	})
	before := len(activeText(t, r, id))
	commit(t, r, id, msg)
	if grew := len(activeText(t, r, id)) - before; grew > 700 {
		t.Fatalf("closing the reply wrote %d bytes for a reply of %d", grew, len(text)+len(thought)+len(output))
	}
	for _, repo := range []*ConversationRepository{r, NewConversationRepository(r.path)} {
		msgs := history(t, repo, id)
		if len(msgs) != 2 {
			t.Fatalf("history = %d messages", len(msgs))
		}
		wantSameRecord(t, msgs[1], msg)
		conv, err := repo.Load(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		wantSameRecord(t, conv.Messages()[1], msg)
	}
}

// The stream is a saving, never the truth: whatever a reply turned into is
// what the history answers.
func TestStreamedReplyNeverChangesTheMessage(t *testing.T) {
	long := strings.Repeat("isi jawaban yang cukup panjang ", 10)
	part := func(kind, text string) entity.MessagePart { return entity.MessagePart{Kind: kind, Text: text} }
	cases := map[string]struct {
		pieces  []drepo.ReplyStreamPiece
		content string
		parts   []entity.MessagePart
		calls   []*entity.ToolCall
	}{
		"rewritten at the end": {pieces: textPieces(long), content: "lain sama sekali " + long},
		"trimmed":              {pieces: textPieces("  " + long + "\n\n"), content: strings.TrimSpace(long)},
		"shorter":              {pieces: textPieces(long), content: long[:len(long)/2]},
		"empty":                {pieces: textPieces(long), content: ""},
		"half a character apart": {
			pieces: textPieces(long + "é"), content: long + "è",
		},
		"parts in another order": {
			pieces:  []drepo.ReplyStreamPiece{partPiece(entity.MessagePartReasoning, long), partPiece(entity.MessagePartText, long)},
			content: long,
			parts:   []entity.MessagePart{part(entity.MessagePartText, long), part(entity.MessagePartReasoning, long)},
		},
		"last part went on": {
			pieces: textPieces(long), content: long + "lanjut",
			parts: []entity.MessagePart{part(entity.MessagePartText, long+"lanjut"), part(entity.MessagePartReasoning, "akhir")},
		},
		"plan replaced": {
			pieces:  []drepo.ReplyStreamPiece{partPiece(entity.MessagePartPlan, long), partPiece(entity.MessagePartText, long), partPiece(entity.MessagePartPlan, "baru "+long)},
			content: long,
			parts:   []entity.MessagePart{part(entity.MessagePartPlan, "baru "+long), part(entity.MessagePartText, long)},
		},
		"call with another input": {
			pieces: []drepo.ReplyStreamPiece{
				{Call: streamCall(t, "a", `{"x":"`+long+`"}`)}, {CallID: "a", Output: long},
			},
			calls: []*entity.ToolCall{streamCall(t, "a", `{"y":"`+long+`"}`), streamCall(t, "b", `{}`)},
			parts: []entity.MessagePart{{Kind: entity.MessagePartToolCall, ToolCallID: "a"}, {Kind: entity.MessagePartToolCall, ToolCallID: "b"}},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r, id := streamRepo(t)
			stream(t, r, id, streamTestHead(), tc.pieces...)
			msg := streamAssistantMsg(t, "x")
			msg.SetContent(tc.content)
			msg.SetID(streamTestHead().MessageID)
			for i, c := range tc.calls {
				if i == 0 {
					c.SetOutput("keluaran lain")
					c.SetFailed(true)
				}
				msg.AddToolCall(*c)
			}
			if tc.parts != nil {
				msg.SetParts(tc.parts)
			}
			commit(t, r, id, msg)
			wantSameRecord(t, history(t, NewConversationRepository(r.path), id)[0], msg)
		})
	}
}

// A message line whose stream lines were damaged by hand is an error, not a
// shorter reply.
func TestStreamedReplyWithoutItsLinesIsCorrupt(t *testing.T) {
	r, id := streamRepo(t)
	long := strings.Repeat("isi jawaban ", 20)
	stream(t, r, id, streamTestHead(), textPieces(long, long)...)
	msg := streamAssistantMsg(t, long+long)
	msg.SetID(streamTestHead().MessageID)
	commit(t, r, id, msg)
	lines := strings.SplitAfter(activeText(t, r, id), "\n")
	if err := os.WriteFile(filepath.Join(r.convDir(id), activeFile), []byte(lines[0]+strings.Join(lines[2:], "")), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.LoadAt(t.Context(), id, 0, -1); err == nil {
		t.Fatal("a reply with a missing line read as a shorter reply")
	}
}

func TestReplyStreamRejectsInvalidWrites(t *testing.T) {
	r, id := streamRepo(t)
	ctx := t.Context()
	head := streamTestHead()
	good := textPieces("x")
	part, call, yes := good[0].Part, streamCall(t, "call-1", `{}`), true
	badHeads := []drepo.ReplyStreamHead{
		{MessageID: "", CreatedAt: head.CreatedAt},
		{MessageID: "a/b", CreatedAt: head.CreatedAt},
		{MessageID: "m_ok"}, // zero CreatedAt
	}
	for i, h := range badHeads {
		if err := r.BeginReplyStream(ctx, id, h, good); err == nil {
			t.Fatalf("Begin accepted bad head %d", i)
		}
	}
	badPieces := map[string]drepo.ReplyStreamPiece{
		"empty":         {},
		"part+callID":   {Part: part, CallID: "x"},
		"call+output":   {Call: call, Output: "o"},
		"part+result":   {Part: part, Result: &yes},
		"bare callID":   {CallID: "x"},
		"output+result": {CallID: "x", Output: "o", Result: &yes},
		"output alone":  {Output: "o"},
		"result alone":  {Result: &yes},
	}
	tool := head
	tool.ToolCallID = "call-1"
	badToolPieces := map[string]drepo.ReplyStreamPiece{
		"wrong call": {CallID: "call-2", Output: "x"},
		"verdict":    {CallID: "call-1", Result: &yes},
		"part":       good[0],
		"call":       {Call: call},
	}
	for name, p := range badPieces {
		// One bad piece refuses the whole batch.
		if err := r.BeginReplyStream(ctx, id, head, []drepo.ReplyStreamPiece{good[0], p}); err == nil {
			t.Fatalf("Begin accepted %s", name)
		}
		if err := r.AppendReplyStream(ctx, id, head, []drepo.ReplyStreamPiece{p}); err == nil {
			t.Fatalf("Append accepted %s", name)
		}
	}
	for name, p := range badToolPieces {
		if err := r.BeginReplyStream(ctx, id, tool, []drepo.ReplyStreamPiece{p}); err == nil {
			t.Fatalf("tool stream accepted %s", name)
		}
	}
	if err := r.BeginReplyStream(ctx, id, head, nil); err == nil {
		t.Fatal("Begin accepted no pieces")
	}
	if got := openStreams(t, r, id); len(got) != 0 {
		t.Fatalf("refused writes left %+v", got)
	}
	if err := r.BeginReplyStream(ctx, "ghost", head, good); err == nil {
		t.Fatal("Begin accepted a missing room")
	}
	if _, err := os.Stat(r.convDir("ghost")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused Begin made a room: %v", err)
	}
}

// previewRoom holds one reply whose two calls wait for their output.
func previewRoom(t *testing.T) (*ConversationRepository, string, drepo.ReplyStreamHead) {
	t.Helper()
	r, id := streamRepo(t)
	appendMsgs(t, r, id, "question")
	msg := streamAssistantMsg(t, "")
	msg.SetID("m_calls")
	msg.AddToolCall(*streamCall(t, "call-1", `{}`))
	msg.AddToolCall(*streamCall(t, "call-2", `{}`))
	if _, err := r.AppendMessage(t.Context(), id, msg); err != nil {
		t.Fatal(err)
	}
	return r, id, drepo.ReplyStreamHead{MessageID: "m_calls", ToolCallID: "call-1", CreatedAt: time.Now()}
}

func outputPieces(call string, texts ...string) []drepo.ReplyStreamPiece {
	var out []drepo.ReplyStreamPiece
	for _, text := range texts {
		out = append(out, drepo.ReplyStreamPiece{CallID: call, Output: text})
	}
	return out
}

// A tool's live output is a stream of its own until the call's output lands,
// and that output does not repeat it.
func TestToolPreviewIsWrittenOnce(t *testing.T) {
	r, id, head := previewRoom(t)
	long := strings.Repeat("baris keluaran\n", 100)
	second := head
	second.ToolCallID = "call-2"
	stream(t, r, id, head, outputPieces("call-1", long[:500], long[500:])...)
	stream(t, r, id, second, outputPieces("call-2", "dua")...)
	got := openStreams(t, NewConversationRepository(r.path), id)
	if len(got) != 2 || got[0].Head.ToolCallID != "call-1" || got[0].Head.MessageID != "m_calls" || len(got[0].Pieces) != 2 || got[1].Head.ToolCallID != "call-2" {
		t.Fatalf("open previews = %+v", got)
	}

	before := len(activeText(t, r, id))
	if err := r.UpdateToolCallOutput(t.Context(), id, patchCall(t, "call-1", long+"exit 0")); err != nil {
		t.Fatal(err)
	}
	if grew := len(activeText(t, r, id)) - before; grew > 200 {
		t.Fatalf("the output was written again: %d bytes", grew)
	}
	for _, repo := range []*ConversationRepository{r, NewConversationRepository(r.path)} {
		if got := openStreams(t, repo, id); len(got) != 1 || got[0].Head.ToolCallID != "call-2" {
			t.Fatalf("open previews = %+v", got)
		}
		if out := history(t, repo, id)[1].ToolCalls()[0].Output(); out != long+"exit 0" {
			t.Fatalf("output = %d bytes, want %d", len(out), len(long)+6)
		}
	}
	// An output that is not what was shown is stored as it is.
	if err := r.UpdateToolCallOutput(t.Context(), id, patchCall(t, "call-2", "hasil lain")); err != nil {
		t.Fatal(err)
	}
	if out := history(t, r, id)[1].ToolCalls()[1].Output(); out != "hasil lain" {
		t.Fatalf("output = %q", out)
	}
	if got := openStreams(t, r, id); len(got) != 0 {
		t.Fatalf("open previews = %+v", got)
	}
}

// Call ids repeat across turns: a preview left by an earlier message must not
// stand in for the output of a later one.
func TestToolPreviewOfAnEarlierMessageIsNotReused(t *testing.T) {
	r, id, head := previewRoom(t)
	long := strings.Repeat("keluaran lama ", 20)
	stream(t, r, id, head, outputPieces("call-1", long)...)
	later := streamAssistantMsg(t, "")
	later.SetID("m_later")
	later.AddToolCall(*streamCall(t, "call-1", `{}`))
	if _, err := r.AppendMessage(t.Context(), id, later); err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateToolCallOutput(t.Context(), id, patchCall(t, "call-1", long+"baru")); err != nil {
		t.Fatal(err)
	}
	if out := history(t, r, id)[2].ToolCalls()[0].Output(); out != long+"baru" {
		t.Fatalf("output = %q", out)
	}
}

// Compaction moves a reply with the lines that hold its text, on either side
// of the cut.
func TestCompactMovesStreamsWithTheirReply(t *testing.T) {
	r, id := streamRepo(t)
	var want []string
	for i := range 4 {
		text := strings.Repeat(fmt.Sprintf("jawaban %d ", i), 20)
		head := streamTestHead()
		head.MessageID = fmt.Sprintf("m_%d", i)
		stream(t, r, id, head, textPieces(text[:50], text[50:])...)
		msg := streamAssistantMsg(t, text)
		msg.SetID(head.MessageID)
		commit(t, r, id, msg)
		want = append(want, text)
	}
	sum := streamAssistantMsg(t, "S")
	if err := compactAt(t, r, id, sum, 2); err != nil {
		t.Fatal(err)
	}
	conv, err := r.Load(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got := conv.Messages(); len(got) != 3 || got[1].Content() != want[2] || got[2].Content() != want[3] {
		t.Fatalf("active after compact = %+v", messageContents(got))
	}
	all := messageContents(history(t, NewConversationRepository(r.path), id))
	for _, text := range want {
		if strings.Count(strings.Join(all, "\x00"), text) != 1 {
			t.Fatalf("%q is not in the history once: %q", text[:12], all)
		}
	}
	if raw, err := os.ReadFile(filepath.Join(r.convDir(id), "0.jsonl")); err != nil || strings.Count(string(raw), lineReplyStream) != 4 {
		t.Fatalf("sealed stream lines: %v\n%s", err, raw)
	}
}

// An edit drops a later reply whole: nothing of it may come back as a reply a
// crash cut, in the live tail or out of a sealed segment.
func TestRewriteDropsStreamsWithTheirReply(t *testing.T) {
	for _, sealed := range []bool{false, true} {
		t.Run(fmt.Sprintf("sealed=%v", sealed), func(t *testing.T) {
			r, id := streamRepo(t)
			appendMsgs(t, r, id, "one")
			long := strings.Repeat("jawaban pertama ", 20)
			kept := streamTestHead()
			stream(t, r, id, kept, textPieces(long)...)
			msg := streamAssistantMsg(t, long)
			msg.SetID(kept.MessageID)
			commit(t, r, id, msg)
			appendMsgs(t, r, id, "two")
			target := msgIDs(t, r, id)[2]
			dropped := streamTestHead()
			dropped.MessageID = "m_dropped"
			stream(t, r, id, dropped, textPieces(long)...)
			msg = streamAssistantMsg(t, long)
			msg.SetID(dropped.MessageID)
			commit(t, r, id, msg)
			appendMsgs(t, r, id, "three")
			if sealed {
				if err := compactAt(t, r, id, streamAssistantMsg(t, "S"), 4); err != nil {
					t.Fatal(err)
				}
			}
			open := streamTestHead()
			open.MessageID = "m_open"
			stream(t, r, id, open, textPieces("belum selesai")...)

			if err := r.RewriteFrom(t.Context(), id, target, valueobject.UserInput{Text: "two*"}); err != nil {
				t.Fatal(err)
			}
			for _, repo := range []*ConversationRepository{r, NewConversationRepository(r.path)} {
				if got := messageContents(history(t, repo, id)); !reflect.DeepEqual(got, []string{"one", long, "two*"}) {
					t.Fatalf("history after edit = %q", got)
				}
				if got := openStreams(t, repo, id); len(got) != 0 {
					t.Fatalf("dropped streams are open: %+v", got)
				}
			}
			if text := activeText(t, r, id); strings.Contains(text, "m_dropped") || strings.Contains(text, "m_open") {
				t.Fatalf("lines of dropped replies stayed:\n%s", text)
			}
		})
	}
}

// A snapshot taken mid-stream holds the stream as it stood.
func TestSnapshotHoldsAnOpenStream(t *testing.T) {
	r, id := streamRepo(t)
	head := streamTestHead()
	stream(t, r, id, head, textPieces("first")...)
	dst := filepath.Join(t.TempDir(), id)
	if err := r.SnapshotRoom(t.Context(), id, dst); err != nil {
		t.Fatal(err)
	}
	if err := r.AppendReplyStream(t.Context(), id, head, textPieces("second")); err != nil {
		t.Fatal(err)
	}
	if got := openStreams(t, NewConversationRepository(filepath.Dir(dst)), id); len(got) != 1 || len(got[0].Pieces) != 1 {
		t.Fatalf("snapshot streams = %+v", got)
	}
	if got := openStreams(t, r, id); len(got) != 1 || len(got[0].Pieces) != 2 {
		t.Fatalf("live streams = %+v", got)
	}
}

// A process can die between a message line and the counters.
func TestRecountMessages(t *testing.T) {
	r, id := streamRepo(t)
	appendMsgs(t, r, id, "question")
	if err := appendLine(filepath.Join(r.convDir(id), activeFile), lineRecord{Type: lineMessage, Data: messageEnvelope(streamAssistantMsg(t, "reply"))}); err != nil {
		t.Fatal(err)
	}
	if err := r.RecountMessages(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	info, err := r.Info(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if info.MessageCount != 2 || info.ActiveCount != 2 {
		t.Fatalf("counts = %d/%d, want 2/2", info.MessageCount, info.ActiveCount)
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
	r, id := streamRepo(t)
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
	r, id := streamRepo(t)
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
	r, id := streamRepo(t)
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
	r, id := streamRepo(t)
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
