package wsconversation

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// The fact a job publishes by turn id is the fact finish posts: both seal
// paths — a turn the hub admitted and one a room job opened — carry the same
// value to the finished hooks.
func TestPublishedFactReachesFinish(t *testing.T) {
	h := NewHub(t.Context(), nil)
	t.Cleanup(h.Shutdown)
	got := make(chan valueobject.TurnFact, 4)
	h.OnFinishedInOrder(func(_, _ string, _ valueobject.TurnOrigin, _ bool, _ error, fact valueobject.TurnFact) {
		got <- fact
	})
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}

	// A job-opened turn publishes its fact before it seals.
	_, seal, turnID := h.Open("c_fact", "send", origin)
	if seal == nil {
		t.Fatal("the hub refused a turn")
	}
	want := valueobject.TurnFact{Resolution: enum.TurnFactResolved, ProviderID: "p", ModelID: "m", Title: "Room"}
	if !h.PublishTurnFact(turnID, want) {
		t.Fatal("the hub refused a live turn's fact")
	}
	seal(true, nil)
	if fact := <-got; fact != want {
		t.Fatalf("finish carried %+v, want %+v", fact, want)
	}

	// A turn that never publishes keeps the admission default: the one
	// deliberate silence, factsLost false.
	_, seal, _ = h.Open("c_quiet", "send", origin)
	seal(true, nil)
	if fact := <-got; fact.Resolution != enum.TurnFactNoneBeforeLoad || fact.FactsLost {
		t.Fatalf("unpublished turn's fact = %+v; want none-before-load, not lost", fact)
	}
}

// A publish that finds its turn already sealed marks the held fact lost and
// answers false — the job logs and counts the miss, and the value the turn
// holds still stands: the listener never receives nothing.
func TestPublishAfterSealMarksFactsLost(t *testing.T) {
	h := NewHub(t.Context(), nil)
	t.Cleanup(h.Shutdown)
	_, seal, turnID := h.Open("c_late", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb})
	if seal == nil {
		t.Fatal("the hub refused a turn")
	}
	seal(true, nil)
	if h.PublishTurnFact(turnID, valueobject.TurnFact{Resolution: enum.TurnFactResolved, ProviderID: "p"}) {
		t.Fatal("a publish to a sealed turn reported success")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	tt := h.turns[turnID]
	if tt == nil {
		t.Fatal("the sealed turn was evicted before the late publish")
	}
	if !tt.fact.FactsLost {
		t.Fatalf("sealed fact = %+v; want factsLost", tt.fact)
	}
	if tt.fact.Resolution != enum.TurnFactNoneBeforeLoad {
		t.Fatalf("sealed fact resolution = %q; the held value must stand", tt.fact.Resolution)
	}
}

// A publish naming no turn at all is the same miss with nothing to mark.
func TestPublishToMissingTurnMisses(t *testing.T) {
	h := NewHub(t.Context(), nil)
	t.Cleanup(h.Shutdown)
	if h.PublishTurnFact("t_nobody", valueobject.TurnFact{Resolution: enum.TurnFactResolved}) {
		t.Fatal("a publish to no turn reported success")
	}
}

