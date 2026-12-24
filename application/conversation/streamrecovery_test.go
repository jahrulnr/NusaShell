package appconversation

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// seedReplyJournal writes a pending reply journal the way a dead turn
// leaves it: head identity plus the pieces argument list, first piece
// carried by the begin record.
func seedReplyJournal(t *testing.T, app *ConversationApp, convID string, pieces ...drepo.ReplyStreamPiece) drepo.ReplyStreamHead {
	t.Helper()
	if len(pieces) == 0 {
		t.Fatal("seedReplyJournal needs at least one piece")
	}
	seed, err := entity.NewMessage(enum.RoleAssistant, "")
	if err != nil {
		t.Fatal(err)
	}
	head := drepo.ReplyStreamHead{
		MessageID: seed.ID(),
		Author:    valueobject.Author{ProviderID: "gw1", ModelID: "m1"},
		CreatedAt: seed.CreatedAt(),
	}
	if err := app.deps.Convs.BeginReplyStream(t.Context(), convID, head, pieces[0]); err != nil {
		t.Fatal(err)
	}
	for _, p := range pieces[1:] {
		if err := app.deps.Convs.AppendReplyStream(t.Context(), convID, p); err != nil {
			t.Fatal(err)
		}
	}
	return head
}

func streamPieces(t *testing.T, app *ConversationApp, convID string) []drepo.ReplyStreamPiece {
	t.Helper()
	_, pieces, err := app.deps.Convs.ReadReplyStream(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	return pieces
}

// bodyCaptureHandler answers every turn request, counts it, and keeps the
// request bodies so a test can prove what history the model was shown.
type bodyCapture struct {
	mu     sync.Mutex
	bodies [][]byte
}

func (c *bodyCapture) handler(hits *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.bodies = append(c.bodies, body)
		c.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": "pong"},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	}
}

func (c *bodyCapture) last() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.bodies) == 0 {
		return ""
	}
	return string(c.bodies[len(c.bodies)-1])
}

// The boot sweep materializes a pending reply journal before death-settle
// and eligibility: the recovered assistant reply becomes the interrupted
// tail, its open tool call carries the died stamp (so #301 continues with
// a nudge instead of rerunning the tool), and the continuation's model
// request already contains the recovered output.
func TestContinueSweepRecoversStreamJournal(t *testing.T) {
	var hits atomic.Int32
	capture := &bodyCapture{}
	dir := t.TempDir()
	app, _ := fixtureAt(t, dir, capture.handler(&hits), nil)

	// Eligible died room whose reply was mid-stream when the process died:
	// text plus an open origin call with output chunks but no result.
	seedInterruptedRoom(t, app, "c_stream", enum.InterruptCauseDied, time.Now().Add(-time.Minute), "input")
	call := mustSweepCall(t, "call_1", "exec", `{"command":"ls"}`, enum.TooltypeOrigin)
	text := entity.MessagePart{Kind: entity.MessagePartText, Text: "streamed partial answer"}
	head := seedReplyJournal(t, app, "c_stream",
		drepo.ReplyStreamPiece{Part: &text},
		drepo.ReplyStreamPiece{Call: &call},
		drepo.ReplyStreamPiece{CallID: "call_1", Output: "chunk one"},
		drepo.ReplyStreamPiece{CallID: "call_1", Output: "chunk two"},
	)

	// A second room with no journal and no interruption: the sweep must
	// not write one for it.
	plain, err := aggregate.NewConversation("c_plain")
	if err != nil {
		t.Fatal(err)
	}
	plain.SetProviderID("gw1")
	plain.SetModelID("m1")
	user, err := entity.NewMessage(enum.RoleUser, "hi")
	if err != nil {
		t.Fatal(err)
	}
	plain.Append(user)
	if err := app.deps.Convs.Save(t.Context(), plain); err != nil {
		t.Fatal(err)
	}
	persistMessages(t, app, "c_plain", plain)

	if err := app.ContinueSweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the continuation turn", func() bool { return hits.Load() == 1 })

	// Recovered reply is canonical history under the journal's head id.
	conv, err := app.deps.Convs.Load(t.Context(), "c_stream")
	if err != nil {
		t.Fatal(err)
	}
	var msg *entity.Message
	for i := range conv.Messages() {
		m := conv.Messages()[i]
		if m.ID() == head.MessageID {
			cp := m
			msg = &cp
		}
	}
	if msg == nil {
		t.Fatal("recovered message missing from history")
	}
	if msg.Content() != "streamed partial answer" {
		t.Fatalf("recovered content = %q", msg.Content())
	}
	if msg.FinishReason() != enum.FinishReasonInterrupted || msg.InterruptCause() != enum.InterruptCauseDied {
		t.Fatalf("finish=%s cause=%s", msg.FinishReason(), msg.InterruptCause())
	}
	if len(msg.ToolCalls()) != 1 {
		t.Fatalf("tool calls = %d", len(msg.ToolCalls()))
	}
	call = msg.ToolCalls()[0]
	if !call.Failed() || !call.HasOutput() {
		t.Fatalf("call failed=%v hasOutput=%v", call.Failed(), call.HasOutput())
	}
	if !strings.Contains(call.Output(), "chunk onechunk two") ||
		!strings.Contains(call.Output(), "interrupted — nusashell died before this tool finished") {
		t.Fatalf("call output = %q", call.Output())
	}

	// Journal cleared by the successful recovery; the journal-less room
	// never grew one. The continuation journals its own reply while it runs,
	// and could not have started one over a journal recovery left behind.
	waitFor(t, "the reply journal clearing", func() bool { return len(streamPieces(t, app, "c_stream")) == 0 })
	if _, err := os.Stat(filepath.Join(dir, "c_plain", "stream.jsonl")); !os.IsNotExist(err) {
		t.Fatal("sweep wrote a journal for a room that never streamed")
	}

	// The continuation posted exactly once — the stamped call is not
	// pending, so nothing reran it — and its request already carried the
	// recovered output.
	if got := hits.Load(); got != 1 {
		t.Fatalf("model hits = %d", got)
	}
	nudges := harnessNudges(t, app, "c_stream")
	if len(nudges) != 1 {
		t.Fatalf("nudges = %v — eligible tail did not nudge", nudges)
	}
	if body := capture.last(); !strings.Contains(body, "streamed partial answer") {
		t.Fatalf("continuation request missing recovered output: %.400s", body)
	}
}

