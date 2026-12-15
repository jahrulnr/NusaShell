package wsconversation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gorilla/websocket"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
)

// readUntil reads frames until want arrives — an error or failed
// terminal while waiting means the command was rejected outright.
func readUntil(t *testing.T, ws *websocket.Conn, want string) frame {
	t.Helper()
	for {
		f := readFrame(t, ws)
		switch f.Type {
		case want:
			return f
		case "error", "turn.failed":
			t.Fatalf("waiting for %s: %+v", want, f)
		}
	}
}

// readUntilTurn scopes the wait to one turn. Each turn runs on its own
// goroutine, so a queued turn's frames can legitimately precede the
// running turn's terminal — a type-only wait would consume them.
func readUntilTurn(t *testing.T, ws *websocket.Conn, want, turnID string) frame {
	t.Helper()
	for {
		f := readFrame(t, ws)
		if f.Type == "error" {
			t.Fatalf("waiting for %s on %s: %+v", want, turnID, f)
		}
		if f.Type == "turn.failed" && f.TurnID == turnID {
			t.Fatalf("waiting for %s on %s: %+v", want, turnID, f)
		}
		if f.Type == want && f.TurnID == turnID {
			return f
		}
	}
}

// steerBox gives a scripted sender's hub the worker side of steering: the hub
// forwards and the mailbox takes it. That forward is the only path a steer has
// now, so a test that steers without one is only testing the refusal.
func steerBox(h *Hub) *appjob.SteeringInput {
	box := appjob.NewSteeringInput()
	h.UseJobControl(nil,
		func(_ string, _ string, in valueobject.UserInput) (*appjob.SteeringReceipt, bool) {
			return box.Submit(in), true
		},
		func(_ string, _ string, inputID string) error {
			if box.RecallID(inputID) {
				return nil
			}
			return apperror.New(409, "steering input already consumed", nil)
		})
	return box
}

// appSteer wires the hub to a real app's worker bridge — the serve.go shape,
// so the receipts the journal reports are the ones the fold claims.
func appSteer(h *Hub, app *appconversation.ConversationApp) {
	h.UseJobControl(nil,
		func(convID, turnID string, in valueobject.UserInput) (*appjob.SteeringReceipt, bool) {
			return app.AcceptSteer(context.Background(), convID, turnID, in)
		},
		func(convID, turnID, inputID string) error { return app.RecallInput(convID, turnID, inputID) })
}

// gatedTool blocks in Execute until released — the deterministic window
// in which steering commands act on a live turn. entered closes once.
type gatedTool struct {
	name    string
	entered chan struct{}
	release chan struct{}
}

func newGatedTool(name string) *gatedTool {
	return &gatedTool{name: name, entered: make(chan struct{}), release: make(chan struct{})}
}

func (g *gatedTool) Schema() valueobject.ToolSchema {
	s, _ := valueobject.NewToolSchema(g.name, "blocks until released", nil, true, enum.ToolPermissionAgent)
	return s
}

func (g *gatedTool) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	select {
	case <-g.entered:
	default:
		close(g.entered)
	}
	select {
	case <-g.release:
		return dservice.ToolResult{Text: "tool output"}, nil
	case <-ctx.Done():
		return dservice.ToolResult{}, ctx.Err()
	}
}

// scriptSvc demands the scripted tool by call number, "done" otherwise,
// and records the last two message contents each call saw — where a
// folded steer must sit relative to the context record trailing it.
type scriptSvc struct {
	calls   atomic.Int32
	toolFor map[int32]string
	seen    map[int32]string
	prev    map[int32]string
}

func (s *scriptSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) error {
	n := s.calls.Add(1)
	if s.seen != nil {
		msgs := conv.Messages()
		s.seen[n] = msgs[len(msgs)-1].Content()
		if s.prev != nil && len(msgs) > 1 {
			s.prev[n] = msgs[len(msgs)-2].Content()
		}
	}
	var m entity.Message
	if name, ok := s.toolFor[n]; ok {
		m, _ = entity.NewMessage(enum.RoleAssistant, "need "+name)
		tc, err := entity.NewToolCall(fmt.Sprintf("call_%d", n), name, `{}`, enum.TooltypeOrigin)
		if err != nil {
			return err
		}
		m.AddToolCall(tc)
		m.SetFinishReason(enum.FinishReasonToolCalls)
	} else {
		m, _ = entity.NewMessage(enum.RoleAssistant, "done")
		m.SetFinishReason(enum.FinishReasonStop)
	}
	conv.Append(m)
	return nil
}