// The ordered hook's watchdog is a timer, not a post-hoc log: armed before
// the listener runs, it warns once — with the listener's identity, the room
// and kind, and the elapsed — while a slow call is still running, and a
// fast call never warns.
func TestOrderedFinishHookWarnsWhileTheListenerRuns(t *testing.T) {
	h := NewHub(t.Context(), nil)
	t.Cleanup(h.Shutdown)
	h.finishWarnAfter = 20 * time.Millisecond
	type warn struct {
		listener, convID, kind string
		elapsed                time.Duration
	}
	warned := make(chan warn, 2)
	h.onSlowFinish = func(listener, convID, kind string, elapsed time.Duration) {
		warned <- warn{listener, convID, kind, elapsed}
	}
	block := make(chan struct{})
	h.OnFinishedInOrder(func(convID, kind string, _ valueobject.TurnOrigin, _ bool, _ error, _ valueobject.TurnFact) {
		<-block
	})
	settle := func() {
		t.Helper()
		if !h.finished[0].settle(context.Background()) {
			t.Fatal("the ordered hook did not settle")
		}
	}
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}

	_, seal, _ := h.Open("c_slow", "send", origin)
	seal(true, nil)
	select {
	case w := <-warned:
		if w.convID != "c_slow" || w.kind != "send" || w.listener == "" || w.elapsed < 20*time.Millisecond {
			t.Fatalf("warn = %+v; want listener identity, room, kind, elapsed ≥ threshold", w)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a listener held past the threshold never warned")
	}
	close(block)
	settle()
	// The same listener, now fast: settle waits for the call to finish, so
	// any warn it earned already fired — the timer was stopped on return.
	_, seal, _ = h.Open("c_fast", "send", origin)
	seal(true, nil)
	settle()
	select {
	case w := <-warned:
		t.Fatalf("a fast listener warned: %+v", w)
	default:
	}
}

// afterText rides the published fact into the failed terminal — and only a
// real failure carries it: a cancellation keeps the flag off even when the
// fact says the turn had answered.
func TestFailedTerminalCarriesFactAfterText(t *testing.T) {
	h := newHub(t, stubSender{})
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}

	_, seal, turnID := h.Open("c_answered", "send", origin)
	if !h.PublishTurnFact(turnID, valueobject.TurnFact{Resolution: enum.TurnFactResolved, AfterText: true}) {
		t.Fatal("the hub refused the fact")
	}
	seal(true, apperror.New(500, "provider exploded", nil))
	tr := mustTurn(t, h, "c_answered")
	if tr.outcome == nil || tr.outcome.typ != "failed" || !tr.outcome.payload.AfterText {
		t.Fatalf("outcome = %+v; want failed with afterText", tr.outcome)
	}

	_, seal, turnID = h.Open("c_stopped", "send", origin)
	if !h.PublishTurnFact(turnID, valueobject.TurnFact{Resolution: enum.TurnFactResolved, AfterText: true}) {
		t.Fatal("the hub refused the fact")
	}
	seal(true, apperror.New(408, "turn canceled", nil))
	tr = mustTurn(t, h, "c_stopped")
	if tr.outcome == nil || tr.outcome.payload.AfterText {
		t.Fatalf("a canceled turn's outcome = %+v; want no afterText", tr.outcome)
	}
}

// factSend scripts a socket-admitted send whose job publishes fact for the
// live turn — opts.LiveTurn is the id the job's TurnSurface publish targets
// — before answering with result and err, exactly the order a real send
// job publishes-then-returns in.
func factSend(t *testing.T, fact valueobject.TurnFact, result appconversation.SendResult, err error, h **Hub) stubSender {
	t.Helper()
	var liveID string
	return stubSender{
		optsFn: func(o appjob.SendOptions) { liveID = o.LiveTurn },
		fn: func(_ context.Context, convID, _, _, _ string, _ event.TurnEventHandler) (appconversation.SendResult, error) {
			if !(*h).PublishTurnFact(liveID, fact) {
				t.Error("the live turn refused the fact")
			}
			result.ConversationID = convID
			return result, err
		},
	}
}

// payloadBinding reads the terminal frame's binding object exactly as it
// crossed the wire — absent key and null both answer nil.
func payloadBinding(t *testing.T, f frame) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(f.Payload, &body); err != nil {
		t.Fatalf("terminal payload not JSON: %v", err)
	}
	b, _ := body["binding"].(map[string]any)
	return b
}

