package job

import (
	"context"
	"encoding/json"
	"errors"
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

// streamSvc emits its scripted events through the turn's capture path —
// honoring a storage-failure cancel between them — then either fails or
// appends its assistant reply, the shape a provider adapter produces.
type streamSvc struct {
	events     []event.TurnEvent
	err        error
	appendText string
	call       *entity.ToolCall
	finish     enum.FinishReason
	calls      int32
	// pause keeps the stream open this long after its events.
	pause time.Duration
}

func (s *streamSvc) Send(ctx context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, emit event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	atomic.AddInt32(&s.calls, 1)
	for _, ev := range s.events {
		emit(ev)
	}
	if s.pause > 0 {
		select {
		case <-ctx.Done():
		case <-time.After(s.pause):
		}
	}
	// A failed write cancels the attempt's ctx mid-stream; honor it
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
		Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool: mustSummaryTool(t),
		Convs:       repoconversation.NewConversationRepository(dir),
		Config:      config.ConversationConfig{MaxTurnStep: 4},
	}, dir
}

// seenSoon reads the history once the flush time has passed, while the turn is
// still streaming, and answers what it holds then.
func seenSoon(t *testing.T, dir, convID string) (seen func() (drepo.ReplyStreamHead, []drepo.ReplyStreamPiece)) {
	t.Helper()
	var head drepo.ReplyStreamHead
	var pieces []drepo.ReplyStreamPiece
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(streamFlushAfter + streamFlushAfter/2)
		head, pieces = openStream(t, dir, convID)
	}()
	return func() (drepo.ReplyStreamHead, []drepo.ReplyStreamPiece) {
		<-done
		return head, pieces
	}
}

// What the client was shown is in the history streamFlushAfter later, mid-
// stream: that is all a killed process can lose. The reply then adopts the
// stream's id and closes it.
func TestStreamedReplyReachesTheHistoryWhileItStreams(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, dir := streamDeps(t)
		conv := seedRoom(t, d.Convs, "room", "hi")
		svc := &streamSvc{
			events: []event.TurnEvent{
				event.NewDeltaEvent("Hello "),
				event.NewReasoningEvent("thinking"),
				event.NewDeltaEvent("world"),
			},
			pause:      2 * streamFlushAfter,
			appendText: "Hello world",
			finish:     enum.FinishReasonStop,
		}
		var shown time.Time
		onEvent := func(e event.TurnEvent) {
			if e.Kind() == enum.TurnEventDelta && shown.IsZero() {
				shown = time.Now()
			}
		}
		began := time.Now()
		seen := seenSoon(t, dir, "room")
		if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{}); err != nil {
			t.Fatal(err)
		}
		if !shown.Equal(began) {
			t.Fatalf("the first text was shown %v late", shown.Sub(began))
		}
		head, pieces := seen()
		if len(pieces) != 3 || pieces[0].Part.Text != "Hello " || pieces[1].Part.Kind != entity.MessagePartReasoning || pieces[2].Part.Text != "world" {
			t.Fatalf("mid-stream history = %+v", pieces)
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
		if m.ID() != head.MessageID {
			t.Fatalf("reply id = %q, stream reserved %q", m.ID(), head.MessageID)
		}
		if m.Content() != "Hello world" || m.FinishReason() != enum.FinishReasonStop {
			t.Fatalf("reply = %q/%q", m.Content(), m.FinishReason())
		}
		if _, pieces := openStream(t, dir, "room"); len(pieces) != 0 {
			t.Fatalf("the reply left its stream open: %+v", pieces)
		}
	})
}

// Reasoning-only output is durable too: a provider failure and a graceful
// cancel both keep the partial — never discarded for lacking answer text —
// and recovery has nothing to duplicate.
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
			t.Fatalf("calls = %d — reasoning-only output blocks retry", svc.calls)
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
			t.Fatalf("recovery after the reply = %v,%v", recovered, rerr)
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

// A failed stream write suppresses everything after it, and the storage error
// ends the turn before persistence, tool execution, or the next step. What was
// already written stays for recovery.
func TestStreamWriteErrorEndsTheTurn(t *testing.T) {
	t.Run("first write fails", func(t *testing.T) {
		dir := t.TempDir()
		inner := repoconversation.NewConversationRepository(dir)
		repo := &brokenStreamRepo{Conversation: inner, beginErr: errors.New("disk full")}
		d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), SummaryTool: mustSummaryTool(t), Convs: repo, Config: config.ConversationConfig{MaxTurnStep: 4}}
		conv := seedRoom(t, repo, "room", "hi")

		var sawDelta bool
		svc := &streamSvc{
			events:     []event.TurnEvent{event.NewInputSteerEvent(valueobject.UserInput{Text: "steer", InputID: "in_1"}), event.NewDeltaEvent("two")},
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
			t.Fatal("failed write must surface")
		}
		if apperror.As(err).StatusCode() != 500 {
			t.Fatalf("error = %v, want the storage 500", err)
		}
		if sawDelta {
			t.Fatal("unpublished delta reached the client")
		}
		if svc.calls != 1 {
			t.Fatalf("calls = %d, failed write must not retry", svc.calls)
		}
		loaded, lerr := inner.Load(t.Context(), "room")
		if lerr != nil {
			t.Fatal(lerr)
		}
		if got := assistantLines(loaded.Messages()); len(got) != 0 {
			t.Fatalf("stored assistants = %d — uncommitted suffix must not persist", len(got))
		}
	})

	t.Run("a later write fails", func(t *testing.T) {
		dir := t.TempDir()
		inner := repoconversation.NewConversationRepository(dir)
		repo := &brokenStreamRepo{Conversation: inner, appendErr: errors.New("disk full")}
		d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(), SummaryTool: mustSummaryTool(t), Convs: repo, Config: config.ConversationConfig{MaxTurnStep: 4}}
		conv := seedRoom(t, repo, "room", "hi")

		var saw []string
		svc := &streamSvc{
			events: []event.TurnEvent{
				event.NewDeltaEvent("chunk one "),
				event.NewInputSteerEvent(valueobject.UserInput{Text: "steer", InputID: "in_1"}), // written
				event.NewInputSteerEvent(valueobject.UserInput{Text: "again", InputID: "in_2"}), // refused
				event.NewDeltaEvent("chunk two"),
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
			t.Fatal("failed write must surface")
		}
		if len(saw) != 1 || saw[0] != "chunk one " {
			t.Fatalf("published deltas = %v", saw)
		}
		// What was written survives: recovery makes a reply of it.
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

	t.Run("no tool execution after a failed write", func(t *testing.T) {
		dir := t.TempDir()
		inner := repoconversation.NewConversationRepository(dir)
		repo := &brokenStreamRepo{Conversation: inner, appendErr: errors.New("disk full")}
		tool := newExecCounter(t)
		d := Deps{
			Credentials: testCredentials{}, Heads: NewRoomHeads(), SummaryTool: mustSummaryTool(t), Convs: repo,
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
				event.NewInputSteerEvent(valueobject.UserInput{Text: "steer", InputID: "in_1"}),
				event.NewInputSteerEvent(valueobject.UserInput{Text: "again", InputID: "in_2"}),
			},
			call:   &call,
			finish: enum.FinishReasonToolCalls,
		}
		err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{})
		if err == nil {
			t.Fatal("failed write must surface")
		}
		if got := tool.calls.Load(); got != 0 {
			t.Fatalf("tool executed %d times after failed write", got)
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

// execCounter records executions — the assertion that a failed write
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