// gatedApp wires a real ConversationApp as the hub's Sender — the room
// "room" binds the scripted provider and the gated tools, so steering
// receipts run the real claim/persist lifecycle inside the send job.
func gatedApp(t *testing.T, svc *scriptSvc, tools map[string]*gatedTool) *appconversation.ConversationApp {
	t.Helper()
	prov, _ := aggregate.NewProvider("gw1", "stub", "http://unused", enum.StyleCompletion)
	prov.DisableStream()
	m, _ := entity.NewModel("m1")
	prov.SetModels([]entity.Model{m})
	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	convs := repoconversation.NewConversationRepository(t.TempDir())
	envTools := map[string]dservice.Tool{}
	schemas := []valueobject.ToolSchema{}
	for name, tool := range tools {
		envTools[name] = tool
		schemas = append(schemas, tool.Schema())
	}
	app := appconversation.New(convs, providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			Services: map[enum.Style]dservice.TextModelService{enum.StyleCompletion: svc},
			Tools:    envTools,
		}},
		config.NewConfig(), nil, "", nil, nil, appconversation.WithCredentials(testCredentials{}))
	seed, _ := aggregate.NewConversation("room")
	seed.SetTools(schemas)
	seed.SetProviderID("gw1")
	seed.SetModelID("m1")
	if err := convs.Save(t.Context(), seed); err != nil {
		t.Fatal(err)
	}
	return app
}

// Steer command surface: every malformed or mistargeted shape answers
// a synchronous error, never a turn.
func TestSteerCommandValidation(t *testing.T) {
	b := newBlockedTurn()
	h := newHub(t, stubSender{fn: b.send})
	steerBox(h)
	ws := dial(t, h)

	longID := strings.Repeat("r", maxControlRequestIDBytes+1)
	cases := []struct {
		name string
		cmd  string
		code string
	}{
		{"steer with afterSeq", `{"type":"turn.steer","requestId":"s","conversationId":"room","turnId":"t_1","afterSeq":1,"payload":{"content":"x"}}`, "invalid_argument"},
		{"steer requestId over bound", fmt.Sprintf(`{"type":"turn.steer","requestId":%q,"conversationId":"room","turnId":"t_1","payload":{"content":"x"}}`, longID), "invalid_argument"},
		{"steer missing convId", `{"type":"turn.steer","requestId":"s","turnId":"t_1","payload":{"content":"x"}}`, "invalid_argument"},
		{"steer bad turnId", `{"type":"turn.steer","requestId":"s","conversationId":"room","turnId":"a/b","payload":{"content":"x"}}`, "invalid_argument"},
		{"steer missing payload", `{"type":"turn.steer","requestId":"s","conversationId":"room","turnId":"t_1"}`, "invalid_argument"},
		{"steer blank content", `{"type":"turn.steer","requestId":"s","conversationId":"room","turnId":"t_1","payload":{"content":"  "}}`, "invalid_argument"},
		{"steer unknown turn", `{"type":"turn.steer","requestId":"s","conversationId":"room","turnId":"t_ghost","payload":{"content":"x"}}`, "not_found"},
		{"recall with afterSeq", `{"type":"turn.steer_recall","requestId":"s","conversationId":"room","turnId":"t_1","afterSeq":0,"payload":{"inputId":"i"}}`, "invalid_argument"},
		{"recall requestId over bound", fmt.Sprintf(`{"type":"turn.steer_recall","requestId":%q,"conversationId":"room","turnId":"t_1","payload":{"inputId":"i"}}`, longID), "invalid_argument"},
		{"recall missing inputId", `{"type":"turn.steer_recall","requestId":"s","conversationId":"room","turnId":"t_1","payload":{}}`, "invalid_argument"},
		{"recall unknown turn", `{"type":"turn.steer_recall","requestId":"s","conversationId":"room","turnId":"t_ghost","payload":{"inputId":"i"}}`, "not_found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sendCommand(t, ws, tc.cmd)
			f := readFrame(t, ws)
			if f.Type != "error" || f.Code != tc.code {
				t.Fatalf("got %+v, want error/%s", f, tc.code)
			}
		})
	}

	// A live send turn: steering works, foreign/terminal/kind rejections
	// hold on the real path.
	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"x"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-b.started

	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-foreign","conversationId":"elsewhere","turnId":%q,"payload":{"content":"x"}}`, turnID))
	if f := readFrame(t, ws); f.Type != "error" || f.Code != "not_found" {
		t.Fatalf("foreign steer %+v", f)
	}
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer_recall","requestId":"rc-none","conversationId":%q,"turnId":%q,"payload":{"inputId":"never-submitted"}}`, convID, turnID))
	if f := readFrame(t, ws); f.Type != "error" || f.Code != "not_found" {
		t.Fatalf("unknown inputId recall %+v", f)
	}

	// An edit turn in the same room does not take steering.
	sendCommand(t, ws, `{"type":"turn.edit","requestId":"e1","conversationId":"room","payload":{"messageId":"m_1","content":"y"}}`)
	editOpened := readUntil(t, ws, "turn.opened")
	_ = readUntil(t, ws, "turn.failed") // stub has no edit scripted — 400
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-edit","conversationId":%q,"turnId":%q,"payload":{"content":"x"}}`, convID, editOpened.TurnID))
	if f := readFrame(t, ws); f.Type != "error" || f.Code != "not_found" {
		t.Fatalf("steer on finished edit %+v", f)
	}

	close(b.release)
	_ = readUntil(t, ws, "turn.completed")
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-dead","conversationId":%q,"turnId":%q,"payload":{"content":"x"}}`, convID, turnID))
	if f := readFrame(t, ws); f.Type != "error" || f.Code != "not_found" {
		t.Fatalf("steer on terminal turn %+v", f)
	}
}