// The dispatched route rides turn.completed and turn.failed on send turns
// only, built from the job's published fact: resolved and fallback facts
// name what ran, an agent names its reported model, a studio room's media
// model reports the harness route picker and telemetry already use, and
// nothing is invented for intended, model-less, queued, or non-send turns.
func TestTurnTerminalCarriesDispatchedBinding(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fact     valueobject.TurnFact
		result   appconversation.SendResult
		err      error
		wantType string
		wantBind map[string]any
	}{
		{
			name:     "completed provider send",
			fact:     valueobject.TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeHarness, ProviderID: "p1", ModelID: "m1", DispatchedService: enum.ServiceOpenAIAPI},
			result:   appconversation.SendResult{UserMessagePersisted: true},
			wantType: "turn.completed",
			wantBind: map[string]any{"runtime": "harness", "providerId": "p1", "modelId": "m1", "service": "openai_api"},
		},
		{
			name:     "same model on another provider names its own route",
			fact:     valueobject.TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeHarness, ProviderID: "p2", ModelID: "m1", DispatchedService: enum.ServiceChatGPTPlan},
			result:   appconversation.SendResult{UserMessagePersisted: true},
			wantType: "turn.completed",
			wantBind: map[string]any{"runtime": "harness", "providerId": "p2", "modelId": "m1", "service": "chatgpt_plan"},
		},
		{
			name:     "agent with its reported model",
			fact:     valueobject.TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeAgent, AgentID: "claude", ServedModelID: "sonnet-4"},
			result:   appconversation.SendResult{UserMessagePersisted: true},
			wantType: "turn.completed",
			wantBind: map[string]any{"runtime": "agent", "agentId": "claude", "modelId": "sonnet-4", "service": "unknown"},
		},
		{
			name:     "agent binding prefers the served model over the pick",
			fact:     valueobject.TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeAgent, AgentID: "claude", ModelID: "picked", ServedModelID: "served"},
			result:   appconversation.SendResult{UserMessagePersisted: true},
			wantType: "turn.completed",
			wantBind: map[string]any{"runtime": "agent", "agentId": "claude", "modelId": "served", "service": "unknown"},
		},
		{
			name:     "agent with only its pick names the pick",
			fact:     valueobject.TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeAgent, AgentID: "claude", ModelID: "picked"},
			result:   appconversation.SendResult{UserMessagePersisted: true},
			wantType: "turn.completed",
			wantBind: map[string]any{"runtime": "agent", "agentId": "claude", "modelId": "picked", "service": "unknown"},
		},
		{
			name:     "agent that never named a model carries no binding",
			fact:     valueobject.TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeAgent, AgentID: "claude"},
			result:   appconversation.SendResult{UserMessagePersisted: true},
			wantType: "turn.completed",
		},
		{
			name:     "studio media model reports the harness route",
			fact:     valueobject.TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeStudio, ProviderID: "p1", ModelID: "img-1", DispatchedService: enum.ServiceOther},
			result:   appconversation.SendResult{UserMessagePersisted: true},
			wantType: "turn.completed",
			wantBind: map[string]any{"runtime": "harness", "providerId": "p1", "modelId": "img-1", "service": "other"},
		},
		{
			name: "fallback names the route that covered",
			fact: valueobject.TurnFact{Resolution: enum.TurnFactFallback, Runtime: enum.RuntimeHarness,
				ProviderID: "p-intended", ModelID: "m-intended",
				FallbackProviderID: "p-fb", FallbackModelID: "m-fb",
				DispatchedService: enum.ServiceChatGPTPlan},
			result:   appconversation.SendResult{UserMessagePersisted: true},
			wantType: "turn.completed",
			wantBind: map[string]any{"runtime": "harness", "providerId": "p-fb", "modelId": "m-fb", "service": "chatgpt_plan"},
		},
		{
			name:     "post-dispatch failure keeps the route it ran",
			fact:     valueobject.TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeHarness, ProviderID: "p1", ModelID: "m1", DispatchedService: enum.ServiceOpenAIAPI},
			result:   appconversation.SendResult{UserMessagePersisted: true},
			err:      apperror.New(502, "provider exploded", nil),
			wantType: "turn.failed",
			wantBind: map[string]any{"runtime": "harness", "providerId": "p1", "modelId": "m1", "service": "openai_api"},
		},
		{
			name:     "pre-dispatch failure fabricates nothing",
			fact:     valueobject.TurnFact{Resolution: enum.TurnFactIntended, Runtime: enum.RuntimeHarness, ProviderID: "p1", ModelID: "m1"},
			result:   appconversation.SendResult{},
			err:      apperror.New(400, "binding refused", nil),
			wantType: "turn.failed",
		},
		{
			name:     "a completed send with no dispatched fact carries none",
			fact:     valueobject.TurnFact{Resolution: enum.TurnFactNoneBeforeLoad},
			result:   appconversation.SendResult{UserMessagePersisted: true},
			wantType: "turn.completed",
		},
		{
			name:     "a queued acceptance ran nothing",
			fact:     valueobject.TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeHarness, ProviderID: "p1", ModelID: "m1"},
			result:   appconversation.SendResult{Queued: true, InputID: "in_wait"},
			wantType: "turn.queued",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var h *Hub
			h = newHub(t, factSend(t, tc.fact, tc.result, tc.err, &h))
			ws := dial(t, h)
			sendCommand(t, ws, `{"type":"turn.send","requestId":"r","payload":{"content":"hi"}}`)
			for {
				f := readFrame(t, ws)
				if f.Type != tc.wantType {
					if f.Type == "turn.completed" || f.Type == "turn.failed" || f.Type == "turn.queued" {
						t.Fatalf("sealed as %s, want %s", f.Type, tc.wantType)
					}
					continue
				}
				got := payloadBinding(t, f)
				if tc.wantBind == nil {
					if got != nil {
						t.Fatalf("%s carried binding %v, want none", f.Type, got)
					}
					return
				}
				gotJSON, _ := json.Marshal(got)
				wantJSON, _ := json.Marshal(tc.wantBind)
				if string(gotJSON) != string(wantJSON) {
					t.Fatalf("binding = %s, want %s", gotJSON, wantJSON)
				}
				return
			}
		})
	}
}

