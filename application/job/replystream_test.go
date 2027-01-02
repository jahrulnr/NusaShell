package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

func seedStreamRoom(t *testing.T, repo drepo.Conversation, id string) *aggregate.Conversation {
	t.Helper()
	conv, err := aggregate.NewConversation(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	return conv
}

func streamHead(t *testing.T) drepo.ReplyStreamHead {
	t.Helper()
	seed, err := entity.NewMessage(enum.RoleAssistant, "")
	if err != nil {
		t.Fatal(err)
	}
	return drepo.ReplyStreamHead{
		MessageID: seed.ID(),
		Author:    valueobject.Author{ProviderID: "gw1", ModelID: "m1"},
		CreatedAt: seed.CreatedAt(),
	}
}

func mustTypedCall(t *testing.T, id, name, input string, tt enum.Tooltype) entity.ToolCall {
	t.Helper()
	call, err := entity.NewToolCall(id, name, input, tt)
	if err != nil {
		t.Fatal(err)
	}
	return call
}

// openStream reads a room's first open stream with a repository of its own,
// so only what reached the disk shows.
func openStream(t *testing.T, dir, convID string) (drepo.ReplyStreamHead, []drepo.ReplyStreamPiece) {
	t.Helper()
	open, err := repoconversation.NewConversationRepository(dir).OpenReplyStreams(context.Background(), convID)
	if err != nil {
		t.Errorf("open streams of %s: %v", convID, err)
	}
	if len(open) == 0 {
		return drepo.ReplyStreamHead{}, nil
	}
	return open[0].Head, open[0].Pieces
}

// brokenStreamRepo injects failures into the stream writes a recorder or
// recovery depends on; every other port method passes through.
type brokenStreamRepo struct {
	drepo.Conversation
	beginErr   error
	appendErr  error
	persistErr error
	outputErr  error
}

func (r *brokenStreamRepo) UpdateToolCallOutput(ctx context.Context, convID string, call entity.ToolCall) error {
	if r.outputErr != nil {
		return r.outputErr
	}
	return r.Conversation.UpdateToolCallOutput(ctx, convID, call)
}

func (r *brokenStreamRepo) BeginReplyStream(ctx context.Context, convID string, head drepo.ReplyStreamHead, pieces []drepo.ReplyStreamPiece) error {
	if r.beginErr != nil {
		return r.beginErr
	}
	return r.Conversation.BeginReplyStream(ctx, convID, head, pieces)
}

func (r *brokenStreamRepo) AppendReplyStream(ctx context.Context, convID string, head drepo.ReplyStreamHead, pieces []drepo.ReplyStreamPiece) error {
	if r.appendErr != nil {
		return r.appendErr
	}
	return r.Conversation.AppendReplyStream(ctx, convID, head, pieces)
}

func (r *brokenStreamRepo) PersistStreamMessage(ctx context.Context, convID string, msg entity.Message) (bool, error) {
	if r.persistErr != nil {
		return false, r.persistErr
	}
	return r.Conversation.PersistStreamMessage(ctx, convID, msg)
}

// Every event that carries transcript reaches the history in order, neighbours
// of one kind as one piece, and a steer, a decision or media is there before
// record lets it publish. Control and empty events leave nothing.
func TestReplyStreamRecordsInOrder(t *testing.T) {
	dir := t.TempDir()
	repo := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, repo, "c_stream")

	att, err := valueobject.NewAttachment("https://example.com/pic.png", "image/png")
	if err != nil {
		t.Fatal(err)
	}
	origin := mustTypedCall(t, "call_1", "exec", `{"command":"ls"}`, enum.TooltypeOrigin)
	delegated := mustTypedCall(t, "call_2", "memory_search", `{"q":"x"}`, enum.TooltypeDelegated)

	rs := newReplyStream(repo, "c_stream", valueobject.Author{ProviderID: "gw1", ModelID: "m1"})
	record := func(evs ...event.TurnEvent) {
		t.Helper()
		for _, ev := range evs {
			if !rs.record(t.Context(), ev) {
				t.Fatalf("%s refused publication", ev.Kind())
			}
		}
	}
	record(event.NewStatusEvent(enum.TurnStatusRetryWait, 0), event.NewDeltaEvent(""))
	if rs.started {
		t.Fatal("an event that shows nothing started the reply")
	}
	record(event.NewDeltaEvent("Hello "), event.NewReasoningEvent("thinking"), event.NewReasoningSummaryEvent(" sum"), event.NewDeltaEvent("world"))
	if !rs.started {
		t.Fatal("shown text did not start the reply")
	}
	if _, pieces := openStream(t, dir, "c_stream"); len(pieces) != 0 {
		t.Fatalf("text was written token by token: %+v", pieces)
	}
	record(event.NewMediaEvent(att))
	if _, pieces := openStream(t, dir, "c_stream"); len(pieces) != 4 || pieces[3].Part.Kind != entity.MessagePartMedia {
		t.Fatalf("media published before it was written: %+v", pieces)
	}
	record(event.NewPlanEvent(`["a","b"]`), event.NewToolCallEvent(origin),
		event.NewToolOutputEvent(origin, "out1"), event.NewToolOutputEvent(origin, "out2"), event.NewToolResultEvent(origin, false),
		event.NewToolCallEvent(delegated), event.NewToolResultEvent(delegated, true))
	if _, ok, err := rs.stored(t.Context()); err != nil || !ok {
		t.Fatalf("stored = %v, %v", ok, err)
	}

	head, pieces := openStream(t, dir, "c_stream")
	if head.MessageID == "" || head.MessageID != rs.head.MessageID || head.Author != rs.head.Author || head.CreatedAt.IsZero() {
		t.Fatalf("head = %+v, recorder holds %+v", head, rs.head)
	}
	var got []string
	for _, p := range pieces {
		switch {
		case p.Part != nil && p.Part.Kind == entity.MessagePartMedia:
			got = append(got, "media")
		case p.Part != nil:
			got = append(got, p.Part.Kind+":"+p.Part.Text)
		case p.Call != nil:
			got = append(got, "call:"+p.Call.ID()+":"+p.Call.Name())
		case p.Result != nil:
			got = append(got, fmt.Sprintf("result:%s:%v", p.CallID, *p.Result))
		default:
			got = append(got, "output:"+p.CallID+":"+p.Output)
		}
	}
	want := []string{"text:Hello ", "reasoning:thinking sum", "text:world", "media", `plan:["a","b"]`,
		"call:call_1:exec", "output:call_1:out1out2", "result:call_1:false", "call:call_2:memory_search", "result:call_2:true"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("pieces = %q\nwant %q", got, want)
	}
}