// turn.steer acks journaled and deduped by requestId; the lifetime
// bound rejects rather than truncates, and the terminal snapshot lists
// every submitted input's state without content.
func TestSteerAckDedupAndCapacity(t *testing.T) {
	b := newBlockedTurn()
	h := newHub(t, stubSender{fn: b.send})
	steerBox(h)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"x"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-b.started

	steer := func(reqID, content string) {
		sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":%q,"conversationId":%q,"turnId":%q,"payload":{"content":%q}}`, reqID, convID, turnID, content))
	}
	steer("st-0", "first")
	f = readFrame(t, ws)
	if f.Type != "turn.steer_ack" || f.TurnID != turnID || f.Seq == nil {
		t.Fatalf("ack %+v — want sequenced turn.steer_ack", f)
	}
	var ack steerInputPayload
	if err := json.Unmarshal(f.Payload, &ack); err != nil || ack.InputID != "st-0" {
		t.Fatalf("ack payload %s", f.Payload)
	}
	// Same id + same content: idempotent re-ack.
	steer("st-0", "first")
	if f = readFrame(t, ws); f.Type != "turn.steer_ack" {
		t.Fatalf("dedup resubmit %+v — want re-ack", f)
	}
	// Same id + different content: invalid, no third record.
	steer("st-0", "different")
	if f = readFrame(t, ws); f.Type != "error" || f.Code != "invalid_argument" {
		t.Fatalf("requestId reuse with new content %+v", f)
	}

	// Fill the lifetime bound: 1 + 31 = 32 records.
	for i := 1; i < maxSteerInputs; i++ {
		steer(fmt.Sprintf("st-%d", i), "x")
	}
	acks := 0
	for acks < maxSteerInputs-1 {
		if f = readFrame(t, ws); f.Type == "turn.steer_ack" {
			acks++
		} else {
			t.Fatalf("fill %+v — want acks", f)
		}
	}
	// The 33rd rejects — the bound refuses, never truncates.
	steer("st-over", "x")
	if f = readFrame(t, ws); f.Type != "error" || f.Code != "queue_full" {
		t.Fatalf("over-bound steer %+v, want queue_full", f)
	}

	close(b.release)
	f = readUntil(t, ws, "turn.completed")
	var p terminalPayload
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Steering) != maxSteerInputs {
		t.Fatalf("terminal snapshot = %d entries, want %d", len(p.Steering), maxSteerInputs)
	}
	for i, st := range p.Steering {
		wantID := fmt.Sprintf("st-%d", i)
		if st.InputID != wantID || st.State != "pending" {
			t.Fatalf("snapshot[%d] = %+v, want %s/pending — stub never consumes", i, st, wantID)
		}
	}
	if strings.Contains(string(f.Payload), "first") && strings.Contains(string(f.Payload), `"content"`) {
		t.Fatalf("snapshot must not repeat content: %s", f.Payload)
	}
}

// Recall withdraws a pending input exactly once — the journaled
// turn.steer_recalled answers the command and idempotent repeats.
func TestSteerRecallPendingAndDedup(t *testing.T) {
	b := newBlockedTurn()
	h := newHub(t, stubSender{fn: b.send})
	steerBox(h)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"x"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-b.started

	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-1","conversationId":%q,"turnId":%q,"payload":{"content":"take this back"}}`, convID, turnID))
	_ = readUntil(t, ws, "turn.steer_ack")

	recall := func() frame {
		sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer_recall","requestId":"rc","conversationId":%q,"turnId":%q,"payload":{"inputId":"st-1"}}`, convID, turnID))
		return readFrame(t, ws)
	}
	f = recall()
	if f.Type != "turn.steer_recalled" || f.TurnID != turnID || f.Seq == nil {
		t.Fatalf("recall %+v — want sequenced turn.steer_recalled", f)
	}
	var recalled steerInputPayload
	if err := json.Unmarshal(f.Payload, &recalled); err != nil || recalled.InputID != "st-1" {
		t.Fatalf("recalled payload %s", f.Payload)
	}
	// Idempotent — the same withdrawn input re-answers successfully.
	if f = recall(); f.Type != "turn.steer_recalled" {
		t.Fatalf("recall dedup %+v — want another turn.steer_recalled", f)
	}

	close(b.release)
	f = readUntil(t, ws, "turn.completed")
	var p terminalPayload
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Steering) != 1 || p.Steering[0].InputID != "st-1" || p.Steering[0].State != "recalled" {
		t.Fatalf("terminal snapshot %+v — want st-1/recalled", p.Steering)
	}
}