// nextActivity reads frames until the next conversation.activity and
// returns its decoded payload — the room-level notice a tab that never
// watched the turn still receives.
func nextActivity(t *testing.T, ws *websocket.Conn) activityPayload {
	t.Helper()
	for {
		f := readAnyFrame(t, ws)
		if f.Type != "conversation.activity" {
			continue
		}
		var p activityPayload
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
}

// A send's terminal activity names the durable input it ran and the
// dispatched route — the same binding the terminal frame carries — so
// the tab that queued the message records its recent without watching
// the drained turn. The opened edge names neither: the fact is still
// empty when it broadcasts.
func TestActivityTerminalNamesQueuedInputAndRoute(t *testing.T) {
	var h *Hub
	h = newHub(t, factSend(t, valueobject.TurnFact{
		Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeHarness,
		ProviderID: "p1", ModelID: "m1",
		DispatchedService: enum.ServiceOpenAIAPI, InputID: "in_q1",
	}, appconversation.SendResult{UserMessagePersisted: true}, nil, &h))
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"r","payload":{"content":"hi"}}`)

	if p := nextActivity(t, ws); p.State != "opened" || p.InputID != "" || p.Binding != nil {
		t.Fatalf("opened activity = %+v; want state opened with no inputId/binding", p)
	}
	for {
		p := nextActivity(t, ws)
		if p.State != "completed" {
			continue
		}
		if p.InputID != "in_q1" {
			t.Fatalf("terminal activity inputId = %q, want in_q1", p.InputID)
		}
		if p.Binding == nil || p.Binding.Runtime != "harness" || p.Binding.ProviderID != "p1" ||
			p.Binding.ModelID != "m1" || p.Binding.Service != "openai_api" {
			t.Fatalf("terminal activity binding = %+v, want harness/p1/m1/openai_api", p.Binding)
		}
		return
	}
}

// Only a real dispatch earns the fields: a queued acceptance ran
// nothing, a pre-dispatch failure resolved no route, a fact without an
// input id names no acceptance — and an edit turn never carries them,
// whatever its fact says.
func TestActivityTerminalOmitsInputAndBinding(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fact    valueobject.TurnFact
		result  appconversation.SendResult
		err     error
		wantTyp string
	}{
		{
			name: "queued acceptance",
			fact: valueobject.TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeHarness,
				ProviderID: "p1", ModelID: "m1", DispatchedService: enum.ServiceOpenAIAPI, InputID: "in_q"},
			result:  appconversation.SendResult{Queued: true, InputID: "in_q"},
			wantTyp: "queued",
		},
		{
			name: "pre-dispatch failure",
			fact: valueobject.TurnFact{Resolution: enum.TurnFactIntended, Runtime: enum.RuntimeHarness,
				ProviderID: "p1", ModelID: "m1", InputID: "in_x"},
			result:  appconversation.SendResult{},
			err:     apperror.New(400, "binding refused", nil),
			wantTyp: "failed",
		},
		{
			name: "no input id",
			fact: valueobject.TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeHarness,
				ProviderID: "p1", ModelID: "m1", DispatchedService: enum.ServiceOpenAIAPI},
			result:  appconversation.SendResult{UserMessagePersisted: true},
			wantTyp: "completed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var h *Hub
			h = newHub(t, factSend(t, tc.fact, tc.result, tc.err, &h))
			ws := dial(t, h)
			sendCommand(t, ws, `{"type":"turn.send","requestId":"r","payload":{"content":"hi"}}`)
			for {
				p := nextActivity(t, ws)
				if p.State != tc.wantTyp {
					continue
				}
				if p.InputID != "" || p.Binding != nil {
					t.Fatalf("%s activity = %+v; want no inputId/binding", p.State, p)
				}
				return
			}
		})
	}

	// An edit turn's fact can carry the same fields — the wire contract
	// still scopes them to sends.
	h := NewHub(t.Context(), nil)
	t.Cleanup(h.Shutdown)
	ws := dial(t, h)
	_, seal, turnID := h.Open("c_edit", "edit", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb})
	if !h.PublishTurnFact(turnID, valueobject.TurnFact{
		Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeHarness,
		ProviderID: "p1", ModelID: "m1",
		DispatchedService: enum.ServiceOpenAIAPI, InputID: "in_e1",
	}) {
		t.Fatal("the hub refused the fact")
	}
	seal(true, nil)
	for {
		p := nextActivity(t, ws)
		if p.State != "completed" {
			continue
		}
		if p.InputID != "" || p.Binding != nil {
			t.Fatalf("edit activity = %+v; want no inputId/binding", p)
		}
		return
	}
}

// The binding belongs to send turns: an edit turn whose fact resolved still
// omits it — the wire contract scopes the field to turnSend.
func TestEditTerminalOmitsDispatchedBinding(t *testing.T) {
	h := NewHub(t.Context(), nil)
	t.Cleanup(h.Shutdown)
	_, seal, turnID := h.Open("c_edit", "edit", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb})
	if !h.PublishTurnFact(turnID, valueobject.TurnFact{
		Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeHarness,
		ProviderID: "p1", ModelID: "m1",
	}) {
		t.Fatal("the hub refused the fact")
	}
	seal(true, nil)
	tr := mustTurn(t, h, "c_edit")
	if tr.outcome == nil || tr.outcome.typ != "completed" {
		t.Fatalf("outcome = %+v; want completed", tr.outcome)
	}
	if tr.outcome.payload.Binding != nil {
		t.Fatalf("edit terminal carried binding %+v; want none", tr.outcome.payload.Binding)
	}
}