// countingRepo counts the stream writes that reach the store.
type countingRepo struct {
	drepo.Conversation
	writes atomic.Int32
}

func (r *countingRepo) BeginReplyStream(ctx context.Context, convID string, head drepo.ReplyStreamHead, pieces []drepo.ReplyStreamPiece) error {
	r.writes.Add(1)
	return r.Conversation.BeginReplyStream(ctx, convID, head, pieces)
}

func (r *countingRepo) AppendReplyStream(ctx context.Context, convID string, head drepo.ReplyStreamHead, pieces []drepo.ReplyStreamPiece) error {
	r.writes.Add(1)
	return r.Conversation.AppendReplyStream(ctx, convID, head, pieces)
}

// Streamed text waits at most streamFlushAfter, and however many tokens came in
// that time they are one write, no character cut in half.
func TestReplyStreamWritesInBatches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		inner := repoconversation.NewConversationRepository(dir)
		seedStreamRoom(t, inner, "c_batch")
		repo := &countingRepo{Conversation: inner}
		rs := newReplyStream(repo, "c_batch", valueobject.Author{ProviderID: "gw1", ModelID: "m1"})
		shown := ""
		for range 4 {
			for range 100 {
				if !rs.record(t.Context(), event.NewDeltaEvent("kata ")) {
					t.Fatal("refused")
				}
				shown += "kata "
				time.Sleep(time.Millisecond)
			}
			time.Sleep(streamFlushAfter)
		}
		if n := repo.writes.Load(); n != 4 {
			t.Fatalf("400 tokens made %d writes, want 4", n)
		}
		_, pieces := openStream(t, dir, "c_batch")
		got := ""
		for _, p := range pieces {
			got += p.Part.Text
		}
		if got != shown {
			t.Fatalf("history holds %d bytes of %d shown", len(got), len(shown))
		}

		// A provider may cut a character between two tokens.
		rs.record(t.Context(), event.NewDeltaEvent("caf\xc3"))
		time.Sleep(2 * streamFlushAfter)
		_, pieces = openStream(t, dir, "c_batch")
		if last := pieces[len(pieces)-1].Part.Text; last != "caf" {
			t.Fatalf("half a character was written: %q", last)
		}
		rs.record(t.Context(), event.NewDeltaEvent("\xa9"))
		time.Sleep(2 * streamFlushAfter)
		_, pieces = openStream(t, dir, "c_batch")
		if last := pieces[len(pieces)-1].Part.Text; last != "é" {
			t.Fatalf("the rest of the character = %q", last)
		}
	})
}

// A fast stream does not pile up in memory.
func TestReplyStreamWritesAFullBatchAtOnce(t *testing.T) {
	dir := t.TempDir()
	repo := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, repo, "c_fast")
	rs := newReplyStream(repo, "c_fast", valueobject.Author{ProviderID: "gw1", ModelID: "m1"})
	rs.record(t.Context(), event.NewDeltaEvent(strings.Repeat("x", streamFlushBytes)))
	if _, pieces := openStream(t, dir, "c_fast"); len(pieces) != 1 || len(pieces[0].Part.Text) != streamFlushBytes {
		t.Fatalf("pieces = %d", len(pieces))
	}
}

