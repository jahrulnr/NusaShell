package appconversation

import (
	"bytes"
	"context"
	"encoding/json"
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
)

// seedOpenReply leaves a room the way a dead turn does: the record says a turn
// runs, and the history holds a reply without its end.
func seedOpenReply(t *testing.T, app *ConversationApp, convID string, pieces ...drepo.ReplyStreamPiece) drepo.ReplyStreamHead {
	t.Helper()
	conv, err := app.deps.Convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	conv.SetTerminal(TerminalRunning)
	if err := app.deps.Convs.SaveOutcome(t.Context(), conv); err != nil {
		t.Fatal(err)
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
	if err := app.deps.Convs.BeginReplyStream(t.Context(), convID, head, pieces); err != nil {
		t.Fatal(err)
	}
	return head
}

// openPieces counts what the room's open streams hold.
func openPieces(t *testing.T, convs drepo.Conversation, convID string) int {
	t.Helper()
	open, err := convs.OpenReplyStreams(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, o := range open {
		n += len(o.Pieces)
	}
	return n
}

// bodyCaptureHandler answers every turn request, counts it, and keeps the
// request bodies so a test can prove what history the model was shown.
type bodyCapture struct {
	mu     sync.Mutex
	bodies [][]byte
}

func (c *bodyCapture) handler(hits *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.bodies = append(c.bodies, body)
		c.mu.Unlock()
		// Counted last: a test that saw the hit may read the body.
		hits.Add(1)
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

// The boot sweep materializes an unfinished reply before death-settle
// and eligibility: the recovered assistant reply becomes the interrupted
// tail, its open tool call carries the died stamp (so #301 continues with
// a nudge instead of rerunning the tool), and the continuation's model
// request already contains the recovered output.
func TestContinueSweepRecoversAnUnfinishedReply(t *testing.T) {
	var hits atomic.Int32
	capture := &bodyCapture{}
	dir := t.TempDir()
	app, _ := fixtureAt(t, dir, capture.handler(&hits), nil)

	// Eligible died room whose reply was mid-stream when the process died:
	// text plus an open origin call with output chunks but no result.
	seedInterruptedRoom(t, app, "c_stream", enum.InterruptCauseDied, time.Now().Add(-time.Minute), "input")
	call := mustSweepCall(t, "call_1", "exec", `{"command":"ls"}`, enum.TooltypeOrigin)
	text := entity.MessagePart{Kind: entity.MessagePartText, Text: "streamed partial answer"}
	head := seedOpenReply(t, app, "c_stream",
		drepo.ReplyStreamPiece{Part: &text},
		drepo.ReplyStreamPiece{Call: &call},
		drepo.ReplyStreamPiece{CallID: "call_1", Output: "chunk one"},
		drepo.ReplyStreamPiece{CallID: "call_1", Output: "chunk two"},
	)

	if err := app.ContinueSweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the continuation turn", func() bool { return hits.Load() == 1 })

	// Recovered reply is canonical history under the stream's id.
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

	// The recovery closed the stream; the continuation streams its own reply
	// while it runs.
	waitFor(t, "the continuation's reply", func() bool { return openPieces(t, app.deps.Convs, "c_stream") == 0 })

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

// A room with a live turn owns its stream: the sweep leaves it alone.
func TestContinueSweepSkipsLiveRoom(t *testing.T) {
	var hits atomic.Int32
	app, _ := fixture(t, countingHandler(&hits))

	seedInterruptedRoom(t, app, "c_live", enum.InterruptCauseDied, time.Now().Add(-time.Minute), "input")
	call := mustSweepCall(t, "call_1", "exec", `{}`, enum.TooltypeOrigin)
	text := entity.MessagePart{Kind: entity.MessagePartText, Text: "live stream"}
	seedOpenReply(t, app, "c_live",
		drepo.ReplyStreamPiece{Part: &text},
		drepo.ReplyStreamPiece{Call: &call},
	)

	app.BeginTurn("c_live")
	defer app.EndTurn("c_live")

	if err := app.ContinueSweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := openPieces(t, app.deps.Convs, "c_live"); n != 2 {
		t.Fatalf("live room's open pieces = %d, want untouched 2", n)
	}
	time.Sleep(200 * time.Millisecond)
	if got := hits.Load(); got != 0 {
		t.Fatalf("live room posted %d turns", got)
	}
}

// One room whose history cannot be read must not keep the server from starting
// or the other rooms from going on. It is left as it is, and not continued.
func TestContinueSweepLeavesADamagedRoomAlone(t *testing.T) {
	var hits atomic.Int32
	capture := &bodyCapture{}
	dir := t.TempDir()
	app, _ := fixtureAt(t, dir, capture.handler(&hits), nil)
	for _, id := range []string{"c_bad", "c_good"} {
		seedInterruptedRoom(t, app, id, enum.InterruptCauseDied, time.Now().Add(-time.Minute), "input")
		text := entity.MessagePart{Kind: entity.MessagePartText, Text: "partial " + id}
		seedOpenReply(t, app, id, drepo.ReplyStreamPiece{Part: &text})
	}
	path := filepath.Join(dir, "c_bad", "active.jsonl")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	damaged := append([]byte("BROKEN!\n"), raw...)
	if err := os.WriteFile(path, damaged, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := app.ContinueSweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the good room's continuation", func() bool { return hits.Load() == 1 })
	if body := capture.last(); !strings.Contains(body, "partial c_good") {
		t.Fatalf("continuation request = %.400s", body)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, damaged) {
		t.Fatalf("the damaged history was changed: %v", err)
	}
}

// The sweep asks only rooms a turn ran in: with thousands of rooms, a start
// must not read every history.
func TestContinueSweepReadsOnlyRoomsATurnRanIn(t *testing.T) {
	var hits atomic.Int32
	var asked []string
	wrap := func(c drepo.Conversation) drepo.Conversation {
		return &countStreamReads{Conversation: c, asked: &asked}
	}
	app, _ := fixtureAt(t, t.TempDir(), countingHandler(&hits), wrap)
	for _, id := range []string{"c_idle", "c_ran"} {
		conv, err := aggregate.NewConversation(id)
		if err != nil {
			t.Fatal(err)
		}
		if id == "c_ran" {
			conv.SetTerminal(TerminalRunning)
		}
		if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.ContinueSweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != "c_ran" {
		t.Fatalf("histories read at boot = %v, want only c_ran", asked)
	}
}

type countStreamReads struct {
	drepo.Conversation
	asked *[]string
}

func (c *countStreamReads) OpenReplyStreams(ctx context.Context, convID string) ([]drepo.ReplyStream, error) {
	*c.asked = append(*c.asked, convID)
	return c.Conversation.OpenReplyStreams(ctx, convID)
}

func mustSweepCall(t *testing.T, id, name, input string, tt enum.Tooltype) entity.ToolCall {
	t.Helper()
	call, err := entity.NewToolCall(id, name, input, tt)
	if err != nil {
		t.Fatal(err)
	}
	return call
}
