package job

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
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
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// askSvc asks one ask_owner question on the first provider call, then
// answers final text — the shape a model taking the question produces.
type askSvc struct {
	calls int
	input string
}

func (s *askSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	s.calls++
	m, err := entity.NewMessage(enum.RoleAssistant, "asking the owner")
	if err != nil {
		return tr, err
	}
	if s.calls == 1 {
		call, err := entity.NewToolCall("call_1", dservice.ToolAskOwner, s.input, enum.TooltypeOrigin)
		if err != nil {
			return tr, err
		}
		if err := m.AddToolCall(call); err != nil {
			return tr, err
		}
		m.SetFinishReason(enum.FinishReasonToolCalls)
	}
	tr.Message = &m
	return tr, nil
}

const validAskInput = `{"question":"Pick a lane","answerType":"single_select","options":[{"id":"a","label":"A"},{"id":"b","label":"B"}],"blocking":true}`

func askDeps(t *testing.T, timeout time.Duration) (Deps, drepo.Conversation, *Elicitations) {
	t.Helper()
	repo := repoconversation.NewConversationRepository(t.TempDir())
	broker := NewElicitations(timeout)
	return Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool:  mustSummaryTool(t),
		Convs:        repo,
		Config:       config.ConversationConfig{MaxTurnStep: 8},
		Elicitations: broker,
	}, repo, broker
}

// appendPartGateRepo blocks the first canonical resolution-card patch
// until the test releases it. The block is the deterministic ordering
// probe: if a resolved event reaches subscribers while the patch is
// still inside AppendMessagePart, publication did not wait for durable
// persistence.
type appendPartGateRepo struct {
	drepo.Conversation
	entered chan struct{}
	release <-chan struct{}
	once    sync.Once
}

func (r *appendPartGateRepo) AppendMessagePart(ctx context.Context, convID, msgID string, part entity.MessagePart) error {
	r.once.Do(func() { close(r.entered) })
	<-r.release
	return r.Conversation.AppendMessagePart(ctx, convID, msgID, part)
}

// appendPartFailRepo refuses the canonical resolution-card patch before
// anything is written, so the publication failure path is observable.
type appendPartFailRepo struct {
	drepo.Conversation
	err error
}

func (r *appendPartFailRepo) AppendMessagePart(context.Context, string, string, entity.MessagePart) error {
	return r.err
}

func findCall(t *testing.T, msgs []entity.Message, id string) entity.ToolCall {
	t.Helper()
	for _, m := range msgs {
		for _, c := range m.ToolCalls() {
			if c.ID() == id {
				return c
			}
		}
	}
	t.Fatalf("tool call %s not found", id)
	return entity.ToolCall{}
}