// One chatty command must not fill the history: its recording stops at the
// limit and says so, while other calls go on.
func TestReplyStreamLimitsACallsRecording(t *testing.T) {
	dir := t.TempDir()
	repo := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, repo, "c_loud")
	rs := newReplyStream(repo, "c_loud", valueobject.Author{ProviderID: "gw1", ModelID: "m1"})
	loud := mustTypedCall(t, "loud", "exec", `{}`, enum.TooltypeOrigin)
	quiet := mustTypedCall(t, "quiet", "exec", `{}`, enum.TooltypeOrigin)
	rs.record(t.Context(), event.NewToolCallEvent(loud))
	rs.record(t.Context(), event.NewToolCallEvent(quiet))
	for range 200 {
		if !rs.record(t.Context(), event.NewToolOutputEvent(loud, strings.Repeat("y", 1000))) {
			t.Fatal("output past the limit was not shown")
		}
	}
	rs.record(t.Context(), event.NewToolOutputEvent(quiet, "pelan"))
	o, _, err := rs.stored(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	folded, err := drepo.FoldReply(o.Pieces)
	if err != nil {
		t.Fatal(err)
	}
	l, _ := folded.Call("loud")
	q, _ := folded.Call("quiet")
	if len(l.Output) != drepo.MaxCallPreview+len(previewCutNote) || !strings.HasSuffix(l.Output, previewCutNote) || q.Output != "pelan" {
		t.Fatalf("loud = %d bytes, quiet = %q", len(l.Output), q.Output)
	}
}

// A write that fails behind the stream's back cuts the attempt: nothing more
// may be shown that no history holds.
func TestReplyStreamTimedFailureCutsTheAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		inner := repoconversation.NewConversationRepository(t.TempDir())
		seedStreamRoom(t, inner, "c_cut")
		rs := newReplyStream(&brokenStreamRepo{Conversation: inner, beginErr: errors.New("disk full")}, "c_cut", valueobject.Author{ProviderID: "gw1", ModelID: "m1"})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		rs.cutWith(cancel)
		if !rs.record(ctx, event.NewDeltaEvent("first")) {
			t.Fatal("refused before anything failed")
		}
		time.Sleep(2 * streamFlushAfter)
		if ctx.Err() == nil || rs.failure() == nil {
			t.Fatalf("attempt goes on after a failed write: ctx %v, failure %v", ctx.Err(), rs.failure())
		}
		if rs.record(ctx, event.NewDeltaEvent("second")) {
			t.Fatal("shown after the history was lost")
		}
	})
}

// The first failed write latches: every later event, control ones too, is
// refused, and persist declines to write a message with a hole in it.
func TestReplyStreamErrorLatchesAndRefusesPersist(t *testing.T) {
	t.Run("append failure mid-stream", func(t *testing.T) {
		dir := t.TempDir()
		inner := repoconversation.NewConversationRepository(dir)
		seedStreamRoom(t, inner, "c_latch")
		repo := &brokenStreamRepo{Conversation: inner, appendErr: errors.New("disk full")}

		rs := newReplyStream(repo, "c_latch", valueobject.Author{ProviderID: "gw1", ModelID: "m1"})
		if !rs.record(t.Context(), event.NewDeltaEvent("first")) {
			t.Fatal("first event refused")
		}
		if _, ok, err := rs.stored(t.Context()); err != nil || !ok {
			t.Fatalf("stored = %v, %v", ok, err)
		}
		if rs.record(t.Context(), event.NewInputSteerEvent(valueobject.UserInput{Text: "second", InputID: "in_1"})) {
			t.Fatal("a steer was shown without being written")
		}
		if rs.record(t.Context(), event.NewDeltaEvent("third")) {
			t.Fatal("event after the failed write published")
		}
		if rs.record(t.Context(), event.NewStatusEvent(enum.TurnStatusRetryWait, 0)) {
			t.Fatal("control event after latch published")
		}
		msg, err := entity.NewMessage(enum.RoleAssistant, "canonical")
		if err != nil {
			t.Fatal(err)
		}
		if err := rs.persist(t.Context(), &msg); err == nil {
			t.Fatal("persist wrote despite the latched error")
		}
		conv, err := inner.Load(t.Context(), "c_latch")
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range conv.Messages() {
			if m.ID() == msg.ID() {
				t.Fatal("unfiltered canonical message reached history")
			}
		}
	})

	t.Run("begin failure refuses fallback", func(t *testing.T) {
		dir := t.TempDir()
		inner := repoconversation.NewConversationRepository(dir)
		seedStreamRoom(t, inner, "c_begin")
		repo := &brokenStreamRepo{Conversation: inner, beginErr: errors.New("disk full")}

		rs := newReplyStream(repo, "c_begin", valueobject.Author{ProviderID: "gw1", ModelID: "m1"})
		if rs.record(t.Context(), event.NewInputSteerEvent(valueobject.UserInput{Text: "first", InputID: "in_1"})) {
			t.Fatal("a steer was shown without being written")
		}
		msg, err := entity.NewMessage(enum.RoleAssistant, "canonical")
		if err != nil {
			t.Fatal(err)
		}
		if err := rs.persist(t.Context(), &msg); err == nil {
			t.Fatal("persist fell back to canonical append despite latched error")
		}
	})
}