// The dedup branch answers any retry carrying a known requestId+content
// with a positive ack — it never looks at the receipt state. Resubmit a
// RECALLED submission and the sender is told the input was accepted
// while nothing is pending: the withdrawn text can never fold, but the
// client believes it will. A dead input's id must not re-ack.
func TestSteerRecalledInputDoesNotReAck(t *testing.T) {
	b := newBlockedTurn()
	h := newHub(t, stubSender{fn: b.send})
	steerBox(h)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"x"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-b.started

	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-1","conversationId":%q,"turnId":%q,"payload":{"content":"take this back"}}`, convID, turnID))
	_ = readUntil(t, ws, "turn.steer_ack")
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer_recall","requestId":"rc","conversationId":%q,"turnId":%q,"payload":{"inputId":"st-1"}}`, convID, turnID))
	if f = readFrame(t, ws); f.Type != "turn.steer_recalled" {
		t.Fatalf("recall %+v", f)
	}

	// Same requestId, same content — the dedup branch must notice the
	// receipt is recalled and refuse, not re-ack a dead input.
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-1","conversationId":%q,"turnId":%q,"payload":{"content":"take this back"}}`, convID, turnID))
	if f = readFrame(t, ws); f.Type == "turn.steer_ack" {
		t.Fatal("recalled input re-acked as accepted — the client believes a dead input is pending")
	}
	close(b.release)
	_ = readUntil(t, ws, "turn.completed")
}

// A fold whose text matches an unconsumed submission still emits no
// inputId — receipt-free folds (CLI origin) never adopt a pending web
// receipt, and the chunk boundary lands on the last piece.
func TestSteerFrameWithoutConsumedReceipt(t *testing.T) {
	emit := make(chan event.TurnEvent, 8)
	release := make(chan struct{})
	h := newHub(t, stubSender{fn: func(ctx context.Context, convID, _, _, _ string,
		onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		for {
			select {
			case ev := <-emit:
				onEvent(ev)
			case <-release:
				return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
			case <-ctx.Done():
				return appconversation.SendResult{ConversationID: convID}, ctx.Err()
			}
		}
	}})
	steerBox(h)
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"x"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID

	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-1","conversationId":%q,"turnId":%q,"payload":{"content":"same text"}}`, convID, turnID))
	_ = readUntil(t, ws, "turn.steer_ack")

	// The same text folds without that receipt ever consuming — the
	// frame carries no inputId, but the final boundary still crosses.
	emit <- event.NewSteerEvent("same text")
	f = readFrame(t, ws)
	if f.Type != "turn.steer" {
		t.Fatalf("steer frame %+v", f)
	}
	var p map[string]any
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if _, present := p["inputId"]; present {
		t.Fatalf("unconsumed receipt adopted by same-text fold: %s", f.Payload)
	}
	if _, present := p["recordId"]; present {
		t.Fatalf("receipt-free fold invented a join key: %s", f.Payload)
	}
	if p["text"] != "same text" || p["final"] != true {
		t.Fatalf("steer chunk %+v — want text + final:true", p)
	}
	close(release)
	_ = readUntil(t, ws, "turn.completed")
}

// A retained terminal turn answers a gapped watch with the stored
// verdict and receipt snapshot — never a bare frame.
func TestResyncCarriesOutcomeAndSnapshot(t *testing.T) {
	b := newBlockedTurn()
	h := newHub(t, stubSender{fn: b.send})
	steerBox(h)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"x"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-b.started
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-1","conversationId":%q,"turnId":%q,"payload":{"content":"pending forever"}}`, convID, turnID))
	_ = readUntil(t, ws, "turn.steer_ack")
	close(b.release)
	_ = readUntil(t, ws, "turn.completed")

	// A watch past the journal head on the retained terminal replays
	// the stored outcome: verdict, snapshot, terminal body.
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.watch","requestId":"w1","conversationId":%q,"turnId":%q,"afterSeq":999}`, convID, turnID))
	f = readFrame(t, ws)
	if f.Type != "turn.resync_required" {
		t.Fatalf("gapped watch %+v", f)
	}
	var p resyncPayload
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.Turn != "completed" || p.Terminal == nil || p.Terminal.UserMessagePersisted == nil || !*p.Terminal.UserMessagePersisted {
		t.Fatalf("resync outcome %+v — want completed with the stored terminal", p)
	}
	if len(p.Steering) != 1 || p.Steering[0].InputID != "st-1" || p.Steering[0].State != "pending" {
		t.Fatalf("resync snapshot %+v", p.Steering)
	}
}

