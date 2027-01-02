package job

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// previewTool streams scripted chunks through the turn's emit callback,
// then either answers with result or — when block is set — waits for its
// context to die the way a canceled executor does.
type previewTool struct {
	schema    valueobject.ToolSchema
	chunks    []string
	result    string
	block     bool
	pause     time.Duration // between chunks
	started   chan struct{}
	startOnce sync.Once
	calls     atomic.Int32
}

func newPreviewTool(t *testing.T, name string, chunks []string, result string, block bool) *previewTool {
	t.Helper()
	schema, err := valueobject.NewToolSchema(name, "test tool",
		json.RawMessage(`{"type":"object","properties":{}}`),
		true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	return &previewTool{schema: schema, chunks: chunks, result: result, block: block, started: make(chan struct{})}
}

func (tool *previewTool) Schema() valueobject.ToolSchema { return tool.schema }

func (tool *previewTool) Execute(ctx context.Context, _ entity.ToolCall, emit dservice.ToolEmitter) (dservice.ToolResult, error) {
	tool.calls.Add(1)
	tool.startOnce.Do(func() { close(tool.started) })
	for _, c := range tool.chunks {
		emit(c)
		time.Sleep(tool.pause)
	}
	if tool.block {
		<-ctx.Done()
		return dservice.ToolResult{}, ctx.Err()
	}
	return dservice.ToolResult{Text: tool.result}, nil
}

func previewDeps(t *testing.T, dir string, tools map[string]dservice.Tool) (Deps, EnvironmentBundle) {
	t.Helper()
	bundle := EnvironmentBundle{Tools: tools}
	return Deps{
		Credentials:  testCredentials{},
		SummaryTool:  mustSummaryTool(t),
		Convs:        repoconversation.NewConversationRepository(dir),
		Config:       config.ConversationConfig{MaxTurnStep: 4},
		Environments: map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: bundle},
	}, bundle
}

