package job

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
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
	started   chan struct{}
	startOnce sync.Once
	calls     int32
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
	atomic.AddInt32(&tool.calls, 1)
	tool.startOnce.Do(func() { close(tool.started) })
	for _, c := range tool.chunks {
		emit(c)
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
	for i := len(loaded.Messages()) - 1; i >= 0; i-- {
		for _, tc := range loaded.Messages()[i].ToolCalls() {
			if tc.ID() == callID {
				return tc
			}
		}
	}
	t.Fatalf("call %s not found in %s", callID, convID)
	return entity.ToolCall{}
}

func journalEmpty(t *testing.T, dir, convID string) {
	t.Helper()
	if _, n := streamJournalHead(t, dir, convID); n != 0 {
		t.Fatalf("journal pieces = %d, want cleared", n)
	}
}

// Every preview chunk is journaled — synced — before it may publish: a
// fresh repository read inside the output callback already shows the
// tool-mode pieces while the stored call is still pending. The terminal
// result publishes only after the canonical patch landed and the journal
// cleared.
func TestToolPreviewJournalVisibleAndFinalOrdering(t *testing.T) {
	dir := t.TempDir()
	tool := newPreviewTool(t, "exec", []string{"chunk one ", "chunk two"}, "chunk one chunk two done", false)
	d, bundle := previewDeps(t, dir, map[string]dservice.Tool{"exec": tool})
	conv := pendingCallRoom(t, d, bundle, "room-prev", mustOriginCall(t, "call_1"))
	ownerID := conv.Last().ID()

	var published []string
	var sawResult bool
	repo := repoconversation.NewConversationRepository(dir)
	onEvent := func(ev event.TurnEvent) {
		switch ev.Kind() {
		case enum.TurnEventToolOutput:
			published = append(published, ev.Delta())
			head, pieces, err := repo.ReadReplyStream(t.Context(), "room-prev")
			if err != nil {
				t.Error(err)
				return
			}
			if head.ToolCallID != "call_1" || head.MessageID != ownerID {
				t.Errorf("head = %+v, want tool preview on %s/call_1", head, ownerID)
			}
			if len(pieces) != len(published) {
				t.Errorf("pieces = %d, want %d published chunks", len(pieces), len(published))
				return
			}
			for i, p := range pieces {
				if p.CallID != "call_1" || p.Output != published[i] || p.Result != nil {
					t.Errorf("piece %d = %+v, want output chunk %q", i, p, published[i])
				}
			}
			// History still pending: the preview is evidence, not result.
			if tc := callOutput(t, d.Convs, "room-prev", "call_1"); tc.HasOutput() {
				t.Error("stored call gained output before the result settled")
			}
		case enum.TurnEventToolResult:
			sawResult = true
			// Canonical patch already landed and the journal cleared.
			tc := callOutput(t, d.Convs, "room-prev", "call_1")
			if !tc.HasOutput() || tc.Output() != "chunk one chunk two done" {
				t.Errorf("stored output at result event = %q", tc.Output())
			}
			journalEmpty(t, dir, "room-prev")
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
	// over the streamed head crosses as one late chunk, journaled too.
	if len(published) != 3 || published[2] != " done" {
		t.Fatalf("published chunks = %v", published)
	}
	tc := callOutput(t, d.Convs, "room-prev", "call_1")
	if tc.Output() != "chunk one chunk two done" || tc.Failed() {
		t.Fatalf("stored call = %q failed=%v", tc.Output(), tc.Failed())
	}
	journalEmpty(t, dir, "room-prev")
}

// Boot recovery patches the journaled preview onto the call's existing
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
			first := drepo.ReplyStreamPiece{CallID: "call_1", Output: "partial "}
			if err := convs.BeginReplyStream(t.Context(), "room-tool", head, first); err != nil {
				t.Fatal(err)
			}
			if err := convs.AppendReplyStream(t.Context(), "room-tool", drepo.ReplyStreamPiece{CallID: "call_1", Output: "view"}); err != nil {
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
			journalEmpty(t, dir, "room-tool")

			// A second sweep is a no-op: no journal, no duplicate patch.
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
// result — the journal is debris the sweep clears without appending the
// preview a second time.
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
	if err := convs.BeginReplyStream(t.Context(), "room-done", head, drepo.ReplyStreamPiece{CallID: "call_1", Output: "preview "}); err != nil {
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
	journalEmpty(t, dir, "room-done")
}

// A head naming the wrong owner — or a call no active message owns — is
// corruption: recovery fails and the journal stays for the next boot.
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
		if err := convs.BeginReplyStream(t.Context(), "room-wrong", head, drepo.ReplyStreamPiece{CallID: "call_1", Output: "x"}); err != nil {
			t.Fatal(err)
		}
		if _, err := RecoverReplyStream(t.Context(), convs, "room-wrong", enum.InterruptCauseDied); err == nil {
			t.Fatal("recovery on a foreign owner must fail")
		}
		if _, n := streamJournalHead(t, dir, "room-wrong"); n == 0 {
			t.Fatal("journal cleared despite refused recovery")
		}
	})

	t.Run("missing target", func(t *testing.T) {
		dir := t.TempDir()
		convs := repoconversation.NewConversationRepository(dir)
		seed(t, convs, "room-ghost")
		head := drepo.ReplyStreamHead{MessageID: "m_ghostowner", Author: valueobject.Author{}, CreatedAt: time.Now(), ToolCallID: "call_ghost"}
		// validID on MessageID: mint a real-looking id via a message.
		m, _ := entity.NewMessage(enum.RoleAssistant, "x")
		head.MessageID = m.ID()
		if err := convs.BeginReplyStream(t.Context(), "room-ghost", head, drepo.ReplyStreamPiece{CallID: "call_ghost", Output: "x"}); err != nil {
			t.Fatal(err)
		}
		if _, err := RecoverReplyStream(t.Context(), convs, "room-ghost", enum.InterruptCauseDied); err == nil {
			t.Fatal("recovery with no owning message must fail")
		}
		if _, n := streamJournalHead(t, dir, "room-ghost"); n == 0 {
			t.Fatal("journal cleared despite refused recovery")
		}
	})
}