// A full app stack proves the exact-turn chain end to end: the submit
// lands on the exact turn's mailbox, folds at the safe point, the
// journaled turn.steer carries the inputId, a persisted receipt refuses
// recall, and the terminal snapshot reports every input's state.
func TestSteerExactTurnLifecycle(t *testing.T) {
	gate1, gate2 := newGatedTool("gate1"), newGatedTool("gate2")
	svc := &scriptSvc{toolFor: map[int32]string{1: "gate1", 2: "gate2"}, seen: map[int32]string{}, prev: map[int32]string{}}
	app := gatedApp(t, svc, map[string]*gatedTool{"gate1": gate1, "gate2": gate2})
	h := newHub(t, app)
	appSteer(h, app)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-gate1.entered // provider call 1 demanded gate1 — turn is live

	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-1","conversationId":%q,"turnId":%q,"payload":{"content":"hold on"}}`, convID, turnID))
	f = readFrame(t, ws)
	if f.Type != "turn.steer_ack" || f.TurnID != turnID {
		t.Fatalf("ack %+v", f)
	}
	close(gate1.release)

	// The fold lands before provider call 2: a sequenced turn.steer
	// carrying the submission's inputId and the final boundary.
	f = readUntil(t, ws, "turn.steer")
	var sp map[string]any
	if err := json.Unmarshal(f.Payload, &sp); err != nil {
		t.Fatal(err)
	}
	if sp["inputId"] != "st-1" || sp["text"] != "hold on" || sp["final"] != true {
		t.Fatalf("folded steer frame %s — want inputId/text/final", f.Payload)
	}
	// recordId is the persisted line's message id — the transcript join
	// key — never the request id.
	history, err := app.History(context.Background(), convID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	lineID := ""
	for _, m := range history {
		if m.Content() == "hold on" && m.Steer() {
			lineID = m.ID()
		}
	}
	if lineID == "" || sp["recordId"] != lineID {
		t.Fatalf("recordId = %v, want the persisted line %q", sp["recordId"], lineID)
	}
	<-gate2.entered
	if svc.prev[2] != "need gate1" || svc.seen[2] != "hold on" {
		t.Fatalf("provider call 2 saw prev=%q last=%q, want the tool turn then the folded steer", svc.prev[2], svc.seen[2])
	}

	// Persisted input refuses recall while the turn still runs.
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer_recall","requestId":"rc-1","conversationId":%q,"turnId":%q,"payload":{"inputId":"st-1"}}`, convID, turnID))
	if f = readFrame(t, ws); f.Type != "error" || f.Code != "not_found" {
		t.Fatalf("persisted recall %+v — want not_found", f)
	}

	// A pending input recalls; it never folds.
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-2","conversationId":%q,"turnId":%q,"payload":{"content":"scratch that"}}`, convID, turnID))
	_ = readUntil(t, ws, "turn.steer_ack")
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer_recall","requestId":"rc-2","conversationId":%q,"turnId":%q,"payload":{"inputId":"st-2"}}`, convID, turnID))
	f = readFrame(t, ws)
	if f.Type != "turn.steer_recalled" {
		t.Fatalf("pending recall %+v", f)
	}
	close(gate2.release)

	f = readUntil(t, ws, "turn.completed")
	var term terminalPayload
	if err := json.Unmarshal(f.Payload, &term); err != nil {
		t.Fatal(err)
	}
	want := []steerStatePayload{
		{InputID: "st-1", State: "persisted"},
		{InputID: "st-2", State: "recalled"},
	}
	if fmt.Sprint(term.Steering) != fmt.Sprint(want) {
		t.Fatalf("terminal snapshot %+v, want %+v", term.Steering, want)
	}
	for n, last := range svc.seen {
		if last == "scratch that" || svc.prev[n] == "scratch that" {
			t.Fatalf("provider call %d saw the recalled input fold", n)
		}
	}
}

// An agent room's accepted steer folds record-less — the runtime announces
// the submission id and no stored line — and the receipt snapshot still
// settles persisted: the receipt is keyed by the submission id, never by a
// record id the fold does not have.
func TestAgentRoomSteerReceiptSettlesPersisted(t *testing.T) {
	fold := make(chan struct{})
	release := make(chan struct{})
	h := newHub(t, stubSender{
		fn: func(ctx context.Context, convID, _, _, _ string,
			onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
			<-fold
			// The event an agent room's fold emits for an accepted owner
			// steer: the submission id, no stored line.
			onEvent(event.NewInputSteerEvent(valueobject.UserInput{Text: "also X", InputID: "st-1"}))
			<-release
			return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
		},
	})
	steerBox(h)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"run it"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID

	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-1","conversationId":%q,"turnId":%q,"payload":{"content":"also X"}}`, convID, turnID))
	if f = readFrame(t, ws); f.Type != "turn.steer_ack" {
		t.Fatalf("steer ack %+v", f)
	}
	close(fold)
	f = readUntil(t, ws, "turn.steer")
	var sp map[string]any
	if err := json.Unmarshal(f.Payload, &sp); err != nil {
		t.Fatal(err)
	}
	if sp["inputId"] != "st-1" || sp["text"] != "also X" || sp["final"] != true {
		t.Fatalf("record-less steer frame %s — want inputId/text/final", f.Payload)
	}
	if _, present := sp["recordId"]; present {
		t.Fatalf("record-less fold invented a join key: %s", f.Payload)
	}
	close(release)

	f = readUntil(t, ws, "turn.completed")
	var term terminalPayload
	if err := json.Unmarshal(f.Payload, &term); err != nil {
		t.Fatal(err)
	}
	want := []steerStatePayload{{InputID: "st-1", State: "persisted"}}
	if fmt.Sprint(term.Steering) != fmt.Sprint(want) {
		t.Fatalf("terminal snapshot %+v, want %+v", term.Steering, want)
	}
}

// A steer addressed to a queued send turn lands on ITS mailbox — never
// on the turn currently running — and folds when that job starts.
func TestSteerTargetsQueuedTurn(t *testing.T) {
	gate := newGatedTool("gate")
	svc := &scriptSvc{toolFor: map[int32]string{1: "gate"}, seen: map[int32]string{}}
	app := gatedApp(t, svc, map[string]*gatedTool{"gate": gate})
	h := newHub(t, app)
	appSteer(h, app)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"sA","conversationId":"room","payload":{"content":"first turn"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnA := f.ConversationID, f.TurnID
	<-gate.entered

	// Turn B queues behind A on the room worker — admitted, not running.
	sendCommand(t, ws, `{"type":"turn.send","requestId":"sB","conversationId":"room","payload":{"content":"second turn"}}`)
	fB := readUntil(t, ws, "turn.opened")
	turnB := fB.TurnID

	// Steering names B exactly — it must not touch A's mailbox.
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-B","conversationId":%q,"turnId":%q,"payload":{"content":"for the queued job"}}`, convID, turnB))
	f = readFrame(t, ws)
	if f.Type != "turn.steer_ack" || f.TurnID != turnB {
		t.Fatalf("queued-turn ack %+v — must answer on turn B", f)
	}

	close(gate.release)
	// A finishes and B's job starts. The worker releases the room as
	// soon as A's job returns while A's terminal is emitted on its own
	// goroutine, so the two turns' frames interleave: B's fold may
	// precede A's turn.completed. Scan for B's frame without waiting on
	// A first.

	// B folds the mailbox at step zero — the frame lands on B with the
	// submission's inputId.
	var sp map[string]any
	for {
		f = readFrame(t, ws)
		if f.Type == "turn.steer" && f.TurnID == turnB {
			if err := json.Unmarshal(f.Payload, &sp); err != nil {
				t.Fatal(err)
			}
			break
		}
		if f.Type == "turn.completed" && f.TurnID == turnB {
			t.Fatal("B completed without folding the queued steer")
		}
		if f.Type == "turn.steer" && f.TurnID == turnA {
			t.Fatal("the queued steer folded into A — the running turn is not the target")
		}
	}
	if sp["inputId"] != "st-B" || sp["text"] != "for the queued job" {
		t.Fatalf("queued-turn steer frame %s", f.Payload)
	}
	f = readUntilTurn(t, ws, "turn.completed", turnB)
	var term terminalPayload
	if err := json.Unmarshal(f.Payload, &term); err != nil {
		t.Fatal(err)
	}
	if len(term.Steering) != 1 || term.Steering[0].InputID != "st-B" || term.Steering[0].State != "persisted" {
		t.Fatalf("B's terminal snapshot %+v", term.Steering)
	}
}

// A resume continues the same unanswered prompt, so it takes steering exactly
// as a send does: turn.opened declares it, and the forward names the resume
// turn — the turn the owner is watching, not whatever the worker runs.
func TestResumeTurnTakesSteering(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	var forwarded atomic.Value
	h := newHub(t, stubSender{
		rfn: func(ctx context.Context, _, _, _ string, _ appjob.SendOptions, _ event.TurnEventHandler) error {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil
		},
	})
	h.UseJobControl(nil, func(_, turnID string, in valueobject.UserInput) (*appjob.SteeringReceipt, bool) {
		forwarded.Store(turnID)
		return appjob.NewSteeringInput().Submit(in), true
	}, nil)
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.resume","requestId":"r1","conversationId":"c_resume","payload":{}}`)
	opened := readUntil(t, ws, "turn.opened")
	if !strings.Contains(string(opened.Payload), `"steerable":true`) {
		t.Fatalf("resume opened %s, want steerable true", opened.Payload)
	}
	<-started
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-1","conversationId":%q,"turnId":%q,"payload":{"content":"also X"}}`,
		opened.ConversationID, opened.TurnID))
	ack := readUntil(t, ws, "turn.steer_ack")
	if ack.TurnID != opened.TurnID || inputIDOf(t, ack) != "st-1" {
		t.Fatalf("resume steer ack %+v, want st-1 on %s", ack, opened.TurnID)
	}
	if got, _ := forwarded.Load().(string); got != opened.TurnID {
		t.Fatalf("forwarded turn = %q, want the resume turn %q", got, opened.TurnID)
	}
	close(release)
	readUntil(t, ws, "turn.completed")
}