// With nothing durable recorded the canonical append path runs unchanged —
// the stream id was never reserved, so the message keeps its own.
func TestReplyStreamPersistWithoutStreamAppendsCanonically(t *testing.T) {
	dir := t.TempDir()
	repo := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, repo, "c_plain")

	rs := newReplyStream(repo, "c_plain", valueobject.Author{ProviderID: "gw1", ModelID: "m1"})
	if !rs.record(t.Context(), event.NewStatusEvent(enum.TurnStatusRetryWait, 0)) {
		t.Fatal("control event refused")
	}
	if rs.started {
		t.Fatal("control event started the stream")
	}
	msg, err := entity.NewMessage(enum.RoleAssistant, "done")
	if err != nil {
		t.Fatal(err)
	}
	if err := rs.persist(t.Context(), &msg); err != nil {
		t.Fatal(err)
	}
	conv, err := repo.Load(t.Context(), "c_plain")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range conv.Messages() {
		if m.ID() == msg.ID() && m.Content() == "done" {
			found = true
		}
	}
	if !found {
		t.Fatal("canonical message missing from history")
	}
}

// A streamed persist stamps the reserved id onto the canonical message so
// the idempotent commit reconciles by identity, and a same-id retry inserts
// nothing.
func TestReplyStreamPersistReusesStreamID(t *testing.T) {
	dir := t.TempDir()
	repo := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, repo, "c_commit")

	rs := newReplyStream(repo, "c_commit", valueobject.Author{ProviderID: "gw1", ModelID: "m1"})
	if !rs.record(t.Context(), event.NewDeltaEvent("partial")) {
		t.Fatal("durable event refused")
	}
	if _, ok, err := rs.stored(t.Context()); err != nil || !ok {
		t.Fatalf("stored = %v, %v", ok, err)
	}
	msg, err := entity.NewMessage(enum.RoleAssistant, "full body")
	if err != nil {
		t.Fatal(err)
	}
	if err := rs.persist(t.Context(), &msg); err != nil {
		t.Fatal(err)
	}
	if msg.ID() != rs.head.MessageID {
		t.Fatalf("canonical id = %q, stream reserved %q", msg.ID(), rs.head.MessageID)
	}
	if _, pieces := openStream(t, dir, "c_commit"); len(pieces) != 0 {
		t.Fatalf("the message left its stream open: %+v", pieces)
	}
	// Same-id retry is idempotent: no second message, no error.
	if err := rs.persist(t.Context(), &msg); err != nil {
		t.Fatal(err)
	}
	conv, err := repo.Load(t.Context(), "c_commit")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, m := range conv.Messages() {
		if m.ID() == rs.head.MessageID {
			count++
			if m.Content() != "full body" {
				t.Fatalf("canonical content = %q", m.Content())
			}
		}
	}
	if count != 1 {
		t.Fatalf("messages with stream id = %d", count)
	}
}

