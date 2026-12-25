package job

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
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

func journalPath(dir, convID string) string {
	return filepath.Join(dir, convID, "stream.jsonl")
}

// brokenStreamRepo injects failures into the journal writes a recorder or
// recovery depends on; every other port method passes through.
type brokenStreamRepo struct {
	drepo.Conversation
	beginErr   error
	appendErr  error
	persistErr error
}

func (r *brokenStreamRepo) BeginReplyStream(ctx context.Context, convID string, head drepo.ReplyStreamHead, first drepo.ReplyStreamPiece) error {
	if r.beginErr != nil {
		return r.beginErr
	}
	return r.Conversation.BeginReplyStream(ctx, convID, head, first)
}

func (r *brokenStreamRepo) AppendReplyStream(ctx context.Context, convID string, piece drepo.ReplyStreamPiece) error {
	if r.appendErr != nil {
		return r.appendErr
	}
	return r.Conversation.AppendReplyStream(ctx, convID, piece)
}

func (r *brokenStreamRepo) PersistStreamMessage(ctx context.Context, convID string, msg entity.Message) (bool, error) {
	if r.persistErr != nil {
		return false, r.persistErr
	}
	return r.Conversation.PersistStreamMessage(ctx, convID, msg)
}

// Every durable event is journaled — synced — before record allows it to
// publish, so a reopened repository reads exactly the pieces the recorder
// released. Control and empty events never touch the journal.
func TestReplyStreamRecordJournalsBeforePublish(t *testing.T) {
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
	events := []struct {
		ev      event.TurnEvent
		durable bool
	}{
		{event.NewStatusEvent(enum.TurnStatusRetryWait, 0), false},
		{event.NewDeltaEvent(""), false},
		{event.NewDeltaEvent("Hello "), true},
		{event.NewReasoningEvent("thinking"), true},
		{event.NewReasoningSummaryEvent("sum"), true},
		{event.NewDeltaEvent("world"), true},
		{event.NewMediaEvent(att), true},
		{event.NewPlanEvent(`["a","b"]`), true},
		{event.NewToolCallEvent(origin), true},
		{event.NewToolOutputEvent(origin, "out1"), true},
		{event.NewToolOutputEvent(origin, "out2"), true},
		{event.NewToolResultEvent(origin, false), true},
		{event.NewToolCallEvent(delegated), true},
		{event.NewToolResultEvent(delegated, true), true},
	}
	wantPieces := 0
	for i, c := range events {
		if got := rs.record(t.Context(), c.ev); !got {
			t.Fatalf("event %d (%s) refused publication", i, c.ev.Kind())
		}
		if c.durable {
			wantPieces++
		}
	}
	if !rs.started {
		t.Fatal("recorder never began the stream")
	}

	// A fresh repository instance reads what the live one wrote — the
	// durability claim record() made at publish time.
	reopened := repoconversation.NewConversationRepository(dir)
	head, pieces, err := reopened.ReadReplyStream(t.Context(), "c_stream")
	if err != nil {
		t.Fatal(err)
	}
	if head.MessageID != rs.head.MessageID || head.MessageID == "" {
		t.Fatalf("head id = %q, recorder reserved %q", head.MessageID, rs.head.MessageID)
	}
	if head.Author.ProviderID != "gw1" || head.Author.ModelID != "m1" {
		t.Fatalf("head author = %+v", head.Author)
	}
	if head.CreatedAt.IsZero() {
		t.Fatal("head has no createdAt")
	}
	if len(pieces) != wantPieces {
		t.Fatalf("pieces = %d, want %d durable events", len(pieces), wantPieces)
	}
	text := func(i int) string {
		if pieces[i].Part == nil {
			t.Fatalf("piece %d is not a part: %+v", i, pieces[i])
		}
		return pieces[i].Part.Kind + ":" + pieces[i].Part.Text
	}
	if got := text(0); got != "text:Hello " {
		t.Fatalf("piece 0 = %q", got)
	}
	if got := text(1); got != "reasoning:thinking" {
		t.Fatalf("piece 1 = %q", got)
	}
	if got := text(2); got != "reasoning:sum" {
		t.Fatalf("piece 2 = %q", got)
	}
	if got := text(3); got != "text:world" {
		t.Fatalf("piece 3 = %q", got)
	}
	if pieces[4].Part == nil || pieces[4].Part.Kind != entity.MessagePartMedia {
		t.Fatalf("piece 4 = %+v, want media part", pieces[4])
	}
	if got := text(5); got != `plan:["a","b"]` {
		t.Fatalf("piece 5 = %q", got)
	}
	if pieces[6].Call == nil || pieces[6].Call.ID() != "call_1" || pieces[6].Call.Name() != "exec" {
		t.Fatalf("piece 6 = %+v, want call_1 introduction", pieces[6])
	}
	if pieces[7].CallID != "call_1" || pieces[7].Output != "out1" || pieces[7].Result != nil {
		t.Fatalf("piece 7 = %+v", pieces[7])
	}
	if pieces[8].CallID != "call_1" || pieces[8].Output != "out2" {
		t.Fatalf("piece 8 = %+v", pieces[8])
	}
	if pieces[9].CallID != "call_1" || pieces[9].Result == nil || *pieces[9].Result {
		t.Fatalf("piece 9 = %+v, want result:false", pieces[9])
	}
	if pieces[10].Call == nil || pieces[10].Call.ID() != "call_2" || pieces[10].Call.Type() != enum.TooltypeDelegated {
		t.Fatalf("piece 10 = %+v, want delegated call_2", pieces[10])
	}
	if pieces[11].CallID != "call_2" || pieces[11].Result == nil || !*pieces[11].Result {
		t.Fatalf("piece 11 = %+v, want result:true", pieces[11])
	}
}