// A normal cancel inside the executor — no final result — still owes the
// journaled preview its evidence: the canonical call is patched from the
// journal before the cancel stamping runs, so persistInterrupted never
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
	journalEmpty(t, dir, "room-cancel")
}

// A journal write failure mid-preview suppresses the failed chunk and
// everything after it, ends the call on the storage error before any
// canonical settle or the next pending call, and leaves the durable
// prefix for boot recovery.
func TestToolPreviewJournalFailureSuppresses(t *testing.T) {
	dir := t.TempDir()
	inner := repoconversation.NewConversationRepository(dir)
	repo := &brokenStreamRepo{Conversation: inner, appendErr: errors.New("disk full")}
	tool := newPreviewTool(t, "exec", []string{"one ", "two ", "three"}, "all done", false)
	bundle := EnvironmentBundle{Tools: map[string]dservice.Tool{"exec": tool}}
	d := Deps{
		Credentials: testCredentials{}, SummaryTool: mustSummaryTool(t), Convs: repo,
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
		t.Fatal("journal failure must surface")
	}
	if apperror.As(err).StatusCode() != 500 {
		t.Fatalf("error = %v, want the storage 500", err)
	}
	if len(published) != 1 || published[0] != "one " {
		t.Fatalf("published = %v — only the durable first chunk may publish", published)
	}
	if sawResult {
		t.Fatal("terminal result published despite journal failure")
	}
	if got := atomic.LoadInt32(&tool.calls); got != 1 {
		t.Fatalf("executor ran %d times — the second pending call must never execute", got)
	}
	// Nothing settled canonical; the durable prefix recovers at boot.
	if tc := callOutput(t, inner, "room-jfail", "call_1"); tc.HasOutput() {
		t.Fatalf("call_1 output = %q persisted despite journal failure", tc.Output())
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
}

// A one-shot result crosses as one settled preview chunk after Execute
// returns. When even that final journal write fails, the canonical patch
// is still refused: the owner never watched the result, so history must
// not settle it ahead of the terminal publication path.
func TestToolPreviewSettledChunkJournalFailureBlocksCanonical(t *testing.T) {
	dir := t.TempDir()
	inner := repoconversation.NewConversationRepository(dir)
	repo := &brokenStreamRepo{Conversation: inner, beginErr: errors.New("disk full")}
	tool := newPreviewTool(t, "exec", nil, "done", false)
	bundle := EnvironmentBundle{Tools: map[string]dservice.Tool{"exec": tool}}
	d := Deps{
		Credentials: testCredentials{}, SummaryTool: mustSummaryTool(t), Convs: repo,
		Config: config.ConversationConfig{MaxTurnStep: 4},
	}
	conv := pendingCallRoom(t, d, bundle, "room-settle-jfail", mustOriginCall(t, "call_1"))

	var sawOutput, sawResult bool
	onEvent := func(ev event.TurnEvent) {
		switch ev.Kind() {
		case enum.TurnEventToolOutput:
			sawOutput = true
		case enum.TurnEventToolResult:
			sawResult = true
		}
	}
	_, err := d.finishPending(t.Context(), "room-settle-jfail", conv, bundle, entity.Model{}, conv.Last(), onEvent, valueobject.TurnOrigin{}, false)
	if apperror.As(err).StatusCode() != 500 {
		t.Fatalf("finishPending = %v, want the storage 500", err)
	}
	if sawOutput || sawResult {
		t.Fatalf("output=%v result=%v — no failed chunk may publish", sawOutput, sawResult)
	}
	if tc := callOutput(t, inner, "room-settle-jfail", "call_1"); tc.HasOutput() {
		t.Fatalf("call output = %q canonical despite journal failure", tc.Output())
	}
}

// Preview chunks from parallel calls journal independently — each
// recorder is bound to its own call id, so interleaved emits cannot
// cross wires.
func TestToolPreviewParallelCallsSeparateJournals(t *testing.T) {
	dir := t.TempDir()
	tool := newPreviewTool(t, "exec", []string{"a1 ", "a2"}, "done", false)
	bundle := EnvironmentBundle{Tools: map[string]dservice.Tool{"exec": tool}}
	d, _ := previewDeps(t, dir, map[string]dservice.Tool{"exec": tool})
	conv := pendingCallRoom(t, d, bundle, "room-par",
		mustOriginCall(t, "call_1"), mustOriginCall(t, "call_2"))
	// The loop settles calls sequentially; each journal lived and died
	// with its own call id.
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
	journalEmpty(t, dir, "room-par")
}