func waitPendingAsk(t *testing.T, b *Elicitations, convID string) valueobject.Elicitation {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if p := b.Pending(convID); len(p) > 0 {
			return p[0]
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("no pending elicitation")
	return valueobject.Elicitation{}
}

func askResult(t *testing.T, call entity.ToolCall) askResolution {
	t.Helper()
	var out askResolution
	if err := json.Unmarshal([]byte(call.Output()), &out); err != nil {
		t.Fatalf("tool output is not the result object: %q (%v)", call.Output(), err)
	}
	return out
}

// The blocking path end to end: the question parks on the broker, the
// owner's accept resolves it, the model reads one compact JSON outcome,
// and both elicitation wire events crossed.
func TestAskOwnerAcceptedSingleSelect(t *testing.T) {
	d, repo, broker := askDeps(t, time.Minute)
	conv := seedRoom(t, repo, "room", "hi")
	svc := &askSvc{input: validAskInput}
	var kinds []string
	onEvent := func(ev event.TurnEvent) {
		switch ev.Kind() {
		case enum.TurnEventElicitation:
			kinds = append(kinds, "elicitation")
		case enum.TurnEventElicitationResolved:
			kinds = append(kinds, "resolved")
		}
	}
	done := make(chan error, 1)
	go func() {
		done <- d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{})
	}()
	pending := waitPendingAsk(t, broker, "room")
	if err := broker.Answer("room", pending.ID(), valueobject.ElicitationAnswer{
		Action: "accept", Content: json.RawMessage(`{"selected":["a"]}`),
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if svc.calls != 2 {
		t.Fatalf("provider calls = %d, want the ask step plus the answer step", svc.calls)
	}
	if len(kinds) != 2 || kinds[0] != "elicitation" || kinds[1] != "resolved" {
		t.Fatalf("elicitation events = %v, want [elicitation resolved]", kinds)
	}
	call := findCall(t, conv.Messages(), "call_1")
	out := askResult(t, call)
	if out.QuestionID != pending.ID() || out.Outcome != "answered" || out.Action != "accept" || out.ResolvedBy != "owner" {
		t.Fatalf("result = %+v", out)
	}
	if string(out.Answer) != `{"selected":["a"]}` {
		t.Fatalf("answer = %s, want the canonical selection", out.Answer)
	}
	if call.Failed() {
		t.Fatal("an answered question is not a failed call")
	}
}

// Nobody answering inside the broker's deadline resolves the question
// itself: the model reads expired and the turn continues.
func TestAskOwnerExpiry(t *testing.T) {
	d, repo, _ := askDeps(t, 50*time.Millisecond)
	conv := seedRoom(t, repo, "room", "hi")
	svc := &askSvc{input: validAskInput}
	onEvent := func(event.TurnEvent) {}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if svc.calls != 2 {
		t.Fatalf("provider calls = %d, want the turn to continue past the expiry", svc.calls)
	}
	out := askResult(t, findCall(t, conv.Messages(), "call_1"))
	if out.Outcome != "expired" || out.Action != "cancel" || out.ResolvedBy != "expired" || len(out.Answer) != 0 {
		t.Fatalf("expired result = %+v", out)
	}
}

// The seam deadline must never wrap an ask: shrunk below the broker's
// timeout it would fire first and record a tool timeout — instead the
// broker's own expiry is what the model reads.
func TestAskOwnerDeadlineExemption(t *testing.T) {
	shrinkDeadline(t, 50*time.Millisecond)
	d, repo, _ := askDeps(t, 300*time.Millisecond)
	conv := seedRoom(t, repo, "room", "hi")
	svc := &askSvc{input: validAskInput}
	onEvent := func(event.TurnEvent) {}
	start := time.Now()
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 200*time.Millisecond {
		t.Fatalf("the call ended after %v — the tool deadline fired instead of the broker's", elapsed)
	}
	call := findCall(t, conv.Messages(), "call_1")
	if strings.Contains(call.Output(), dservice.ToolCallTimeoutText) {
		t.Fatalf("tool deadline text in ask result: %q", call.Output())
	}
	if out := askResult(t, call); out.Outcome != "expired" {
		t.Fatalf("result = %+v, want the broker's expiry", out)
	}
}

// An automation turn has nobody to ask: the call resolves unattended
// immediately — no pending request, no elicitation events — and the
// turn continues.
func TestAskOwnerAutomationUnattended(t *testing.T) {
	d, repo, broker := askDeps(t, time.Minute)
	conv := seedRoom(t, repo, "room", "hi")
	svc := &askSvc{input: validAskInput}
	var kinds []string
	onEvent := func(ev event.TurnEvent) {
		switch ev.Kind() {
		case enum.TurnEventElicitation, enum.TurnEventElicitationResolved:
			kinds = append(kinds, ev.Kind().String())
		}
	}
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, origin); err != nil {
		t.Fatal(err)
	}
	if len(kinds) != 0 {
		t.Fatalf("unattended ask emitted %v", kinds)
	}
	if p := broker.Pending("room"); len(p) != 0 {
		t.Fatalf("unattended ask left %d pending", len(p))
	}
	out := askResult(t, findCall(t, conv.Messages(), "call_1"))
	if out.Outcome != "unattended" || out.Action != "cancel" || out.ResolvedBy != "unattended" {
		t.Fatalf("unattended result = %+v", out)
	}
}

// Input the domain refuses — bad JSON, unknown fields, a wrong answer
// type, options where none belong — is a failed tool result the model
// can correct, never a failed turn.
func TestAskOwnerInvalidInput(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"not json", `not json`},
		{"trailing data", `{"question":"q","answerType":"free_text"} {}`},
		{"unknown field", `{"question":"q","answerType":"free_text","extra":1}`},
		{"missing answerType", `{"question":"q"}`},
		{"bad answerType", `{"question":"q","answerType":"bogus"}`},
		{"empty question", `{"question":"","answerType":"free_text"}`},
		{"free text with options", `{"question":"q","answerType":"free_text","options":[{"id":"a","label":"A"},{"id":"b","label":"B"}]}`},
		{"one option", `{"question":"q","answerType":"single_select","options":[{"id":"a","label":"A"}]}`},
		{"option missing label", `{"question":"q","answerType":"single_select","options":[{"id":"a"},{"id":"b","label":"B"}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, repo, _ := askDeps(t, time.Minute)
			conv := seedRoom(t, repo, "room", "hi")
			svc := &askSvc{input: tc.input}
			onEvent := func(event.TurnEvent) {}
			if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{}); err != nil {
				t.Fatal(err)
			}
			call := findCall(t, conv.Messages(), "call_1")
			if !call.Failed() {
				t.Fatal("invalid input must mark the call failed")
			}
			if !strings.HasPrefix(call.Output(), "error: invalid ask_owner input:") {
				t.Fatalf("output = %q, want the invalid-input prefix", call.Output())
			}
		})
	}
}

// askFlowSvc scripts provider calls for non-blocking ask tests: respond[i]
// builds call i's assistant message (nil → a plain final answer) and
// gates[i] holds call i open until the test closes it. Every call
// snapshots the messages it was handed, so tests assert exactly what the
// model would read at that step.
type askFlowSvc struct {
	mu      sync.Mutex
	calls   int
	respond []func(conv *aggregate.Conversation)
	gates   map[int]chan struct{}
	// entered signals that call n's request is in flight: the turn's
	// boundaries before it already ran. A test that needs "the last
	// boundary has passed" waits here instead of racing the scheduler.
	entered   map[int]chan struct{}
	snapshots [][]entity.Message
}

func (s *askFlowSvc) Send(ctx context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	s.mu.Lock()
	n := s.calls
	s.calls++
	s.snapshots = append(s.snapshots, append([]entity.Message(nil), conv.Messages()...))
	s.mu.Unlock()
	if ch, ok := s.entered[n]; ok {
		close(ch)
	}
	if g, ok := s.gates[n]; ok {
		select {
		case <-g:
		case <-ctx.Done():
			return tr, ctx.Err()
		}
	}
	if n < len(s.respond) && s.respond[n] != nil {
		s.respond[n](conv)
		return tr, nil
	}
	m, err := entity.NewMessage(enum.RoleAssistant, "done")
	if err != nil {
		return tr, err
	}
	tr.Message = &m
	return tr, nil
}

// snapshot returns the messages call i's provider request carried.
func (s *askFlowSvc) snapshot(i int) []entity.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshots[i]
}

// calls reports how many provider calls ran.
func (s *askFlowSvc) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func mustCall(t *testing.T, id, name, input string) entity.ToolCall {
	t.Helper()
	call, err := entity.NewToolCall(id, name, input, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	return call
}

func assistantWith(t *testing.T, text string, calls ...entity.ToolCall) entity.Message {
	t.Helper()
	m, err := entity.NewMessage(enum.RoleAssistant, text)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range calls {
		if err := m.AddToolCall(c); err != nil {
			t.Fatal(err)
		}
	}
	if len(calls) > 0 {
		m.SetFinishReason(enum.FinishReasonToolCalls)
	}
	return m
}

// pingTool is an ordinary registered tool the scripted provider can call
// to buy the turn another step — the boundary a resolution injects at.
type pingTool struct{ schema valueobject.ToolSchema }

func (t pingTool) Schema() valueobject.ToolSchema { return t.schema }
func (t pingTool) Execute(context.Context, entity.ToolCall, dservice.ToolEmitter) (dservice.ToolResult, error) {
	return dservice.ToolResult{Text: "pong"}, nil
}

func pingDriver(t *testing.T) EnvironmentBundle {
	t.Helper()
	schema, err := valueobject.NewToolSchema("ping", "Ping.", json.RawMessage(`{"type":"object","additionalProperties":false}`), true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	return EnvironmentBundle{Tools: map[string]dservice.Tool{"ping": pingTool{schema: schema}}}
}

func waitEvent(t *testing.T, events <-chan string, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case got := <-events:
			if got == want {
				return
			}
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatalf("event %q never arrived", want)
}

// harnessLines returns the contents of every harness user message in msgs,
// in order — the injected resolution lines a provider call would read.
func harnessLines(msgs []entity.Message) []string {
	var out []string
	for _, m := range msgs {
		if m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeHarness {
			out = append(out, m.Content())
		}
	}
	return out
}

const nonBlockAskInput = `{"question":"Pick a lane","answerType":"single_select","options":[{"id":"a","label":"A"},{"id":"b","label":"B"}],"blocking":false}`

// A non-blocking ask parks on the broker and answers pending at once:
// the question id comes back, the call is not failed, the elicitation
// card went out, and no resolution exists yet.
func TestAskOwnerNonBlockingPending(t *testing.T) {
	d, repo, broker := askDeps(t, time.Minute)
	conv := seedRoom(t, repo, "room", "hi")
	release := make(chan struct{})
	svc := &askFlowSvc{
		respond: []func(*aggregate.Conversation){
			func(conv *aggregate.Conversation) {
				conv.Append(assistantWith(t, "asking", mustCall(t, "call_1", dservice.ToolAskOwner, nonBlockAskInput)))
			},
		},
		// Hold the turn open: an unanswered non-blocking question dies
		// with its turn, so the pending window only exists mid-turn.
		gates: map[int]chan struct{}{1: release},
	}
	events := make(chan string, 64)
	onEvent := func(ev event.TurnEvent) { events <- ev.Kind().String() }
	done := make(chan error, 1)
	go func() {
		done <- d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{})
	}()
	pending := waitPendingAsk(t, broker, "room")
	waitEvent(t, events, "elicitation")
	// The pending result and other turn traffic may flow, but no
	// resolution exists until somebody answers.
	deadline := time.Now().Add(50 * time.Millisecond)
	for time.Now().Before(deadline) {
		select {
		case got := <-events:
			if got == "elicitation_resolved" {
				t.Fatal("resolved event fired before any answer")
			}
		case <-time.After(5 * time.Millisecond):
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// The question dies with the turn, and its card is saved a moment later.
	waitEvent(t, events, "elicitation_resolved")
	call := findCall(t, conv.Messages(), "call_1")
	out := askResult(t, call)
	if out.QuestionID != pending.ID() || out.Outcome != "pending" || out.Action != "" || out.ResolvedBy != "" || len(out.Answer) != 0 {
		t.Fatalf("pending result = %+v raw=%q", out, call.Output())
	}
	if call.Failed() {
		t.Fatal("a parked question is not a failed call")
	}
}

// The headline flow: the owner answers while the turn still runs, the
// resolution injects as a harness line at the next boundary — ahead of
// ordinary steers — the next provider call reads it, and both the card
// and the line survive a reload.
func TestAskOwnerNonBlockingInjectsAtBoundary(t *testing.T) {
	d, repo, broker := askDeps(t, time.Minute)
	conv := seedRoom(t, repo, "room", "hi")
	release := make(chan struct{})
	svc := &askFlowSvc{
		respond: []func(*aggregate.Conversation){
			func(conv *aggregate.Conversation) {
				conv.Append(assistantWith(t, "asking", mustCall(t, "call_1", dservice.ToolAskOwner, nonBlockAskInput)))
			},
			func(conv *aggregate.Conversation) {
				conv.Append(assistantWith(t, "working", mustCall(t, "call_2", "ping", `{}`)))
			},
		},
		gates: map[int]chan struct{}{1: release},
	}
	steers := NewSteeringInput()
	events := make(chan string, 64)
	onEvent := func(ev event.TurnEvent) { events <- ev.Kind().String() }
	done := make(chan error, 1)
	go func() {
		done <- d.runTurn(t.Context(), "room", conv, pingDriver(t), nil, entity.Model{}, svc, onEvent, steers, valueobject.TurnOrigin{})
	}()
	pending := waitPendingAsk(t, broker, "room")
	if err := broker.Answer("room", pending.ID(), valueobject.ElicitationAnswer{
		Action: "accept", Content: json.RawMessage(`{"selected":["a"]}`),
	}); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, "elicitation_resolved")
	// The steer folds at the same boundary — after the resolution — so
	// the snapshot proves the injection ran first.
	steers.Submit(valueobject.UserInput{Text: "owner interjection"})
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if svc.callCount() != 3 {
		t.Fatalf("provider calls = %d, want ask + gated work + answer", svc.callCount())
	}
	msgs := svc.snapshot(2)
	lines := harnessLines(msgs)
	if len(lines) != 1 {
		t.Fatalf("harness lines at call 3 = %v", lines)
	}
	var line ownerResolutionLine
	if err := json.Unmarshal([]byte(lines[0]), &line); err != nil {
		t.Fatalf("injected line is not JSON: %q", lines[0])
	}
	if line.Type != "owner_question_resolution" || line.QuestionID != pending.ID() ||
		line.Outcome != "answered" || line.Action != "accept" || line.ResolvedBy != "owner" ||
		string(line.Answer) != `{"selected":["a"]}` {
		t.Fatalf("injected line = %+v raw=%q", line, lines[0])
	}
	// Ordering: the harness line sits ahead of the folded steer in the
	// history the third call read.
	harnessIdx, steerIdx := -1, -1
	for i, m := range msgs {
		if m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeHarness {
			harnessIdx = i
		}
		if m.Role() == enum.RoleUser && m.Content() == "owner interjection" {
			steerIdx = i
		}
	}
	if harnessIdx < 0 || steerIdx < 0 || harnessIdx > steerIdx {
		t.Fatalf("harness idx %d, steer idx %d — resolution must inject before steers", harnessIdx, steerIdx)
	}
	// Persisted: reload shows the harness line and the question's card.
	loaded, err := repo.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	foundHarness, foundCard := false, false
	for _, m := range loaded.Messages() {
		if m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeHarness && m.Content() == lines[0] {
			foundHarness = true
		}
		for _, p := range m.Parts() {
			if p.Kind == entity.MessagePartElicitation && p.ToolCallID == "call_1" {
				foundCard = true
			}
		}
	}
	if !foundHarness || !foundCard {
		t.Fatalf("reload lost the injection (harness=%v) or the card (card=%v)", foundHarness, foundCard)
	}
}

// Two questions answered in reverse order inject in settle order, not
// question order — the inbox is FIFO by resolution.
func TestAskOwnerNonBlockingResolutionsInjectInSettleOrder(t *testing.T) {
	d, repo, broker := askDeps(t, time.Minute)
	conv := seedRoom(t, repo, "room", "hi")
	release := make(chan struct{})
	freeText := `{"question":"Q","answerType":"free_text","blocking":false}`
	svc := &askFlowSvc{
		respond: []func(*aggregate.Conversation){
			func(conv *aggregate.Conversation) {
				conv.Append(assistantWith(t, "asking two",
					mustCall(t, "call_1", dservice.ToolAskOwner, freeText),
					mustCall(t, "call_2", dservice.ToolAskOwner, `{"question":"Q2","answerType":"free_text","blocking":false}`)))
			},
			func(conv *aggregate.Conversation) {
				conv.Append(assistantWith(t, "working", mustCall(t, "call_3", "ping", `{}`)))
			},
		},
		gates: map[int]chan struct{}{1: release},
	}
	events := make(chan string, 64)
	onEvent := func(ev event.TurnEvent) {
		if ev.Kind() == enum.TurnEventElicitationResolved {
			events <- "resolved"
		}
	}
	done := make(chan error, 1)
	go func() {
		done <- d.runTurn(t.Context(), "room", conv, pingDriver(t), nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{})
	}()
	deadline := time.Now().Add(5 * time.Second)
	for len(broker.Pending("room")) < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	pending := broker.Pending("room")
	if len(pending) != 2 {
		t.Fatalf("pending = %d, want 2", len(pending))
	}
	// Answer the second-registered question first — serialized on its
	// resolved event so settle order is the answer order, not a mutex
	// race between two woken waiters.
	if err := broker.Answer("room", pending[1].ID(), valueobject.ElicitationAnswer{
		Action: "accept", Content: json.RawMessage(`{"custom":"yes"}`),
	}); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, "resolved")
	if err := broker.Answer("room", pending[0].ID(), valueobject.ElicitationAnswer{
		Action: "accept", Content: json.RawMessage(`{"custom":"yes"}`),
	}); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, "resolved")
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	lines := harnessLines(svc.snapshot(2))
	if len(lines) != 2 {
		t.Fatalf("harness lines = %v", lines)
	}
	var first, second ownerResolutionLine
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatal(err)
	}
	// pending[] is ID-sorted; we answered index 1 first, so its
	// resolution must lead the injection.
	if first.QuestionID != pending[1].ID() || second.QuestionID != pending[0].ID() {
		t.Fatalf("injection order = %s,%s want settle order %s,%s", first.QuestionID, second.QuestionID, pending[1].ID(), pending[0].ID())
	}
}

// A question nobody answers dies with its turn: withdrawn as unanswered,
// recorded on the asking message, never injected — and a late Answer
// hears 404.
func TestAskOwnerNonBlockingTurnEndWithdraws(t *testing.T) {
	d, repo, broker := askDeps(t, time.Minute)
	conv := seedRoom(t, repo, "room", "hi")
	svc := &askFlowSvc{respond: []func(*aggregate.Conversation){
		func(conv *aggregate.Conversation) {
			conv.Append(assistantWith(t, "asking", mustCall(t, "call_1", dservice.ToolAskOwner, nonBlockAskInput)))
		},
	}}
	events := make(chan string, 64)
	onEvent := func(ev event.TurnEvent) { events <- ev.Kind().String() }
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if p := broker.Pending("room"); len(p) != 0 {
		t.Fatalf("withdrawn question still pending: %v", p)
	}
	waitEvent(t, events, "elicitation_resolved")
	if lines := harnessLines(conv.Messages()); len(lines) != 0 {
		t.Fatalf("withdrawn question injected %v", lines)
	}
	loaded, err := repo.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	for _, m := range loaded.Messages() {
		for _, p := range m.Parts() {
			if p.Kind == entity.MessagePartElicitation {
				if err := json.Unmarshal([]byte(p.Text), &rec); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if rec == nil {
		t.Fatal("no elicitation part persisted for the withdrawn question")
	}
	if rec["action"] != "cancel" || rec["resolvedBy"] != "unanswered" || rec["mode"] != "question" {
		t.Fatalf("withdrawn record = %v", rec)
	}
	if err := broker.Answer("room", rec["id"].(string), valueobject.ElicitationAnswer{Action: "accept", Content: json.RawMessage(`{"selected":["a"]}`)}); err == nil {
		t.Fatal("a late answer to a withdrawn question must fail")
	}
}

// An answer that lands after the turn's last boundary but before its end
// is not lost: endTurn spares answered questions, so the resolution sits
// in the inbox and the next turn injects it before its first provider
// call.
func TestAskOwnerNonBlockingLateResolutionRidesNextTurn(t *testing.T) {
	d, repo, broker := askDeps(t, time.Minute)
	conv := seedRoom(t, repo, "room", "hi")
	release := make(chan struct{})
	finalCall := make(chan struct{})
	svc1 := &askFlowSvc{
		respond: []func(*aggregate.Conversation){
			func(conv *aggregate.Conversation) {
				conv.Append(assistantWith(t, "asking", mustCall(t, "call_1", dservice.ToolAskOwner, nonBlockAskInput)))
			},
		},
		gates:   map[int]chan struct{}{1: release},
		entered: map[int]chan struct{}{1: finalCall},
	}
	events := make(chan string, 64)
	onEvent := func(ev event.TurnEvent) { events <- ev.Kind().String() }
	done := make(chan error, 1)
	go func() {
		done <- d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc1, onEvent, nil, valueobject.TurnOrigin{})
	}()
	pending := waitPendingAsk(t, broker, "room")
	// Answer only once the gated final call is in flight: its boundary has
	// already passed, whatever the scheduler does with the answer, so the
	// "late" state under test is established rather than hoped for.
	select {
	case <-finalCall:
	case <-time.After(5 * time.Second):
		t.Fatal("the final provider call never started")
	}
	if err := broker.Answer("room", pending.ID(), valueobject.ElicitationAnswer{
		Action: "accept", Content: json.RawMessage(`{"selected":["b"]}`),
	}); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, "elicitation_resolved")
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if lines := harnessLines(conv.Messages()); len(lines) != 0 {
		t.Fatalf("turn 1 injected %v — the answer arrived too late for its boundary", lines)
	}
	// Turn 2: the inbox drains before the first provider call.
	svc2 := &askFlowSvc{}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc2, onEvent, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	lines := harnessLines(svc2.snapshot(0))
	if len(lines) != 1 {
		t.Fatalf("turn 2 harness lines = %v", lines)
	}
	var line ownerResolutionLine
	if err := json.Unmarshal([]byte(lines[0]), &line); err != nil {
		t.Fatal(err)
	}
	if line.QuestionID != pending.ID() || line.Outcome != "answered" || string(line.Answer) != `{"selected":["b"]}` {
		t.Fatalf("carried resolution = %+v raw=%q", line, lines[0])
	}
}

// Automation has nobody to ask even when the call says non-blocking:
// immediate unattended, no pending entry, no events.
func TestAskOwnerNonBlockingAutomationUnattended(t *testing.T) {
	d, repo, broker := askDeps(t, time.Minute)
	conv := seedRoom(t, repo, "room", "hi")
	svc := &askSvc{input: `{"question":"q","answerType":"free_text","blocking":false}`}
	var kinds []string
	onEvent := func(ev event.TurnEvent) {
		switch ev.Kind() {
		case enum.TurnEventElicitation, enum.TurnEventElicitationResolved:
			kinds = append(kinds, ev.Kind().String())
		}
	}
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation}
	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, origin); err != nil {
		t.Fatal(err)
	}
	if len(kinds) != 0 {
		t.Fatalf("unattended ask emitted %v", kinds)
	}
	if p := broker.Pending("room"); len(p) != 0 {
		t.Fatalf("unattended ask left %d pending", len(p))
	}
	out := askResult(t, findCall(t, conv.Messages(), "call_1"))
	if out.Outcome != "unattended" || out.Action != "cancel" || out.ResolvedBy != "unattended" {
		t.Fatalf("unattended result = %+v", out)
	}
}

// A declined non-blocking question injects its decline the same way an
// accept injects its answer — outcome declined, no answer payload.
func TestAskOwnerNonBlockingDeclinedInjects(t *testing.T) {
	d, repo, broker := askDeps(t, time.Minute)
	conv := seedRoom(t, repo, "room", "hi")
	release := make(chan struct{})
	svc := &askFlowSvc{
		respond: []func(*aggregate.Conversation){
			func(conv *aggregate.Conversation) {
				conv.Append(assistantWith(t, "asking", mustCall(t, "call_1", dservice.ToolAskOwner, nonBlockAskInput)))
			},
			func(conv *aggregate.Conversation) {
				conv.Append(assistantWith(t, "working", mustCall(t, "call_2", "ping", `{}`)))
			},
		},
		gates: map[int]chan struct{}{1: release},
	}
	events := make(chan string, 64)
	onEvent := func(ev event.TurnEvent) {
		if ev.Kind() == enum.TurnEventElicitationResolved {
			events <- "resolved"
		}
	}
	done := make(chan error, 1)
	go func() {
		done <- d.runTurn(t.Context(), "room", conv, pingDriver(t), nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{})
	}()
	pending := waitPendingAsk(t, broker, "room")
	if err := broker.Answer("room", pending.ID(), valueobject.ElicitationAnswer{Action: "decline"}); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, "resolved")
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	lines := harnessLines(svc.snapshot(2))
	if len(lines) != 1 {
		t.Fatalf("harness lines = %v", lines)
	}
	var line ownerResolutionLine
	if err := json.Unmarshal([]byte(lines[0]), &line); err != nil {
		t.Fatal(err)
	}
	if line.Outcome != "declined" || line.Action != "decline" || line.ResolvedBy != "owner" || len(line.Answer) != 0 {
		t.Fatalf("declined line = %+v raw=%q", line, lines[0])
	}
	loaded, err := repo.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range loaded.Messages() {
		for _, p := range m.Parts() {
			if p.Kind == entity.MessagePartElicitation {
				var rec struct {
					Action     string `json:"action"`
					ResolvedBy string `json:"resolvedBy"`
				}
				if err := json.Unmarshal([]byte(p.Text), &rec); err != nil {
					t.Fatal(err)
				}
				if rec.Action != "decline" || rec.ResolvedBy != "owner" {
					t.Fatalf("persisted decline = %+v", rec)
				}
				return
			}
		}
	}
	t.Fatal("no elicitation part persisted for the declined question")
}

// The broker's own deadline expires a non-blocking question the same way
// it expires a blocking one — the resolution lands in the inbox as
// expired, recorded and evented, ready for the next boundary.
func TestOfferExpiresIntoInbox(t *testing.T) {
	broker := NewElicitations(30 * time.Millisecond)
	events := make(chan string, 8)
	emit := func(ev event.TurnEvent) { events <- ev.Kind().String() }
	var recorded []elicitationResolution
	req, err := valueobject.NewQuestionElicitation("eli_x", "q?", enum.AnswerTypeFreeText, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	broker.offer(t.Context(), "room", req, emit, func(res elicitationResolution) error {
		recorded = append(recorded, res)
		return nil
	})
	<-events // the initial elicitation event
	waitEvent(t, events, "elicitation_resolved")
	deadline := time.Now().Add(2 * time.Second)
	for len(recorded) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(recorded) != 1 {
		t.Fatalf("recorded = %d resolutions", len(recorded))
	}
	res := recorded[0]
	if res.wire != "expired" || res.answer.Action != "cancel" || res.answer.ResolvedBy != "expired" {
		t.Fatalf("expired resolution = %+v", res)
	}
	got := broker.takeResolved("room")
	if len(got) != 1 || got[0].req.ID() != req.ID() {
		t.Fatalf("inbox = %+v", got)
	}
	if again := broker.takeResolved("room"); len(again) != 0 {
		t.Fatalf("takeResolved did not drain: %+v", again)
	}
}

// Every valid resolution — here an accepted answer — lands on the asking
// message as an elicitation part: the question's contract plus the
// canonical accepted content, surviving a reload.
func TestAskOwnerPersistsElicitationPart(t *testing.T) {
	d, repo, broker := askDeps(t, time.Minute)
	conv := seedRoom(t, repo, "room", "hi")
	svc := &askSvc{input: `{"question":"Pick","answerType":"single_select","options":[{"id":"a","label":"A"},{"id":"b","label":"B"}],"allowCustom":true,"blocking":true}`}
	onEvent := func(event.TurnEvent) {}
	done := make(chan error, 1)
	go func() {
		done <- d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{})
	}()
	pending := waitPendingAsk(t, broker, "room")
	if err := broker.Answer("room", pending.ID(), valueobject.ElicitationAnswer{
		Action: "accept", Content: json.RawMessage(`{"selected":["a"]}`),
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	loaded, err := repo.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	var part *entity.MessagePart
	for _, m := range loaded.Messages() {
		for _, c := range m.ToolCalls() {
			if c.ID() != "call_1" {
				continue
			}
			parts := m.Parts()
			for j := range parts {
				if parts[j].Kind == entity.MessagePartElicitation {
					part = &parts[j]
				}
			}
		}
	}
	if part == nil {
		t.Fatal("no elicitation part persisted on the asking message")
	}
	var rec struct {
		ID          string          `json:"id"`
		Mode        string          `json:"mode"`
		Message     string          `json:"message"`
		Action      string          `json:"action"`
		ResolvedBy  string          `json:"resolvedBy"`
		Content     json.RawMessage `json:"content"`
		AnswerType  string          `json:"answerType"`
		AllowCustom bool            `json:"allowCustom"`
		Blocking    bool            `json:"blocking"`
		Options     []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		} `json:"options"`
	}
	if err := json.Unmarshal([]byte(part.Text), &rec); err != nil {
		t.Fatalf("elicitation part is not the record JSON: %q", part.Text)
	}
	if rec.ID != pending.ID() || rec.Mode != "question" || rec.Message != "Pick" ||
		rec.Action != "accept" || rec.ResolvedBy != "owner" || string(rec.Content) != `{"selected":["a"]}` {
		t.Fatalf("persisted record = %+v", rec)
	}
	if rec.AnswerType != "single_select" || !rec.AllowCustom || !rec.Blocking || len(rec.Options) != 2 {
		t.Fatalf("question contract = %+v", rec)
	}
}

// A blocking resolution publishes only after its canonical card patch has
// left AppendMessagePart. Blocking that patch inside the repository is the
// deterministic proof: while it is blocked no resolved event may exist, and
// once it is released the event arrives with the part already durable.
func TestAskOwnerResolutionPersistsBeforePublish(t *testing.T) {
	d, baseRepo, broker := askDeps(t, time.Minute)
	entered := make(chan struct{})
	release := make(chan struct{})
	repo := &appendPartGateRepo{Conversation: baseRepo, entered: entered, release: release}
	d.Convs = repo
	conv := seedRoom(t, baseRepo, "room", "hi")
	svc := &askSvc{input: validAskInput}
	resolved := make(chan struct{})
	var resolvedOnce sync.Once
	onEvent := func(ev event.TurnEvent) {
		if ev.Kind() == enum.TurnEventElicitationResolved {
			resolvedOnce.Do(func() { close(resolved) })
		}
	}
	done := make(chan error, 1)
	go func() {
		done <- d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{})
	}()
	pending := waitPendingAsk(t, broker, "room")
	if err := broker.Answer("room", pending.ID(), valueobject.ElicitationAnswer{
		Action: "accept", Content: json.RawMessage(`{"selected":["a"]}`),
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("resolution never reached AppendMessagePart")
	}
	select {
	case <-resolved:
		t.Fatal("resolution published while the canonical part patch was still blocked")
	default:
	}
	close(release)
	select {
	case <-resolved:
	case <-time.After(5 * time.Second):
		t.Fatal("resolution never published after the canonical part patch")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	loaded, err := baseRepo.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range loaded.Messages() {
		for _, part := range m.Parts() {
			if part.Kind == entity.MessagePartElicitation {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("resolved event published without a durable elicitation part")
	}
}

// When the canonical resolution-card patch fails, the resolution event is
// withheld and the turn fails on the storage error. The broker may know the
// answer, but no subscriber is told that transcript data landed when it did
// not.
func TestAskOwnerResolutionStorageFailureSuppressesEvent(t *testing.T) {
	d, baseRepo, broker := askDeps(t, time.Minute)
	storeErr := errors.New("resolution store full")
	repo := &appendPartFailRepo{Conversation: baseRepo, err: storeErr}
	d.Convs = repo
	conv := seedRoom(t, baseRepo, "room", "hi")
	svc := &askSvc{input: validAskInput}
	resolved := make(chan struct{})
	var resolvedOnce sync.Once
	onEvent := func(ev event.TurnEvent) {
		if ev.Kind() == enum.TurnEventElicitationResolved {
			resolvedOnce.Do(func() { close(resolved) })
		}
	}
	done := make(chan error, 1)
	go func() {
		done <- d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{})
	}()
	pending := waitPendingAsk(t, broker, "room")
	if err := broker.Answer("room", pending.ID(), valueobject.ElicitationAnswer{
		Action: "accept", Content: json.RawMessage(`{"selected":["a"]}`),
	}); err != nil {
		t.Fatal(err)
	}
	err := <-done
	if !errors.Is(err, storeErr) {
		t.Fatalf("turn error = %v, want the resolution storage failure", err)
	}
	select {
	case <-resolved:
		t.Fatal("resolution event published although its canonical part never persisted")
	default:
	}
}

// ask_owner rides the same exemption the fusion wait does: the ceiling
// asks Unbounded, and the name is on the list.
func TestUnboundedAskOwner(t *testing.T) {
	if !dservice.Unbounded(dservice.ToolAskOwner) {
		t.Fatal("ask_owner must be exempt from the tool-call deadline")
	}
}

// partRecorder wraps the conversation repo and records every successful
// AppendMessagePart — the durable-before-publish witness — with an
// optional injected failure and a signal for the first attempt.
type partRecorder struct {
	drepo.Conversation
	mu     sync.Mutex
	parts  []entity.MessagePart
	msgIDs []string
	fail   error
	called chan struct{}
}

func (r *partRecorder) AppendMessagePart(ctx context.Context, convID, msgID string, part entity.MessagePart) error {
	select {
	case r.called <- struct{}{}:
	default:
	}
	if r.fail != nil {
		return r.fail
	}
	if err := r.Conversation.AppendMessagePart(ctx, convID, msgID, part); err != nil {
		return err
	}
	r.mu.Lock()
	r.parts = append(r.parts, part)
	r.msgIDs = append(r.msgIDs, msgID)
	r.mu.Unlock()
	return nil
}

func (r *partRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.parts)
}

// The blocking path's ordering contract: the broker's resolved event may
// publish only after askCard built the canonical part, AppendMessagePart
// persisted it, and the in-memory asking message reflects it — all
// observed from inside the event itself.
func TestAskOwnerBlockingResolutionDurableBeforePublish(t *testing.T) {
	inner := repoconversation.NewConversationRepository(t.TempDir())
	repo := &partRecorder{Conversation: inner, called: make(chan struct{}, 1)}
	broker := NewElicitations(time.Minute)
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool:  mustSummaryTool(t),
		Convs:        repo,
		Config:       config.ConversationConfig{MaxTurnStep: 8},
		Elicitations: broker,
	}
	conv := seedRoom(t, repo, "room", "hi")
	svc := &askSvc{input: validAskInput}
	var resolvedAtPersist int
	var resolvedInMemory bool
	onEvent := func(ev event.TurnEvent) {
		if ev.Kind() != enum.TurnEventElicitationResolved {
			return
		}
		resolvedAtPersist = repo.count()
		for _, p := range conv.Last().Parts() {
			if p.Kind == entity.MessagePartElicitation {
				resolvedInMemory = true
			}
		}
	}
	done := make(chan error, 1)
	go func() {
		done <- d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{})
	}()
	pending := waitPendingAsk(t, broker, "room")
	if err := broker.Answer("room", pending.ID(), valueobject.ElicitationAnswer{
		Action: "accept", Content: json.RawMessage(`{"selected":["a"]}`),
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if resolvedAtPersist != 1 {
		t.Fatalf("resolved event observed %d persisted parts, want the card already landed", resolvedAtPersist)
	}
	if !resolvedInMemory {
		t.Fatal("resolved event published before the in-memory message reflected the part")
	}
	// And the stored history carries exactly one elicitation part on the
	// asking message — no double persistence after ask returned.
	loaded, err := inner.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	cards := 0
	for _, m := range loaded.Messages() {
		for _, p := range m.Parts() {
			if p.Kind == entity.MessagePartElicitation {
				cards++
			}
		}
	}
	if cards != 1 {
		t.Fatalf("persisted elicitation parts = %d, want exactly 1", cards)
	}
}

// A persistence failure on the blocking path suppresses the resolution's
// publication and fails the turn honestly — nothing publishes transcript
// data the store never kept.
func TestAskOwnerBlockingPersistenceFailureWithholdsResolved(t *testing.T) {
	inner := repoconversation.NewConversationRepository(t.TempDir())
	repo := &partRecorder{Conversation: inner, fail: errors.New("disk full"), called: make(chan struct{}, 1)}
	broker := NewElicitations(time.Minute)
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool:  mustSummaryTool(t),
		Convs:        repo,
		Config:       config.ConversationConfig{MaxTurnStep: 8},
		Elicitations: broker,
	}
	conv := seedRoom(t, repo, "room", "hi")
	svc := &askSvc{input: validAskInput}
	var kinds []string
	onEvent := func(ev event.TurnEvent) {
		if ev.Kind() == enum.TurnEventElicitation || ev.Kind() == enum.TurnEventElicitationResolved {
			kinds = append(kinds, ev.Kind().String())
		}
	}
	done := make(chan error, 1)
	go func() {
		done <- d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{})
	}()
	pending := waitPendingAsk(t, broker, "room")
	if err := broker.Answer("room", pending.ID(), valueobject.ElicitationAnswer{
		Action: "accept", Content: json.RawMessage(`{"selected":["a"]}`),
	}); err != nil {
		t.Fatal(err)
	}
	<-repo.called
	if err := <-done; err == nil {
		t.Fatal("the storage failure must fail the turn")
	}
	if len(kinds) != 1 || kinds[0] != "elicitation" {
		t.Fatalf("elicitation events = %v, want the request only — resolved suppressed", kinds)
	}
}

// The non-blocking offer path holds the same rule: the record callback's
// failure withholds elicitation_resolved while the inbox injection —
// already committed under the broker lock — still reaches the next
// boundary unchanged.
func TestAskOwnerNonBlockingPersistenceFailureWithholdsResolved(t *testing.T) {
	inner := repoconversation.NewConversationRepository(t.TempDir())
	repo := &partRecorder{Conversation: inner, fail: errors.New("disk full"), called: make(chan struct{}, 1)}
	broker := NewElicitations(time.Minute)
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool:  mustSummaryTool(t),
		Convs:        repo,
		Config:       config.ConversationConfig{MaxTurnStep: 8},
		Elicitations: broker,
	}
	conv := seedRoom(t, repo, "room", "hi")
	release := make(chan struct{})
	svc := &askFlowSvc{
		respond: []func(*aggregate.Conversation){
			func(conv *aggregate.Conversation) {
				conv.Append(assistantWith(t, "asking", mustCall(t, "call_1", dservice.ToolAskOwner, nonBlockAskInput)))
			},
			func(conv *aggregate.Conversation) {
				conv.Append(assistantWith(t, "working", mustCall(t, "call_2", "ping", `{}`)))
			},
		},
		gates: map[int]chan struct{}{1: release},
	}
	kinds := make(chan string, 64)
	onEvent := func(ev event.TurnEvent) {
		if ev.Kind() == enum.TurnEventElicitation || ev.Kind() == enum.TurnEventElicitationResolved {
			kinds <- ev.Kind().String()
		}
	}
	done := make(chan error, 1)
	go func() {
		done <- d.runTurn(t.Context(), "room", conv, pingDriver(t), nil, entity.Model{}, svc, onEvent, NewSteeringInput(), valueobject.TurnOrigin{})
	}()
	pending := waitPendingAsk(t, broker, "room")
	if err := broker.Answer("room", pending.ID(), valueobject.ElicitationAnswer{
		Action: "accept", Content: json.RawMessage(`{"selected":["a"]}`),
	}); err != nil {
		t.Fatal(err)
	}
	// The record attempt ran and failed; the resolved event must never
	// have published.
	<-repo.called
	deadline := time.Now().Add(100 * time.Millisecond)
	for time.Now().Before(deadline) {
		select {
		case got := <-kinds:
			if got == "elicitation_resolved" {
				t.Fatal("resolved event published despite the persistence failure")
			}
		case <-time.After(5 * time.Millisecond):
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// Injection semantics are unchanged: the resolution still reached the
	// next provider call as the harness line.
	lines := harnessLines(svc.snapshot(2))
	if len(lines) != 1 {
		t.Fatalf("harness lines = %v, want the injected resolution", lines)
	}
	var line ownerResolutionLine
	if err := json.Unmarshal([]byte(lines[0]), &line); err != nil {
		t.Fatalf("injected line is not JSON: %q", lines[0])
	}
	if line.QuestionID != pending.ID() || line.Outcome != "answered" {
		t.Fatalf("injected line = %+v", line)
	}
}
