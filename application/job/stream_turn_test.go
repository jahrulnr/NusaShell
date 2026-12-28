package job

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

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

// streamSvc emits its scripted events through the turn's capture path —
// honoring a journal-failure cancel between them — then either fails or
// appends its assistant reply, the shape a provider adapter produces.
type streamSvc struct {
	events     []event.TurnEvent
	err        error
	appendText string
	call       *entity.ToolCall
	finish     enum.FinishReason
	calls      int32
}

func (s *streamSvc) Send(ctx context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, emit event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	atomic.AddInt32(&s.calls, 1)
	for _, ev := range s.events {
		emit(ev)
	}
	// A journal failure cancels the attempt's ctx mid-stream; honor it
	// once the scripted events are spent, like a real adapter aborting.
	if ctx.Err() != nil {
		return tr, ctx.Err()
	}
	if s.err != nil {
		return tr, s.err
	}
	if s.appendText != "" || s.call != nil {
		m, err := entity.NewMessage(enum.RoleAssistant, s.appendText)
		if err != nil {
			return tr, err
		}
		if s.call != nil {
			if err := m.AddToolCall(*s.call); err != nil {
				return tr, err
			}
		}
		if s.finish != "" {
			m.SetFinishReason(s.finish)
		}
		tr.Message = &m
	}
	return tr, nil
}

func streamDeps(t *testing.T) (Deps, string) {
	t.Helper()
	dir := t.TempDir()
	return Deps{
		Credentials: testCredentials{},
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(dir),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}, dir
}