// One owner: a live send turn takes steering only through the worker that owns
// it. With no forward wired the hub refuses — it has no mailbox of its own to
// fall back to — and turn.opened says so. A second lane growing back (a local
// mailbox, a direct append) would accept this steer and fail here.
func TestHubHasNoSecondSteerLane(t *testing.T) {
	b := newBlockedTurn()
	h := newHub(t, stubSender{fn: b.send})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"x"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	if !strings.Contains(string(f.Payload), `"steerable":false`) {
		t.Fatalf("opened %s — steerable must follow the one lane, not the turn kind", f.Payload)
	}
	<-b.started
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-1","conversationId":%q,"turnId":%q,"payload":{"content":"into the void"}}`, convID, turnID))
	if f = readFrame(t, ws); f.Type != "error" || f.Code != "invalid_argument" || !strings.Contains(f.Message, "does not take steering") {
		t.Fatalf("steer with no worker behind it = %+v, want the refusal — a second path accepted it", f)
	}
	close(b.release)
	if f = readUntil(t, ws, "turn.completed"); len(string(f.Payload)) > 0 {
		var term terminalPayload
		if json.Unmarshal(f.Payload, &term) == nil && len(term.Steering) != 0 {
			t.Fatalf("terminal snapshot %+v — the refused steer was recorded", term.Steering)
		}
	}
}