// The first journal failure latches: every later event — durable or
// control — is refused, and persist declines to write an unfiltered
// canonical message the journal never saw.
func TestReplyStreamErrorLatchesAndRefusesPersist(t *testing.T) {
	t.Run("append failure mid-stream", func(t *testing.T) {
		dir := t.TempDir()
		inner := repoconversation.NewConversationRepository(dir)
		seedStreamRoom(t, inner, "c_latch")
		repo := &brokenStreamRepo{Conversation: inner, appendErr: errors.New("disk full")}

		rs := newReplyStream(repo, "c_latch", valueobject.Author{ProviderID: "gw1", ModelID: "m1"})
		if !rs.record(t.Context(), event.NewDeltaEvent("first")) {
			t.Fatal("first durable event refused")
		}
		if rs.record(t.Context(), event.NewDeltaEvent("second")) {
			t.Fatal("event after journal failure published")
		}
		if rs.record(t.Context(), event.NewStatusEvent(enum.TurnStatusRetryWait, 0)) {
			t.Fatal("control event after latch published")
		}
		msg, err := entity.NewMessage(enum.RoleAssistant, "canonical")
		if err != nil {
			t.Fatal(err)
		}
		if err := rs.persist(t.Context(), &msg); err == nil {
			t.Fatal("persist wrote despite latched journal error")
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
		if rs.record(t.Context(), event.NewDeltaEvent("first")) {
			t.Fatal("event published with no journal")
		}
		if rs.started {
			t.Fatal("stream reported started without a successful begin")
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
	if _, err := os.Stat(journalPath(dir, "c_plain")); !os.IsNotExist(err) {
		t.Fatal("journal file created for a stream that never began")
	}
}

// A streamed persist stamps the reserved id onto the canonical message so
// the idempotent commit reconciles by identity; the journal stays until
// the caller's outcome save clears it, and a same-id retry inserts nothing.
func TestReplyStreamPersistReusesStreamID(t *testing.T) {
	dir := t.TempDir()
	repo := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, repo, "c_commit")

	rs := newReplyStream(repo, "c_commit", valueobject.Author{ProviderID: "gw1", ModelID: "m1"})
	if !rs.record(t.Context(), event.NewDeltaEvent("partial")) {
		t.Fatal("durable event refused")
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
	// The journal is evidence until the outcome save clears it.
	if _, pieces, err := repo.ReadReplyStream(t.Context(), "c_commit"); err != nil || len(pieces) != 1 {
		t.Fatalf("journal after persist: pieces=%d err=%v", len(pieces), err)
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
// journal clears only after the canonical commit lands.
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
	if err := repo.BeginReplyStream(t.Context(), "c_recover", head, pieces[0]); err != nil {
		t.Fatal(err)
	}
	for _, p := range pieces[1:] {
		if err := repo.AppendReplyStream(t.Context(), "c_recover", p); err != nil {
			t.Fatal(err)
		}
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
	// Journal cleared only after the canonical commit.
	if _, pieces, err := repo.ReadReplyStream(t.Context(), "c_recover"); err != nil || len(pieces) != 0 {
		t.Fatalf("journal after recovery: pieces=%d err=%v", len(pieces), err)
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
	if err := repo.BeginReplyStream(t.Context(), "c_done", head, pieces[0]); err != nil {
		t.Fatal(err)
	}
	for _, p := range pieces[1:] {
		if err := repo.AppendReplyStream(t.Context(), "c_done", p); err != nil {
			t.Fatal(err)
		}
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
	if err := repo.BeginReplyStream(t.Context(), "c_restart", head, pieces[0]); err != nil {
		t.Fatal(err)
	}
	for _, p := range pieces[1:] {
		if err := repo.AppendReplyStream(t.Context(), "c_restart", p); err != nil {
			t.Fatal(err)
		}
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

// Crash between canonical append and journal clear: the idempotent commit
// finds the message already canonical, keeps the original body, and
// recovery still clears the journal without duplicating.
func TestRecoverReplyStreamCanonicalAlreadyExists(t *testing.T) {
	dir := t.TempDir()
	repo := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, repo, "c_dup")

	head := streamHead(t)
	text := entity.MessagePart{Kind: entity.MessagePartText, Text: "journaled text"}
	pieces := []drepo.ReplyStreamPiece{{Part: &text}}
	if err := repo.BeginReplyStream(t.Context(), "c_dup", head, pieces[0]); err != nil {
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
	if err != nil || !recovered {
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
	if _, pieces, err := repo.ReadReplyStream(t.Context(), "c_dup"); err != nil || len(pieces) != 0 {
		t.Fatalf("journal after recovery: pieces=%d err=%v", len(pieces), err)
	}
}

// A persistence failure leaves the journal in place for the next boot —
// recovery reports the error and keeps the evidence.
func TestRecoverReplyStreamErrorLeavesJournal(t *testing.T) {
	dir := t.TempDir()
	inner := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, inner, "c_fail")
	repo := &brokenStreamRepo{Conversation: inner, persistErr: errors.New("disk full")}

	head := streamHead(t)
	text := entity.MessagePart{Kind: entity.MessagePartText, Text: "kept"}
	if err := repo.BeginReplyStream(t.Context(), "c_fail", head, drepo.ReplyStreamPiece{Part: &text}); err != nil {
		t.Fatal(err)
	}
	recovered, err := RecoverReplyStream(t.Context(), repo, "c_fail", enum.InterruptCauseDied)
	if err == nil {
		t.Fatal("recovery reported success over a failed commit")
	}
	if recovered {
		t.Fatal("recovery reported handled over a failed commit")
	}
	if _, pieces, err := inner.ReadReplyStream(t.Context(), "c_fail"); err != nil || len(pieces) != 1 {
		t.Fatalf("journal after failed recovery: pieces=%d err=%v", len(pieces), err)
	}
}

// Empty, missing, and torn-to-nothing journals are debris: cleared,
// reported unhandled, never an error. Interior corruption is a read
// error and keeps the file.
func TestRecoverReplyStreamDebris(t *testing.T) {
	dir := t.TempDir()
	repo := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, repo, "c_missing")
	seedStreamRoom(t, repo, "c_torn")

	recovered, err := RecoverReplyStream(t.Context(), repo, "c_missing", enum.InterruptCauseDied)
	if err != nil || recovered {
		t.Fatalf("missing journal: recovered=%v err=%v", recovered, err)
	}

	// A single corrupt line is the forgiven tail: the journal reads as
	// empty and the leftover file is removed.
	if err := os.MkdirAll(filepath.Dir(journalPath(dir, "c_torn")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journalPath(dir, "c_torn"), []byte("BROKEN!\n\n \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	recovered, err = RecoverReplyStream(t.Context(), repo, "c_torn", enum.InterruptCauseDied)
	if err != nil || recovered {
		t.Fatalf("torn journal: recovered=%v err=%v", recovered, err)
	}
	if _, err := os.Stat(journalPath(dir, "c_torn")); !os.IsNotExist(err) {
		t.Fatal("torn journal file not removed")
	}

	// Good record then corruption: a read error, file kept.
	seedStreamRoom(t, repo, "c_corrupt")
	head := streamHead(t)
	text := entity.MessagePart{Kind: entity.MessagePartText, Text: "good"}
	if err := repo.BeginReplyStream(t.Context(), "c_corrupt", head, drepo.ReplyStreamPiece{Part: &text}); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(journalPath(dir, "c_corrupt"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("BROKEN!\n{\"also\":\"bad\"}\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	recovered, err = RecoverReplyStream(t.Context(), repo, "c_corrupt", enum.InterruptCauseDied)
	if err == nil {
		t.Fatal("interior corruption read as success")
	}
	if recovered {
		t.Fatal("interior corruption reported handled")
	}
	if _, err := os.Stat(journalPath(dir, "c_corrupt")); err != nil {
		t.Fatal("corrupt journal file removed on read error")
	}
}

// Activity for a call the journal never introduced is evidence that must
// not be silently dropped: recovery fails and keeps the journal.
func TestRecoverReplyStreamUnknownCallActivity(t *testing.T) {
	dir := t.TempDir()
	repo := repoconversation.NewConversationRepository(dir)
	seedStreamRoom(t, repo, "c_ghost")

	head := streamHead(t)
	text := entity.MessagePart{Kind: entity.MessagePartText, Text: "x"}
	if err := repo.BeginReplyStream(t.Context(), "c_ghost", head, drepo.ReplyStreamPiece{Part: &text}); err != nil {
		t.Fatal(err)
	}
	if err := repo.AppendReplyStream(t.Context(), "c_ghost", drepo.ReplyStreamPiece{CallID: "ghost", Output: "orphan"}); err != nil {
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
	if _, pieces, err := repo.ReadReplyStream(t.Context(), "c_ghost"); err != nil || len(pieces) != 2 {
		t.Fatalf("journal after failed recovery: pieces=%d err=%v", len(pieces), err)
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
	if err := repo.BeginReplyStream(t.Context(), "c_think", head, pieces[0]); err != nil {
		t.Fatal(err)
	}
	if err := repo.AppendReplyStream(t.Context(), "c_think", pieces[1]); err != nil {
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
// parts: the journal records them in arrival order — the same bytes finish
// assembly would append — while request and control events still never
// touch the journal. Recovery projects the parts verbatim.
func TestReplyStreamResolvedAndSteerPartsJournal(t *testing.T) {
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
	// interleave the durable ones: only the six transcript events may
	// journal.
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

	reopened := repoconversation.NewConversationRepository(dir)
	_, pieces, err := reopened.ReadReplyStream(t.Context(), "c_parts")
	if err != nil {
		t.Fatal(err)
	}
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

	// Recovery projects every part verbatim, in journal order.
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