// A room with a live turn owns its journal: the sweep leaves both the
// file and the room alone.
func TestContinueSweepSkipsLiveRoom(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))

	seedInterruptedRoom(t, app, "c_live", enum.InterruptCauseDied, time.Now().Add(-time.Minute), "input")
	call := mustSweepCall(t, "call_1", "exec", `{}`, enum.TooltypeOrigin)
	text := entity.MessagePart{Kind: entity.MessagePartText, Text: "live stream"}
	seedReplyJournal(t, app, "c_live",
		drepo.ReplyStreamPiece{Part: &text},
		drepo.ReplyStreamPiece{Call: &call},
	)

	app.BeginTurn("c_live")
	defer app.EndTurn("c_live")

	if err := app.ContinueSweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if pieces := streamPieces(t, app, "c_live"); len(pieces) != 2 {
		t.Fatalf("live room journal pieces = %d, want untouched 2", len(pieces))
	}
	time.Sleep(200 * time.Millisecond)
	if got := hits.Load(); got != 0 {
		t.Fatalf("live room posted %d turns", got)
	}
}

// failStreamRead breaks journal reads for one room: the sweep must return
// a contextual error and launch no continuation for any room, leaving the
// journal evidence in place.
type failStreamRead struct {
	drepo.Conversation
	convID string
}

func (f *failStreamRead) ReadReplyStream(ctx context.Context, convID string) (drepo.ReplyStreamHead, []drepo.ReplyStreamPiece, error) {
	if convID == f.convID {
		return drepo.ReplyStreamHead{}, nil, errors.New("journal store gone")
	}
	return f.Conversation.ReadReplyStream(ctx, convID)
}

func TestContinueSweepRecoveryErrorStopsSweep(t *testing.T) {
	var hits atomic.Int32
	wrap := func(c drepo.Conversation) drepo.Conversation {
		return &failStreamRead{Conversation: c, convID: "c_bad"}
	}
	dir := t.TempDir()
	app, _ := fixtureAt(t, dir, countingHandler(&hits), wrap)

	for _, id := range []string{"c_bad", "c_good"} {
		seedInterruptedRoom(t, app, id, enum.InterruptCauseDied, time.Now().Add(-time.Minute), "input")
		text := entity.MessagePart{Kind: entity.MessagePartText, Text: "partial " + id}
		seedReplyJournal(t, app, id, drepo.ReplyStreamPiece{Part: &text})
	}

	err := app.ContinueSweep(t.Context())
	if err == nil {
		t.Fatal("sweep succeeded over a journal read failure")
	}
	if !strings.Contains(err.Error(), "c_bad") {
		t.Fatalf("error = %v, want the failing room named", err)
	}
	time.Sleep(300 * time.Millisecond)
	if got := hits.Load(); got != 0 {
		t.Fatalf("sweep launched %d continuations after recovery failure", got)
	}
	// The failing wrapper still answers other rooms; read the evidence
	// back through a fresh unwrapped repository on the same tree.
	fresh := repoconversation.NewConversationRepository(dir)
	_, pieces, err := fresh.ReadReplyStream(t.Context(), "c_bad")
	if err != nil || len(pieces) != 1 {
		t.Fatalf("failed room's journal pieces = %d err=%v, want evidence kept", len(pieces), err)
	}
}

func mustSweepCall(t *testing.T, id, name, input string, tt enum.Tooltype) entity.ToolCall {
	t.Helper()
	call, err := entity.NewToolCall(id, name, input, tt)
	if err != nil {
		t.Fatal(err)
	}
	return call
}