// Recovery rebuilds the interrupted reply: adjacent text and reasoning
// merge, media and the latest plan keep their order, calls keep their
// identity, an open call is stamped with the exact died marker, and the
// commit closes the stream.
func TestRecoverReplyStreamBuildsInterruptedReply(t *testing.T) {
	dir := t.TempDir()
	repo := repoconversation.NewConversationRepository(dir)
	conv := seedStreamRoom(t, repo, "c_recover")
	conv.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseDied, At: time.Now()})
	conv.SetAutoContinue(enum.AutoContinueOn)
	if err := repo.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	head := streamHead(t)
	att, err := valueobject.NewAttachment("https://example.com/pic.png", "image/png")
	if err != nil {
		t.Fatal(err)
	}
	media := entity.NewMediaPart(att)
	origin := mustTypedCall(t, "call_1", "exec", `{"command":"ls"}`, enum.TooltypeOrigin)
	text := func(s string) *entity.MessagePart {
		p := entity.MessagePart{Kind: entity.MessagePartText, Text: s}
		return &p
	}
	reasoning := func(s string) *entity.MessagePart {
		p := entity.MessagePart{Kind: entity.MessagePartReasoning, Text: s}
		return &p
	}
	plan := func(s string) *entity.MessagePart {
		p := entity.MessagePart{Kind: entity.MessagePartPlan, Text: s}
		return &p
	}
	pieces := []drepo.ReplyStreamPiece{
		{Part: text("partial ")},
		{Part: reasoning("hmm")},
		{Part: text("answer")},
		{Part: &media},
		{Part: plan(`["step"]`)},
		{Part: plan(`["step","step2"]`)},
		{Call: &origin},
		{CallID: "call_1", Output: "chunk1"},
		{CallID: "call_1", Output: "chunk2"},
	}
	if err := repo.BeginReplyStream(t.Context(), "c_recover", head, pieces); err != nil {
		t.Fatal(err)
	}

	recovered, err := RecoverReplyStream(t.Context(), repo, "c_recover", enum.InterruptCauseDied)
	if err != nil || !recovered {
		t.Fatalf("RecoverReplyStream = %v, %v", recovered, err)
	}

	loaded, err := repo.Load(t.Context(), "c_recover")
	if err != nil {
		t.Fatal(err)
	}
	var msg *entity.Message
	for i := range loaded.Messages() {
		m := loaded.Messages()[i]
		if m.ID() == head.MessageID {
			cp := m
			msg = &cp
		}
	}
	if msg == nil {
		t.Fatal("recovered message missing from history")
	}
	if msg.Role() != enum.RoleAssistant {
		t.Fatalf("role = %s", msg.Role())
	}
	if msg.FinishReason() != enum.FinishReasonInterrupted {
		t.Fatalf("finish = %s", msg.FinishReason())
	}
	if msg.InterruptCause() != enum.InterruptCauseDied {
		t.Fatalf("cause = %s", msg.InterruptCause())
	}
	if msg.Author() != head.Author {
		t.Fatalf("author = %+v, want %+v", msg.Author(), head.Author)
	}
	if !msg.CreatedAt().Equal(head.CreatedAt) {
		t.Fatalf("createdAt = %v, want %v", msg.CreatedAt(), head.CreatedAt)
	}
	if msg.Content() != "partial answer" {
		t.Fatalf("content = %q, want concatenated text only", msg.Content())
	}
	parts := msg.Parts()
	if len(parts) != 6 {
		t.Fatalf("parts = %d: %+v", len(parts), parts)
	}
	wantKinds := []string{entity.MessagePartText, entity.MessagePartReasoning, entity.MessagePartText, entity.MessagePartMedia, entity.MessagePartPlan, entity.MessagePartToolCall}
	for i, k := range wantKinds {
		if parts[i].Kind != k {
			t.Fatalf("part %d kind = %q, want %q", i, parts[i].Kind, k)
		}
	}
	if parts[0].Text != "partial " || parts[2].Text != "answer" {
		t.Fatalf("text parts = %q / %q", parts[0].Text, parts[2].Text)
	}
	if parts[1].Text != "hmm" {
		t.Fatalf("reasoning part = %q", parts[1].Text)
	}
	// The second plan update replaced the first plan's text in place.
	if parts[4].Text != `["step","step2"]` {
		t.Fatalf("plan part = %q", parts[4].Text)
	}
	if parts[5].ToolCallID != "call_1" {
		t.Fatalf("tool_call part = %+v", parts[5])
	}
	if len(msg.ToolCalls()) != 1 {
		t.Fatalf("tool calls = %d", len(msg.ToolCalls()))
	}
	call := msg.ToolCalls()[0]
	if call.ID() != "call_1" || call.Name() != "exec" || call.Type() != enum.TooltypeOrigin {
		t.Fatalf("call = %+v", call)
	}
	if !call.Failed() {
		t.Fatal("open call not marked failed")
	}
	wantOut := "chunk1chunk2\ninterrupted — nusashell died before this tool finished"
	if call.Output() != wantOut {
		t.Fatalf("call output = %q, want %q", call.Output(), wantOut)
	}
	if !call.HasOutput() {
		t.Fatal("stamped call reports no output — #301 would see it pending")
	}
	// The stamped tail is exactly what #301's eligibility reads: an
	// interrupted reply whose calls all carry output continues with a
	// nudge, never a tool rerun.
	verdict := loaded.ContinueEligibility(true)
	if !verdict.OK || !verdict.Nudge {
		t.Fatalf("ContinueEligibility = %+v, want OK+nudge", verdict)
	}
	if _, pieces := openStream(t, dir, "c_recover"); len(pieces) != 0 {
		t.Fatalf("open pieces after recovery = %d", len(pieces))
	}
}

// A recorded verdict is honored verbatim: a delegated call that finished
// empty and successful keeps failed=false with output marked set — empty
// output is still a complete result.
func TestRecoverReplyStreamHonorsRecordedResult(t *testing.T) {
	dir := t.TempDir()
	repo := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, repo, "c_done")

	head := streamHead(t)
	delegated := mustTypedCall(t, "call_d", "memory_search", `{"q":"x"}`, enum.TooltypeDelegated)
	// Result carries the failed verdict: false is the successful finish.
	fals := false
	text := entity.MessagePart{Kind: entity.MessagePartText, Text: "done"}
	pieces := []drepo.ReplyStreamPiece{
		{Part: &text},
		{Call: &delegated},
		{CallID: "call_d", Result: &fals},
	}
	if err := repo.BeginReplyStream(t.Context(), "c_done", head, pieces); err != nil {
		t.Fatal(err)
	}
	recovered, err := RecoverReplyStream(t.Context(), repo, "c_done", enum.InterruptCauseRestart)
	if err != nil || !recovered {
		t.Fatalf("RecoverReplyStream = %v, %v", recovered, err)
	}
	loaded, err := repo.Load(t.Context(), "c_done")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range loaded.Messages() {
		if m.ID() != head.MessageID {
			continue
		}
		if len(m.ToolCalls()) != 1 {
			t.Fatalf("tool calls = %d", len(m.ToolCalls()))
		}
		call := m.ToolCalls()[0]
		if call.Failed() {
			t.Fatal("successful delegated call marked failed")
		}
		if !call.HasOutput() {
			t.Fatal("empty successful output not marked set")
		}
		if call.Output() != "" {
			t.Fatalf("output = %q, want empty", call.Output())
		}
		return
	}
	t.Fatal("recovered message missing")
}