// The journaled steer_ack is the watcher-visible record; the issuing
// socket also gets an answer — an unsequenced reply — so acceptance is
// never indistinguishable from loss on a socket that never watched.
func TestSteerAckReachesUnattachedIssuer(t *testing.T) {
	b := newBlockedTurn()
	h := newHub(t, stubSender{fn: b.send})
	steerBox(h)
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"x"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-b.started

	stranger := dial(t, h) // never watches the turn
	steer := fmt.Sprintf(`{"type":"turn.steer","requestId":"st-1","conversationId":%q,"turnId":%q,"payload":{"content":"late guidance"}}`,
		convID, turnID)
	sendCommand(t, stranger, steer)

	// Accepted — the owner hears the journaled sequenced ack…
	f = readFrame(t, ws)
	if f.Type != "turn.steer_ack" || f.TurnID != turnID || f.Seq == nil {
		t.Fatalf("owner %+v — want the journaled sequenced ack", f)
	}
	// …and the unattached issuer hears an unsequenced reply carrying
	// its requestId — acceptance must never look like silence.
	f = readFrame(t, stranger)
	if f.Type != "turn.steer_ack" || f.RequestID != "st-1" {
		t.Fatalf("issuer %+v — want an unsequenced steer_ack reply", f)
	}
	if f.Seq != nil {
		t.Fatalf("issuer reply must be unsequenced — it is a command answer, not journal state: %+v", f)
	}

	// Rejections still answer the issuer via the error path.
	stranger2 := dial(t, h)
	sendCommand(t, stranger2, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-1","conversationId":%q,"turnId":%q,"payload":{"content":"different content"}}`,
		convID, turnID))
	f = readFrame(t, stranger2)
	if f.Type != "error" || f.Code != "invalid_argument" {
		t.Fatalf("rejected resubmit on unattached socket %+v — want the error to answer", f)
	}

	close(b.release)
	_ = readUntil(t, ws, "turn.completed")
}

// An idempotent re-ack answers the issuer only — the first acceptance
// is journaled turn state, the retries are command replies.
// Re-journaling each retry would let a client burn the bounded journal
// and force resync_required on honest watchers.
func TestSteerReAcksDoNotJournal(t *testing.T) {
	b := newBlockedTurn()
	h := newHub(t, stubSender{fn: b.send})
	steerBox(h)
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"x"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-b.started

	cmd := fmt.Sprintf(`{"type":"turn.steer","requestId":"st-dup","conversationId":%q,"turnId":%q,"payload":{"content":"same"}}`,
		convID, turnID)
	// First submission: the journaled sequenced ack.
	sendCommand(t, ws, cmd)
	f = readFrame(t, ws)
	if f.Type != "turn.steer_ack" || f.Seq == nil {
		t.Fatalf("first ack %+v — want the sequenced journal record", f)
	}
	firstSeq := *f.Seq
	// Retries: unsequenced replies, no journal growth.
	for i := range 3 {
		sendCommand(t, ws, cmd)
		f = readFrame(t, ws)
		if f.Type != "turn.steer_ack" || f.Seq != nil {
			t.Fatalf("retry %d: %+v — want an unsequenced re-ack, not journal growth", i, f)
		}
	}

	// A -1 replay reproduces exactly ONE ack for the one submission.
	watcher := dial(t, h)
	sendCommand(t, watcher, fmt.Sprintf(`{"type":"turn.watch","requestId":"w","conversationId":%q,"turnId":%q,"afterSeq":-1}`,
		convID, turnID))
	acks := 0
	for i := 0; i < firstSeq+1; i++ { // opened + every journaled frame
		f = readFrame(t, watcher)
		if f.Type == "turn.steer_ack" {
			acks++
		}
	}
	if acks != 1 {
		t.Fatalf("journal holds %d acks for one submission — retries must not journal", acks)
	}

	close(b.release)
	_ = readUntil(t, ws, "turn.completed")
}