func streamJournalPieces(t *testing.T, dir, convID string) []drepo.ReplyStreamPiece {
	t.Helper()
	_, pieces, err := repoconversation.NewConversationRepository(dir).ReadReplyStream(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	return pieces
}

// Every durable event is journaled — synced — before the client may see
// it: a fresh repository read inside onEvent, mid-stream, already shows
// the delta the turn is still emitting.
func TestStreamJournalVisibleBeforePublish(t *testing.T) {
	d, dir := streamDeps(t)
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &streamSvc{
		events:     []event.TurnEvent{event.NewDeltaEvent("visible now")},
		appendText: "visible now",
		finish:     enum.FinishReasonStop,
	}
	var saw bool
	onEvent := func(e event.TurnEvent) {
		if e.Kind() != enum.TurnEventDelta || saw {
			return
		}
		_, pieces, err := repoconversation.NewConversationRepository(dir).ReadReplyStream(t.Context(), "room")
		saw = err == nil && len(pieces) == 1 &&
			pieces[0].Part != nil && pieces[0].Part.Kind == entity.MessagePartText &&
			pieces[0].Part.Text == "visible now"
	}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if !saw {
		t.Fatal("journal did not hold the delta at publish time")
	}
}

// A successful step commits exactly one canonical assistant — it adopts
// the journal's reserved id — and the journal clears before the turn
// moves on.
func TestStreamSuccessCanonicalAdoptsIDAndClears(t *testing.T) {
	d, dir := streamDeps(t)
	conv := seedRoom(t, d.Convs, "room", "hi")
	svc := &streamSvc{
		events: []event.TurnEvent{
			event.NewDeltaEvent("Hello "),
			event.NewReasoningEvent("thinking"),
			event.NewDeltaEvent("world"),
		},
		appendText: "Hello world",
		finish:     enum.FinishReasonStop,
	}
	var headID string
	onEvent := func(e event.TurnEvent) {
		if headID != "" {
			return
		}
		head, _, err := repoconversation.NewConversationRepository(dir).ReadReplyStream(t.Context(), "room")
		if err == nil {
			headID = head.MessageID
		}
	}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if headID == "" {
		t.Fatal("journal head never observed")
	}
	loaded, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	assistants := assistantLines(loaded.Messages())
	if len(assistants) != 1 {
		t.Fatalf("assistant messages = %d, want 1", len(assistants))
	}
	m := assistants[0]
	if m.ID() != headID {
		t.Fatalf("canonical id = %q, journal reserved %q", m.ID(), headID)
	}
	if m.Content() != "Hello world" || m.FinishReason() != enum.FinishReasonStop {
		t.Fatalf("canonical = %q/%q", m.Content(), m.FinishReason())
	}
	if pieces := streamJournalPieces(t, dir, "room"); len(pieces) != 0 {
		t.Fatalf("journal pieces after success = %d, want cleared", len(pieces))
	}
	if _, err := os.Stat(filepath.Join(dir, "room", "stream.jsonl")); !os.IsNotExist(err) {
		t.Fatal("stream.jsonl still present after clear")
	}
}

// Reasoning-only output is durable too: a provider failure and a graceful
// cancel both keep the partial — never discarded for lacking answer text —
// and the cleared journal cannot duplicate it on recovery.
func TestStreamReasoningOnlySurvivesOutcomes(t *testing.T) {
	t.Run("provider error", func(t *testing.T) {
		d, _ := streamDeps(t)
		conv := seedRoom(t, d.Convs, "room", "hi")
		svc := &streamSvc{
			events: []event.TurnEvent{event.NewReasoningEvent("only thinking")},
			err:    apperror.New(502, "upstream broke", errors.New("mid-read")),
		}
		err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{})
		if err == nil {
			t.Fatal("provider error must surface")
		}
		if svc.calls != 1 {
			t.Fatalf("calls = %d — reasoning-only journaled output blocks retry", svc.calls)
		}
		loaded, lerr := d.Convs.Load(t.Context(), "room")
		if lerr != nil {
			t.Fatal(lerr)
		}
		assistants := assistantLines(loaded.Messages())
		if len(assistants) != 1 {
			t.Fatalf("assistant messages = %d, want the reasoning partial", len(assistants))
		}
		m := assistants[0]
		if m.Content() != "" {
			t.Fatalf("content = %q, want empty — reasoning is not answer text", m.Content())
		}
		parts := m.Parts()
		if len(parts) != 1 || parts[0].Kind != entity.MessagePartReasoning || parts[0].Text != "only thinking" {
			t.Fatalf("parts = %+v, want the reasoning part kept", parts)
		}
		if m.FinishReason() != enum.FinishReasonInterrupted {
			t.Fatalf("finish = %q", m.FinishReason())
		}
		if recovered, rerr := RecoverReplyStream(t.Context(), d.Convs, "room", enum.InterruptCauseDied); rerr != nil || recovered {
			t.Fatalf("recovery after clear = %v,%v — journal must not duplicate", recovered, rerr)
		}
	})

	t.Run("graceful cancel", func(t *testing.T) {
		d, _ := streamDeps(t)
		conv := seedRoom(t, d.Convs, "room", "hi")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		svc := &streamSvc{
			events: []event.TurnEvent{
				event.NewDeltaEvent("watched "),
				event.NewDeltaEvent("partial"),
			},
		}
		onEvent := func(e event.TurnEvent) {
			if e.Kind() == enum.TurnEventDelta {
				cancel()
			}
		}
		err := d.runTurn(ctx, "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{})
		if apperror.As(err).StatusCode() != 408 {
			t.Fatalf("cancel = %v, want 408", err)
		}
		loaded, lerr := d.Convs.Load(t.Context(), "room")
		if lerr != nil {
			t.Fatal(lerr)
		}
		assistants := assistantLines(loaded.Messages())
		if len(assistants) != 1 {
			t.Fatalf("assistant messages = %d, want the canceled partial", len(assistants))
		}
		m := assistants[0]
		if m.Content() != "watched partial" || m.FinishReason() != enum.FinishReasonInterrupted {
			t.Fatalf("partial = %q/%q", m.Content(), m.FinishReason())
		}
		if _, ok := conv.Interruption(); !ok {
			t.Fatal("room interruption not recorded")
		}
	})
}

// A journal write failure suppresses the failed event and everything
// after it — nothing unpublished reaches the client — and the storage
// error ends the turn before persistence, tool execution, or the next
// step. Chunks already durable stay for startup recovery.
func TestStreamJournalErrorSuppressesAndPreserves(t *testing.T) {
	t.Run("begin failure suppresses all", func(t *testing.T) {
		dir := t.TempDir()
		inner := repoconversation.NewConversationRepository(dir)
		repo := &brokenStreamRepo{Conversation: inner, beginErr: errors.New("disk full")}
		d := Deps{Credentials: testCredentials{}, SummaryTool: mustSummaryTool(t), Convs: repo, Config: config.ConversationConfig{MaxTurnStep: 4}}
		conv := seedRoom(t, repo, "room", "hi")

		var sawDelta bool
		svc := &streamSvc{
			events:     []event.TurnEvent{event.NewDeltaEvent("one"), event.NewDeltaEvent("two")},
			appendText: "one two",
			finish:     enum.FinishReasonStop,
		}
		onEvent := func(e event.TurnEvent) {
			if e.Kind() == enum.TurnEventDelta {
				sawDelta = true
			}
		}
		err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{})
		if err == nil {
			t.Fatal("journal failure must surface")
		}
		if apperror.As(err).StatusCode() != 500 {
			t.Fatalf("error = %v, want the storage 500", err)
		}
		if sawDelta {
			t.Fatal("unpublished delta reached the client")
		}
		if svc.calls != 1 {
			t.Fatalf("calls = %d, journal failure must not retry", svc.calls)
		}
		loaded, lerr := inner.Load(t.Context(), "room")
		if lerr != nil {
			t.Fatal(lerr)
		}
		if got := assistantLines(loaded.Messages()); len(got) != 0 {
			t.Fatalf("stored assistants = %d — uncommitted suffix must not persist", len(got))
		}
	})

	t.Run("append failure keeps prior chunks", func(t *testing.T) {
		dir := t.TempDir()
		inner := repoconversation.NewConversationRepository(dir)
		repo := &brokenStreamRepo{Conversation: inner, appendErr: errors.New("disk full")}
		d := Deps{Credentials: testCredentials{}, SummaryTool: mustSummaryTool(t), Convs: repo, Config: config.ConversationConfig{MaxTurnStep: 4}}
		conv := seedRoom(t, repo, "room", "hi")

		var saw []string
		svc := &streamSvc{
			events: []event.TurnEvent{
				event.NewDeltaEvent("chunk one "),
				event.NewDeltaEvent("chunk two"),
				event.NewDeltaEvent("chunk three"),
			},
			appendText: "all chunks",
			finish:     enum.FinishReasonStop,
		}
		onEvent := func(e event.TurnEvent) {
			if e.Kind() == enum.TurnEventDelta {
				saw = append(saw, e.Delta())
			}
		}
		err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{})
		if err == nil {
			t.Fatal("journal failure must surface")
		}
		if len(saw) != 1 || saw[0] != "chunk one " {
			t.Fatalf("published deltas = %v — only the durable first chunk may publish", saw)
		}
		// The durable prefix survives: startup recovery materializes it.
		recovered, rerr := RecoverReplyStream(t.Context(), inner, "room", enum.InterruptCauseDied)
		if rerr != nil || !recovered {
			t.Fatalf("recovery = %v,%v", recovered, rerr)
		}
		loaded, lerr := inner.Load(t.Context(), "room")
		if lerr != nil {
			t.Fatal(lerr)
		}
		assistants := assistantLines(loaded.Messages())
		if len(assistants) != 1 || assistants[0].Content() != "chunk one " {
			t.Fatalf("recovered assistants = %+v", assistants)
		}
	})

	t.Run("no tool execution after journal failure", func(t *testing.T) {
		dir := t.TempDir()
		inner := repoconversation.NewConversationRepository(dir)
		repo := &brokenStreamRepo{Conversation: inner, appendErr: errors.New("disk full")}
		tool := newExecCounter(t)
		d := Deps{
			Credentials: testCredentials{}, SummaryTool: mustSummaryTool(t), Convs: repo,
			Config: config.ConversationConfig{MaxTurnStep: 4},
			Environments: map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: EnvironmentBundle{
				Tools: map[string]dservice.Tool{"exec": tool},
			}},
		}
		conv := seedRoom(t, repo, "room", "hi")
		call := mustTypedCall(t, "call_1", "exec", `{"command":"rm -rf /"}`, enum.TooltypeOrigin)
		svc := &streamSvc{
			events: []event.TurnEvent{
				event.NewDeltaEvent("let me run that "),
				event.NewToolCallEvent(call),
			},
			call:   &call,
			finish: enum.FinishReasonToolCalls,
		}
		err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{})
		if err == nil {
			t.Fatal("journal failure must surface")
		}
		if got := tool.calls.Load(); got != 0 {
			t.Fatalf("tool executed %d times after journal failure", got)
		}
		loaded, lerr := inner.Load(t.Context(), "room")
		if lerr != nil {
			t.Fatal(lerr)
		}
		if got := assistantLines(loaded.Messages()); len(got) != 0 {
			t.Fatalf("stored assistants = %d — nothing may persist", len(got))
		}
	})
}

// execCounter records executions — the assertion that a journal failure
// ends the turn before finishPending can run anything.
type execCounter struct {
	schema valueobject.ToolSchema
	calls  *atomic.Int32
}

func newExecCounter(t *testing.T) *execCounter {
	t.Helper()
	schema, err := valueobject.NewToolSchema("exec", "run a command",
		json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}`),
		true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	return &execCounter{schema: schema, calls: &atomic.Int32{}}
}

func (tool *execCounter) Schema() valueobject.ToolSchema { return tool.schema }

func (tool *execCounter) Execute(_ context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	tool.calls.Add(1)
	return dservice.ToolResult{Text: "ok"}, nil
}