// A non-died cause stamps the plain interrupted marker.
func TestRecoverReplyStreamRestartMarker(t *testing.T) {
	dir := t.TempDir()
	repo := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, repo, "c_restart")

	head := streamHead(t)
	call := mustTypedCall(t, "call_r", "exec", `{}`, enum.TooltypeOrigin)
	text := entity.MessagePart{Kind: entity.MessagePartText, Text: "x"}
	pieces := []drepo.ReplyStreamPiece{
		{Part: &text},
		{Call: &call},
		{CallID: "call_r", Output: "partial"},
	}
	if err := repo.BeginReplyStream(t.Context(), "c_restart", head, pieces); err != nil {
		t.Fatal(err)
	}
	if _, err := RecoverReplyStream(t.Context(), repo, "c_restart", enum.InterruptCauseRestart); err != nil {
		t.Fatal(err)
	}
	loaded, err := repo.Load(t.Context(), "c_restart")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range loaded.Messages() {
		if m.ID() == head.MessageID && len(m.ToolCalls()) == 1 {
			if got := m.ToolCalls()[0].Output(); got != "partial\ninterrupted" {
				t.Fatalf("output = %q", got)
			}
			return
		}
	}
	t.Fatal("recovered message missing")
}

// A stream whose message is in the history is over: there is nothing to
// recover, and the message stays as it was committed.
func TestRecoverReplyStreamCanonicalAlreadyExists(t *testing.T) {
	dir := t.TempDir()
	repo := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, repo, "c_dup")

	head := streamHead(t)
	text := entity.MessagePart{Kind: entity.MessagePartText, Text: "streamed text"}
	pieces := []drepo.ReplyStreamPiece{{Part: &text}}
	if err := repo.BeginReplyStream(t.Context(), "c_dup", head, pieces); err != nil {
		t.Fatal(err)
	}
	canonical, err := entity.NewMessage(enum.RoleAssistant, "original canonical body")
	if err != nil {
		t.Fatal(err)
	}
	canonical.SetID(head.MessageID)
	if _, err := repo.PersistStreamMessage(t.Context(), "c_dup", canonical); err != nil {
		t.Fatal(err)
	}

	recovered, err := RecoverReplyStream(t.Context(), repo, "c_dup", enum.InterruptCauseDied)
	if err != nil || recovered {
		t.Fatalf("RecoverReplyStream = %v, %v", recovered, err)
	}
	loaded, err := repo.Load(t.Context(), "c_dup")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, m := range loaded.Messages() {
		if m.ID() == head.MessageID {
			count++
			if m.Content() != "original canonical body" {
				t.Fatalf("canonical content overwritten: %q", m.Content())
			}
		}
	}
	if count != 1 {
		t.Fatalf("messages with stream id = %d", count)
	}
	if _, pieces := openStream(t, dir, "c_dup"); len(pieces) != 0 {
		t.Fatalf("open pieces after recovery = %d", len(pieces))
	}
}

// A persistence failure leaves the stream open for the next run — recovery
// reports the error and keeps the evidence.
func TestRecoverReplyStreamErrorKeepsTheStream(t *testing.T) {
	dir := t.TempDir()
	inner := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, inner, "c_fail")
	repo := &brokenStreamRepo{Conversation: inner, persistErr: errors.New("disk full")}

	head := streamHead(t)
	text := entity.MessagePart{Kind: entity.MessagePartText, Text: "kept"}
	if err := repo.BeginReplyStream(t.Context(), "c_fail", head, []drepo.ReplyStreamPiece{{Part: &text}}); err != nil {
		t.Fatal(err)
	}
	recovered, err := RecoverReplyStream(t.Context(), repo, "c_fail", enum.InterruptCauseDied)
	if err == nil {
		t.Fatal("recovery reported success over a failed commit")
	}
	if recovered {
		t.Fatal("recovery reported handled over a failed commit")
	}
	if _, pieces := openStream(t, dir, "c_fail"); len(pieces) != 1 {
		t.Fatalf("open pieces after failed recovery = %d", len(pieces))
	}
}

// A room with no stream has nothing to recover, a last line a crash cut short
// is not part of one, and damage in the middle of the history is an error.
func TestRecoverReplyStreamDamagedHistory(t *testing.T) {
	dir := t.TempDir()
	repo := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, repo, "c_none")
	if recovered, err := RecoverReplyStream(t.Context(), repo, "c_none", enum.InterruptCauseDied); err != nil || recovered {
		t.Fatalf("no stream: recovered=%v err=%v", recovered, err)
	}
	for name, tc := range map[string]struct {
		after string
		ok    bool
	}{
		"c_torn":    {"{\"type\":\"reply_stream\",\"mess", true},
		"c_corrupt": {"BROKEN!\n{\"type\":\"completion_read\"}\n", false},
	} {
		seedStreamRoom(t, repo, name)
		head := streamHead(t)
		text := entity.MessagePart{Kind: entity.MessagePartText, Text: "good"}
		if err := repo.BeginReplyStream(t.Context(), name, head, []drepo.ReplyStreamPiece{{Part: &text}}); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name, "active.jsonl")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(raw, tc.after...), 0o600); err != nil {
			t.Fatal(err)
		}
		recovered, err := RecoverReplyStream(t.Context(), repo, name, enum.InterruptCauseDied)
		if recovered != tc.ok || (err == nil) != tc.ok {
			t.Fatalf("%s: recovered=%v err=%v", name, recovered, err)
		}
	}
}