func mustOriginCall(t *testing.T, id string) entity.ToolCall {
	t.Helper()
	call, err := entity.NewToolCall(id, "exec", `{"command":"run"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	return call
}

// pendingCallRoom saves a room whose last message is an assistant reply
// carrying the given still-pending origin calls — the state finishPending
// picks up — with the room's tool catalog admitting "exec".
func pendingCallRoom(t *testing.T, d Deps, bundle EnvironmentBundle, convID string, calls ...entity.ToolCall) *aggregate.Conversation {
	t.Helper()
	conv := seedRoom(t, d.Convs, convID, "hi")
	m, err := entity.NewMessage(enum.RoleAssistant, "running tools")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range calls {
		if err := m.AddToolCall(c); err != nil {
			t.Fatal(err)
		}
	}
	m.SetFinishReason(enum.FinishReasonToolCalls)
	conv.Append(m)
	conv.SetTools(roomToolSchemas(t.Context(), conv, bundle, d.SummaryTool, false).wire)
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Convs.AppendMessage(t.Context(), convID, m); err != nil {
		t.Fatal(err)
	}
	return conv
}

func callOutput(t *testing.T, convs drepo.Conversation, convID, callID string) entity.ToolCall {
	t.Helper()
	loaded, err := convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range slices.Backward(loaded.Messages()) {
		for _, tc := range v.ToolCalls() {
			if tc.ID() == callID {
				return tc
			}
		}
	}
	t.Fatalf("call %s not found in %s", callID, convID)
	return entity.ToolCall{}
}

func noOpenStream(t *testing.T, dir, convID string) {
	t.Helper()
	if _, pieces := openStream(t, dir, convID); len(pieces) != 0 {
		t.Fatalf("open pieces = %+v", pieces)
	}
}

// A tool's live output is shown at once and is in the history while the tool
// still runs, where the call itself stays pending. The terminal result
// publishes only after the call's output is stored, which closes the recording.
func TestToolPreviewReachesTheHistoryWhileItRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		tool := newPreviewTool(t, "exec", []string{"chunk one ", "chunk two"}, "chunk one chunk two done", false)
		tool.pause = 2 * streamFlushAfter
		d, bundle := previewDeps(t, dir, map[string]dservice.Tool{"exec": tool})
		conv := pendingCallRoom(t, d, bundle, "room-prev", mustOriginCall(t, "call_1"))
		ownerID := conv.Last().ID()

		var published []string
		var sawResult bool
		onEvent := func(ev event.TurnEvent) {
			switch ev.Kind() {
			case enum.TurnEventToolOutput:
				head, pieces := openStream(t, dir, "room-prev")
				if len(pieces) != len(published) {
					t.Errorf("history holds %d of %d chunks shown before", len(pieces), len(published))
				}
				for i, p := range pieces {
					if head.ToolCallID != "call_1" || head.MessageID != ownerID || p.Output != published[i] {
						t.Errorf("recording on %+v, piece %d = %+v, want %q", head, i, p, published[i])
					}
				}
				published = append(published, ev.Delta())
				if tc := callOutput(t, d.Convs, "room-prev", "call_1"); tc.HasOutput() {
					t.Error("stored call gained output before the result settled")
				}
			case enum.TurnEventToolResult:
				sawResult = true
				tc := callOutput(t, d.Convs, "room-prev", "call_1")
				if !tc.HasOutput() || tc.Output() != "chunk one chunk two done" {
					t.Errorf("stored output at result event = %q", tc.Output())
				}
				noOpenStream(t, dir, "room-prev")
			}
		}
		hit, err := d.finishPending(t.Context(), "room-prev", conv, bundle, entity.Model{}, conv.Last(), onEvent, valueobject.TurnOrigin{}, false)
		if err != nil || hit {
			t.Fatalf("finishPending = %v, %v", hit, err)
		}
		if !sawResult {
			t.Fatal("no terminal result event")
		}
		// Two live chunks plus the settled tail — the result's extension
		// over the streamed head crosses as one late chunk.
		if len(published) != 3 || published[2] != " done" {
			t.Fatalf("published chunks = %v", published)
		}
		tc := callOutput(t, d.Convs, "room-prev", "call_1")
		if tc.Output() != "chunk one chunk two done" || tc.Failed() {
			t.Fatalf("stored call = %q failed=%v", tc.Output(), tc.Failed())
		}
		noOpenStream(t, dir, "room-prev")
	})
}

// Recovery patches the recorded output onto the call's existing
// owner message — died and restart markers, failed evidence #301 reads —
// and a second sweep changes nothing.
func TestRecoverToolStreamPatchesOwnerCall(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cause  enum.InterruptCause
		marker string
	}{
		{"died", enum.InterruptCauseDied, "\ninterrupted — nusashell died before this tool finished"},
		{"restart", enum.InterruptCauseRestart, "\ninterrupted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			convs := repoconversation.NewConversationRepository(dir)
			conv := seedRoom(t, convs, "room-tool", "hi")
			m, err := entity.NewMessage(enum.RoleAssistant, "running it")
			if err != nil {
				t.Fatal(err)
			}
			if err := m.AddToolCall(mustOriginCall(t, "call_1")); err != nil {
				t.Fatal(err)
			}
			conv.Append(m)
			if err := convs.Save(t.Context(), conv); err != nil {
				t.Fatal(err)
			}
			if _, err := convs.AppendMessage(t.Context(), "room-tool", m); err != nil {
				t.Fatal(err)
			}
			head := drepo.ReplyStreamHead{MessageID: m.ID(), Author: m.Author(), CreatedAt: m.CreatedAt(), ToolCallID: "call_1"}
			if err := convs.BeginReplyStream(t.Context(), "room-tool", head, []drepo.ReplyStreamPiece{{CallID: "call_1", Output: "partial "}}); err != nil {
				t.Fatal(err)
			}
			if err := convs.AppendReplyStream(t.Context(), "room-tool", head, []drepo.ReplyStreamPiece{{CallID: "call_1", Output: "view"}}); err != nil {
				t.Fatal(err)
			}

			recovered, err := RecoverReplyStream(t.Context(), convs, "room-tool", tc.cause)
			if err != nil || !recovered {
				t.Fatalf("RecoverReplyStream = %v, %v", recovered, err)
			}
			got := callOutput(t, convs, "room-tool", "call_1")
			want := "partial view" + tc.marker
			if got.Output() != want || !got.Failed() || !got.HasOutput() {
				t.Fatalf("recovered call = %q failed=%v", got.Output(), got.Failed())
			}
			noOpenStream(t, dir, "room-tool")

			// A second sweep is a no-op: no open stream, no duplicate patch.
			again, err := RecoverReplyStream(t.Context(), convs, "room-tool", tc.cause)
			if err != nil || again {
				t.Fatalf("second recovery = %v, %v", again, err)
			}
			if got := callOutput(t, convs, "room-tool", "call_1"); got.Output() != want {
				t.Fatalf("output after second sweep = %q", got.Output())
			}
		})
	}
}

// Canonical truth wins: a call that already HasOutput keeps its stored
// result, and the recording is closed without becoming an output.
func TestRecoverToolStreamCanonicalAlreadyPatched(t *testing.T) {
	dir := t.TempDir()
	convs := repoconversation.NewConversationRepository(dir)
	conv := seedRoom(t, convs, "room-done", "hi")
	m, err := entity.NewMessage(enum.RoleAssistant, "running it")
	if err != nil {
		t.Fatal(err)
	}
	call := mustOriginCall(t, "call_1")
	call.SetStoredOutput("canonical result", "")
	call.SetFailed(false)
	if err := m.AddToolCall(call); err != nil {
		t.Fatal(err)
	}
	conv.Append(m)
	if err := convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if _, err := convs.AppendMessage(t.Context(), "room-done", m); err != nil {
		t.Fatal(err)
	}
	head := drepo.ReplyStreamHead{MessageID: m.ID(), Author: m.Author(), CreatedAt: m.CreatedAt(), ToolCallID: "call_1"}
	if err := convs.BeginReplyStream(t.Context(), "room-done", head, []drepo.ReplyStreamPiece{{CallID: "call_1", Output: "preview "}}); err != nil {
		t.Fatal(err)
	}
	recovered, err := RecoverReplyStream(t.Context(), convs, "room-done", enum.InterruptCauseDied)
	if err != nil || !recovered {
		t.Fatalf("RecoverReplyStream = %v, %v", recovered, err)
	}
	got := callOutput(t, convs, "room-done", "call_1")
	if got.Output() != "canonical result" {
		t.Fatalf("output = %q, want the canonical result untouched", got.Output())
	}
	noOpenStream(t, dir, "room-done")
}

// A recording that names a message without its call is corruption: recovery
// fails and the recording stays. One whose message is not in the history has
// nothing to stand beside, and is left alone.
func TestRecoverToolStreamRefusesWrongOwner(t *testing.T) {
	seed := func(t *testing.T, convs drepo.Conversation, convID string) (ownerID, otherID string) {
		conv := seedRoom(t, convs, convID, "hi")
		owner, err := entity.NewMessage(enum.RoleAssistant, "owner")
		if err != nil {
			t.Fatal(err)
		}
		if err := owner.AddToolCall(mustOriginCall(t, "call_1")); err != nil {
			t.Fatal(err)
		}
		other, err := entity.NewMessage(enum.RoleAssistant, "other")
		if err != nil {
			t.Fatal(err)
		}
		conv.Append(owner)
		conv.Append(other)
		if err := convs.Save(t.Context(), conv); err != nil {
			t.Fatal(err)
		}
		if _, err := convs.AppendMessage(t.Context(), convID, owner); err != nil {
			t.Fatal(err)
		}
		if _, err := convs.AppendMessage(t.Context(), convID, other); err != nil {
			t.Fatal(err)
		}
		return owner.ID(), other.ID()
	}

	t.Run("reused id on different owner", func(t *testing.T) {
		dir := t.TempDir()
		convs := repoconversation.NewConversationRepository(dir)
		_, otherID := seed(t, convs, "room-wrong")
		head := drepo.ReplyStreamHead{MessageID: otherID, Author: valueobject.Author{}, CreatedAt: time.Now(), ToolCallID: "call_1"}
		if err := convs.BeginReplyStream(t.Context(), "room-wrong", head, []drepo.ReplyStreamPiece{{CallID: "call_1", Output: "x"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := RecoverReplyStream(t.Context(), convs, "room-wrong", enum.InterruptCauseDied); err == nil {
			t.Fatal("recovery on a foreign owner must fail")
		}
		if _, pieces := openStream(t, dir, "room-wrong"); len(pieces) == 0 {
			t.Fatal("recording closed despite refused recovery")
		}
	})

	t.Run("missing target", func(t *testing.T) {
		convs := repoconversation.NewConversationRepository(t.TempDir())
		seed(t, convs, "room-ghost")
		head := drepo.ReplyStreamHead{MessageID: "m_ghostowner", Author: valueobject.Author{}, CreatedAt: time.Now(), ToolCallID: "call_ghost"}
		// validID on MessageID: mint a real-looking id via a message.
		m, _ := entity.NewMessage(enum.RoleAssistant, "x")
		head.MessageID = m.ID()
		if err := convs.BeginReplyStream(t.Context(), "room-ghost", head, []drepo.ReplyStreamPiece{{CallID: "call_ghost", Output: "x"}}); err != nil {
			t.Fatal(err)
		}
		if recovered, err := RecoverReplyStream(t.Context(), convs, "room-ghost", enum.InterruptCauseDied); err != nil || recovered {
			t.Fatalf("recovery with no owning message = %v, %v", recovered, err)
		}
	})
}

// A normal cancel inside the executor — no final result — still owes the
// recorded output its place: the canonical call is patched from the
// recording before the cancel stamping runs, so persistInterrupted never
// overwrites it with a blank marker.
func TestToolPreviewSurvivesCancel(t *testing.T) {
	dir := t.TempDir()
	tool := newPreviewTool(t, "exec", []string{"partial "}, "", true)
	d, bundle := previewDeps(t, dir, map[string]dservice.Tool{"exec": tool})
	conv := pendingCallRoom(t, d, bundle, "room-cancel", mustOriginCall(t, "call_1"))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		<-tool.started
		cancel()
	}()
	_, err := d.finishPending(ctx, "room-cancel", conv, bundle, entity.Model{}, conv.Last(), func(event.TurnEvent) {}, valueobject.TurnOrigin{}, false)
	if apperror.As(err).StatusCode() != 408 {
		t.Fatalf("finishPending = %v, want 408", err)
	}
	got := callOutput(t, d.Convs, "room-cancel", "call_1")
	want := "partial \ninterrupted"
	if got.Output() != want || !got.Failed() {
		t.Fatalf("cancel-preserved call = %q failed=%v, want %q", got.Output(), got.Failed(), want)
	}
	noOpenStream(t, dir, "room-cancel")
}

// A failed write while a tool prints suppresses everything after it, ends the
// call on the storage error before any canonical settle or the next pending
// call, and leaves what was written for recovery.
func TestToolPreviewWriteFailureEndsTheCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		inner := repoconversation.NewConversationRepository(dir)
		repo := &brokenStreamRepo{Conversation: inner, appendErr: errors.New("disk full")}
		tool := newPreviewTool(t, "exec", []string{"one ", "two ", "three"}, "all done", false)
		tool.pause = 2 * streamFlushAfter
		bundle := EnvironmentBundle{Tools: map[string]dservice.Tool{"exec": tool}}
		d := Deps{
			Credentials: testCredentials{}, Heads: NewRoomHeads(), SummaryTool: mustSummaryTool(t), Convs: repo,
			Config: config.ConversationConfig{MaxTurnStep: 4},
		}
		conv := pendingCallRoom(t, d, bundle, "room-jfail",
			mustOriginCall(t, "call_1"), mustOriginCall(t, "call_2"))

		var published []string
		var sawResult bool
		onEvent := func(ev event.TurnEvent) {
			switch ev.Kind() {
			case enum.TurnEventToolOutput:
				published = append(published, ev.Delta())
			case enum.TurnEventToolResult:
				sawResult = true
			}
		}
		_, err := d.finishPending(t.Context(), "room-jfail", conv, bundle, entity.Model{}, conv.Last(), onEvent, valueobject.TurnOrigin{}, false)
		if err == nil {
			t.Fatal("a failed write must surface")
		}
		if apperror.As(err).StatusCode() != 500 {
			t.Fatalf("error = %v, want the storage 500", err)
		}
		// The first chunk was written in time; the second was shown and its write
		// failed, which cuts the call.
		if len(published) != 2 || published[1] != "two " {
			t.Fatalf("published = %q", published)
		}
		if sawResult {
			t.Fatal("terminal result published despite a failed write")
		}
		if got := tool.calls.Load(); got != 1 {
			t.Fatalf("executor ran %d times — the second pending call must never execute", got)
		}
		// Nothing settled canonical; what was written is recovered.
		if tc := callOutput(t, inner, "room-jfail", "call_1"); tc.HasOutput() {
			t.Fatalf("call_1 output = %q persisted despite a failed write", tc.Output())
		}
		recovered, rerr := RecoverReplyStream(t.Context(), inner, "room-jfail", enum.InterruptCauseDied)
		if rerr != nil || !recovered {
			t.Fatalf("recovery = %v, %v", recovered, rerr)
		}
		got := callOutput(t, inner, "room-jfail", "call_1")
		want := "one \ninterrupted — nusashell died before this tool finished"
		if got.Output() != want || !got.Failed() {
			t.Fatalf("recovered call_1 = %q failed=%v, want %q", got.Output(), got.Failed(), want)
		}
		if tc := callOutput(t, inner, "room-jfail", "call_2"); tc.HasOutput() {
			t.Fatalf("call_2 output = %q — it never ran", tc.Output())
		}

	})
}

// A result the history refused is not a result: the terminal event never claims
// the call settled.
func TestToolResultNeedsItsStoredOutput(t *testing.T) {
	dir := t.TempDir()
	inner := repoconversation.NewConversationRepository(dir)
	repo := &brokenStreamRepo{Conversation: inner, outputErr: apperror.New(500, "disk full", nil)}
	tool := newPreviewTool(t, "exec", nil, "done", false)
	bundle := EnvironmentBundle{Tools: map[string]dservice.Tool{"exec": tool}}
	d := Deps{
		Credentials: testCredentials{}, Heads: NewRoomHeads(), SummaryTool: mustSummaryTool(t), Convs: repo,
		Config: config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := pendingCallRoom(t, d, bundle, "room-settle-fail", mustOriginCall(t, "call_1"))

	var sawResult bool
	onEvent := func(ev event.TurnEvent) {
		sawResult = sawResult || ev.Kind() == enum.TurnEventToolResult
	}
	_, err := d.finishPending(t.Context(), "room-settle-fail", conv, bundle, entity.Model{}, conv.Last(), onEvent, valueobject.TurnOrigin{}, false)
	if apperror.As(err).StatusCode() != 500 {
		t.Fatalf("finishPending = %v, want the storage 500", err)
	}
	if sawResult {
		t.Fatal("the result was published without being stored")
	}
	if tc := callOutput(t, inner, "room-settle-fail", "call_1"); tc.HasOutput() {
		t.Fatalf("call output = %q stored despite the failed write", tc.Output())
	}
}

// Each recorder is bound to its own call id, so the output of one call never
// lands on another.
func TestToolPreviewsOfSeveralCallsStayApart(t *testing.T) {
	dir := t.TempDir()
	tool := newPreviewTool(t, "exec", []string{"a1 ", "a2"}, "done", false)
	bundle := EnvironmentBundle{Tools: map[string]dservice.Tool{"exec": tool}}
	d, _ := previewDeps(t, dir, map[string]dservice.Tool{"exec": tool})
	conv := pendingCallRoom(t, d, bundle, "room-par",
		mustOriginCall(t, "call_1"), mustOriginCall(t, "call_2"))
	_, err := d.finishPending(t.Context(), "room-par", conv, bundle, entity.Model{}, conv.Last(), func(event.TurnEvent) {}, valueobject.TurnOrigin{}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"call_1", "call_2"} {
		tc := callOutput(t, d.Convs, "room-par", id)
		if tc.Output() != "done" {
			t.Fatalf("call %s output = %q", id, tc.Output())
		}
	}
	noOpenStream(t, dir, "room-par")
}