// turn.steer carries the same input body as turn.send: references
// validate against the text, uploads resolve through the same seam, and
// the requestId dedupe compares the whole payload, not just the text.
func TestSteerRichPayload(t *testing.T) {
	b := newBlockedTurn()
	h := newHub(t, stubSender{fn: b.send})
	steerBox(h)
	h.UseUploads(stubUploads{})
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"x"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-b.started

	// A reference span that does not fit the text is rejected.
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-bad","conversationId":%q,"turnId":%q,"payload":{"content":"go","references":[{"kind":"conversation","id":"c_dog","label":"@dog","start":0,"end":4}]}}`, convID, turnID))
	if f := readFrame(t, ws); f.Type != "error" || f.Code != "invalid_argument" {
		t.Fatalf("mismatched reference span %+v", f)
	}

	// An attachment-only input is valid — uploads resolve through the
	// same seam as turn.send.
	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-att","conversationId":%q,"turnId":%q,"payload":{"uploads":["up_1"]}}`, convID, turnID))
	if f := readFrame(t, ws); f.Type != "turn.steer_ack" {
		t.Fatalf("attachment-only steer %+v", f)
	}

	// Same requestId + same text but a different reference id is a
	// different input — reject, not idempotent re-ack.
	steer := func(reqID, refID string) {
		sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":%q,"conversationId":%q,"turnId":%q,"payload":{"content":"hi @dog","references":[{"kind":"conversation","id":%q,"label":"@dog","start":3,"end":7}]}}`, reqID, convID, turnID, refID))
	}
	steer("st-ref", "c_dog")
	if f := readFrame(t, ws); f.Type != "turn.steer_ack" {
		t.Fatalf("referenced steer %+v", f)
	}
	steer("st-ref", "c_cat")
	if f := readFrame(t, ws); f.Type != "error" || f.Code != "invalid_argument" {
		t.Fatalf("requestId reuse with different references %+v", f)
	}
	// An identical retry still re-acks idempotently.
	steer("st-ref", "c_dog")
	if f := readFrame(t, ws); f.Type != "turn.steer_ack" {
		t.Fatalf("idempotent retry %+v", f)
	}

	close(b.release)
	_ = readUntil(t, ws, "turn.completed")
}

// turn.steer refuses a recording: it folds into the message that owns
// it, and several steers would share one. turn.send takes it — the ref
// resolves through the same Recorded seam the app exposes.
func TestSteerRejectsRecording(t *testing.T) {
	b := newBlockedTurn()
	h := newHub(t, stubSender{fn: b.send})
	steerBox(h)
	uploads := &spyUploads{}
	h.UseUploads(uploads)
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"content":"x"}}`)
	f := readUntil(t, ws, "turn.opened")
	convID, turnID := f.ConversationID, f.TurnID
	<-b.started

	sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.steer","requestId":"st-rec","conversationId":%q,"turnId":%q,"payload":{"content":"go","recordingId":"rec_1"}}`, convID, turnID))
	if f := readFrame(t, ws); f.Type != "error" || f.Code != "invalid_argument" ||
		f.Message != "a recording belongs to a new message; stop the turn and send it" {
		t.Fatalf("steer with recording %+v", f)
	}
	if uploads.recordedCalls != 0 {
		t.Fatalf("Recorded was called for a steer: %d", uploads.recordedCalls)
	}
	close(b.release)
	_ = readUntil(t, ws, "turn.completed")
}

func TestSendResolvesRecording(t *testing.T) {
	b := newBlockedTurn()
	h := newHub(t, stubSender{fn: b.send})
	steerBox(h)
	uploads := &spyUploads{ref: &valueobject.RecordingRef{ID: "rec_9", Status: "completed", Summary: "s"}}
	h.UseUploads(uploads)
	ws := dial(t, h)

	// An unknown recording rejects the send with the resolver's error.
	uploads.err = fmt.Errorf("recording is gone")
	sendCommand(t, ws, `{"type":"turn.send","requestId":"bad","conversationId":"room","payload":{"recordingId":"rec_gone"}}`)
	if f := readFrame(t, ws); f.Type != "error" || f.Code != "invalid_argument" ||
		!strings.Contains(f.Message, "recordingId") {
		t.Fatalf("unknown recording %+v", f)
	}
	uploads.err = nil

	sendCommand(t, ws, `{"type":"turn.send","requestId":"s1","conversationId":"room","payload":{"recordingId":"rec_9"}}`)
	if f := readUntil(t, ws, "turn.opened"); f.Type != "turn.opened" {
		t.Fatalf("recording-only send %+v", f)
	}
	if uploads.recordedCalls != 2 || uploads.lastID != "rec_9" {
		t.Fatalf("Recorded calls = %d id %q", uploads.recordedCalls, uploads.lastID)
	}
	close(b.release)
	_ = readUntil(t, ws, "turn.completed")
}

// spyUploads is stubUploads plus a Recorded probe.
type spyUploads struct {
	stubUploads
	ref           *valueobject.RecordingRef
	err           error
	recordedCalls int
	lastID        string
}

func (s *spyUploads) Recorded(_ context.Context, _, id string) (*valueobject.RecordingRef, error) {
	s.recordedCalls++
	s.lastID = id
	return s.ref, s.err
}

// stubUploads resolves every named upload to one fixed attachment.
type stubUploads struct{}

func (stubUploads) Uploaded(context.Context, []string) ([]valueobject.Attachment, error) {
	a, err := valueobject.NewAttachment("file:///up_1.png", "image/png")
	if err != nil {
		return nil, err
	}
	a.SetName("up_1.png")
	return []valueobject.Attachment{a}, nil
}

func (stubUploads) Annotated(context.Context, string, []appconversation.AnnotationInput) ([]valueobject.Annotation, []valueobject.Attachment, error) {
	return nil, nil, nil
}

func (stubUploads) Recorded(context.Context, string, string) (*valueobject.RecordingRef, error) {
	return nil, nil
}