// Activity for a call the stream never introduced is evidence that must
// not be silently dropped: recovery fails and keeps the stream.
func TestRecoverReplyStreamUnknownCallActivity(t *testing.T) {
	dir := t.TempDir()
	repo := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, repo, "c_ghost")

	head := streamHead(t)
	text := entity.MessagePart{Kind: entity.MessagePartText, Text: "x"}
	if err := repo.BeginReplyStream(t.Context(), "c_ghost", head, []drepo.ReplyStreamPiece{{Part: &text}}); err != nil {
		t.Fatal(err)
	}
	if err := repo.AppendReplyStream(t.Context(), "c_ghost", head, []drepo.ReplyStreamPiece{{CallID: "ghost", Output: "orphan"}}); err != nil {
		t.Fatal(err)
	}
	recovered, err := RecoverReplyStream(t.Context(), repo, "c_ghost", enum.InterruptCauseDied)
	if err == nil {
		t.Fatal("unknown call activity recovered silently")
	}
	if !strings.Contains(err.Error(), "ghost") {
		t.Fatalf("error = %v, want the unknown call id", err)
	}
	if recovered {
		t.Fatal("unknown call activity reported handled")
	}
	if _, pieces := openStream(t, dir, "c_ghost"); len(pieces) != 2 {
		t.Fatalf("open pieces after failed recovery = %d", len(pieces))
	}
}

// Reasoning-only streams recover with empty content but intact parts —
// the model's thinking is evidence even when no answer text arrived.
func TestRecoverReplyStreamReasoningOnly(t *testing.T) {
	dir := t.TempDir()
	repo := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, repo, "c_think")

	head := streamHead(t)
	reasoning := entity.MessagePart{Kind: entity.MessagePartReasoning, Text: "only thinking"}
	pieces := []drepo.ReplyStreamPiece{{Part: &reasoning}, {Part: &reasoning}}
	if err := repo.BeginReplyStream(t.Context(), "c_think", head, pieces[:1]); err != nil {
		t.Fatal(err)
	}
	if err := repo.AppendReplyStream(t.Context(), "c_think", head, pieces[1:]); err != nil {
		t.Fatal(err)
	}
	if _, err := RecoverReplyStream(t.Context(), repo, "c_think", enum.InterruptCauseDied); err != nil {
		t.Fatal(err)
	}
	loaded, err := repo.Load(t.Context(), "c_think")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range loaded.Messages() {
		if m.ID() != head.MessageID {
			continue
		}
		if m.Content() != "" {
			t.Fatalf("content = %q, want empty", m.Content())
		}
		parts := m.Parts()
		if len(parts) != 1 || parts[0].Kind != entity.MessagePartReasoning || parts[0].Text != "only thinkingonly thinking" {
			t.Fatalf("parts = %+v", parts)
		}
		return
	}
	t.Fatal("recovered message missing")
}

// Resolved interaction and steer events carry their canonical transcript
// parts: the stream records them in arrival order — the same bytes finish
// assembly would append — while request and control events leave nothing.
// Recovery projects the parts verbatim.
func TestReplyStreamRecordsResolvedAndSteerParts(t *testing.T) {
	dir := t.TempDir()
	repo := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, repo, "c_parts")

	approvalReq, err := valueobject.NewApprovalRequest("ap_1", "call_9", "run ls", `{"command":"ls"}`,
		enum.ToolActionExecute, []valueobject.ApprovalOption{
			{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce},
			{ID: "deny", Name: "Deny", Choice: enum.ApprovalRejectOnce},
		})
	if err != nil {
		t.Fatal(err)
	}
	elicitation, err := valueobject.NewElicitation("eli_1", "form", "Pick one",
		json.RawMessage(`{"type":"object","properties":{"env":{"type":"string"}}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	elicitation2, err := valueobject.NewElicitation("eli_2", "form", "Pick two",
		json.RawMessage(`{"type":"object"}`), "")
	if err != nil {
		t.Fatal(err)
	}
	record, err := entity.NewMessage(enum.RoleUser, "fold this in")
	if err != nil {
		t.Fatal(err)
	}

	approvalResolved := event.NewApprovalResolvedEvent(approvalReq, "allow")
	elicitationAccepted := event.NewElicitationResolvedEvent(elicitation, "accept", "owner", json.RawMessage(`{"env":"dev"}`))
	elicitationExpired := event.NewElicitationResolvedEvent(elicitation2, "expired", "expired", nil)
	steerRecord := event.NewSteerRecordEvent(record)
	steerInput := event.NewInputSteerEvent(valueobject.UserInput{Text: "plain fold", InputID: "in_1"})
	wantApproval, _ := approvalResolved.TranscriptPart()
	wantElicitAccept, _ := elicitationAccepted.TranscriptPart()
	wantElicitExpired, _ := elicitationExpired.TranscriptPart()
	wantSteerRecord, _ := steerRecord.TranscriptPart()
	wantSteerInput, _ := steerInput.TranscriptPart()

	rs := newReplyStream(repo, "c_parts", valueobject.Author{ProviderID: "gw1", ModelID: "m1"})
	// Request events (approval, elicitation) and control events (status)
	// interleave the durable ones: only the six transcript events are
	// recorded.
	events := []event.TurnEvent{
		event.NewApprovalEvent(approvalReq),
		event.NewDeltaEvent("working "),
		approvalResolved,
		event.NewElicitationEvent(elicitation),
		elicitationAccepted,
		elicitationExpired,
		steerRecord,
		steerInput,
		event.NewStatusEvent(enum.TurnStatusRetryWait, 0),
	}
	for i, ev := range events {
		if got := rs.record(t.Context(), ev); !got {
			t.Fatalf("event %d (%s) refused publication", i, ev.Kind())
		}
	}

	_, pieces := openStream(t, dir, "c_parts")
	if len(pieces) != 6 {
		t.Fatalf("pieces = %d, want the six durable events only: %+v", len(pieces), pieces)
	}
	wantParts := []entity.MessagePart{
		{Kind: entity.MessagePartText, Text: "working "},
		wantApproval, wantElicitAccept, wantElicitExpired, wantSteerRecord, wantSteerInput,
	}
	for i, want := range wantParts {
		if pieces[i].Part == nil || !reflect.DeepEqual(*pieces[i].Part, want) {
			t.Fatalf("piece %d = %+v, want %+v", i, pieces[i].Part, want)
		}
	}
	// The wire action mapping landed in the part: expired reads as the
	// canonical cancel with the same source, and no content rides along.
	if !strings.Contains(wantElicitExpired.Text, `"action":"cancel"`) ||
		!strings.Contains(wantElicitExpired.Text, `"resolvedBy":"expired"`) ||
		strings.Contains(wantElicitExpired.Text, "content") {
		t.Fatalf("expired elicitation part = %s", wantElicitExpired.Text)
	}
	if wantSteerRecord.SteerInput != record.ID() || wantSteerRecord.Text != "fold this in" {
		t.Fatalf("steer record part = %+v", wantSteerRecord)
	}
	if wantSteerInput.SteerInput != "" || wantSteerInput.Text != "plain fold" {
		t.Fatalf("input steer part = %+v", wantSteerInput)
	}

	// Recovery projects every part verbatim, in order.
	recovered, err := RecoverReplyStream(t.Context(), repo, "c_parts", enum.InterruptCauseDied)
	if err != nil || !recovered {
		t.Fatalf("RecoverReplyStream = %v, %v", recovered, err)
	}
	loaded, err := repo.Load(t.Context(), "c_parts")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range loaded.Messages() {
		if m.ID() != rs.head.MessageID {
			continue
		}
		parts := m.Parts()
		if len(parts) != len(wantParts) {
			t.Fatalf("recovered parts = %+v", parts)
		}
		for i, want := range wantParts {
			if !reflect.DeepEqual(parts[i], want) {
				t.Fatalf("recovered part %d = %+v, want %+v", i, parts[i], want)
			}
		}
		if m.Content() != "working " {
			t.Fatalf("content = %q", m.Content())
		}
		return
	}
	t.Fatal("recovered message missing")
}

// A reply whose storage failed while the server went on is not lost: the next
// message finds it in the history, before itself.
func TestNextSendPicksUpAnUnfinishedReply(t *testing.T) {
	dir := t.TempDir()
	d, repo := harnessRecoveryDeps(t, dir, &headRecordingSvc{})
	boundQuestionRoom(t, repo, "room-left", "first")
	head := streamHead(t)
	text := entity.MessagePart{Kind: entity.MessagePartText, Text: "half an answer"}
	if err := repo.BeginReplyStream(t.Context(), "room-left", head, []drepo.ReplyStreamPiece{{Part: &text}}); err != nil {
		t.Fatal(err)
	}
	if err := recoverySend(t, d, "room-left", "second", enum.TurnOriginWeb, "gw1", "m1"); err != nil {
		t.Fatal(err)
	}
	conv, err := repo.Load(t.Context(), "room-left")
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, m := range conv.Messages() {
		switch {
		case m.ID() == head.MessageID && m.FinishReason() == enum.FinishReasonInterrupted && m.InterruptCause() == enum.InterruptCauseTransient:
			order = append(order, m.Content())
		case m.Content() == "first" || m.Content() == "second":
			order = append(order, m.Content())
		}
	}
	if want := []string{"first", "half an answer", "second"}; !reflect.DeepEqual(order, want) {
		t.Fatalf("history = %q, want %q", order, want)
	}
}
