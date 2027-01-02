package wsconversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"

	appboard "github.com/jahrulnr/nusashell/application/board"
	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// stubSender scripts the application send/edit/resume — the hub
// boundary is tested against its contract, not the provider stack.
type stubSender struct {
	fn func(ctx context.Context, convID, providerID, modelID, message string,
		onEvent event.TurnEventHandler) (appconversation.SendResult, error)
	optsFn func(appjob.SendOptions)
	efn    func(ctx context.Context, convID, providerID, modelID, msgID string,
		in valueobject.UserInput, keep *[]int,
		opts appjob.SendOptions, onEvent event.TurnEventHandler) error
	rfn func(ctx context.Context, convID, providerID, modelID string,
		opts appjob.SendOptions, onEvent event.TurnEventHandler) error
}

func (s stubSender) Send(ctx context.Context, convID, providerID, modelID, message string,
	_ []valueobject.Attachment, opts appjob.SendOptions, onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
	if s.optsFn != nil {
		s.optsFn(opts)
	}
	return s.fn(ctx, convID, providerID, modelID, message, onEvent)
}

func TestTurnSendPassesEnvironmentSelection(t *testing.T) {
	selected := make(chan appjob.SendOptions, 1)
	h := newHub(t, stubSender{
		fn: func(_ context.Context, id, _, _, _ string, _ event.TurnEventHandler) (appconversation.SendResult, error) {
			return appconversation.SendResult{ConversationID: id, UserMessagePersisted: true}, nil
		},
		optsFn: func(opts appjob.SendOptions) { selected <- opts },
	})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"r","payload":{"content":"x","environment":"docker","workspace":"/remote/project"}}`)
	for f := readFrame(t, ws); f.Type != "turn.completed"; f = readFrame(t, ws) {
		if f.Type == "error" || f.Type == "turn.failed" {
			t.Fatalf("turn rejected: %+v", f)
		}
	}
	opts := <-selected
	if opts.Environment != enum.EnvironmentDocker || opts.Workspace != "/remote/project" || opts.Origin.Kind != enum.TurnOriginWeb {
		t.Fatalf("forwarded opts = %+v", opts)
	}
}

// A browser_tab reference carries the tab's last-known URL through the
// wire; a URL on any other kind is rejected before a turn exists.
func TestTurnSendBrowserTabReference(t *testing.T) {
	var got []valueobject.Reference
	h := newHub(t, stubSender{
		fn: func(_ context.Context, id, _, _, _ string, _ event.TurnEventHandler) (appconversation.SendResult, error) {
			return appconversation.SendResult{ConversationID: id, UserMessagePersisted: true}, nil
		},
		optsFn: func(opts appjob.SendOptions) { got = opts.References },
	})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"r1","payload":{"content":"summarize this tab","references":[{"kind":"browser_tab","id":"t2","label":"this tab","url":"https://tab.example","start":10,"end":18}]}}`)
	for f := readFrame(t, ws); f.Type != "turn.completed"; f = readFrame(t, ws) {
		if f.Type == "error" || f.Type == "turn.failed" {
			t.Fatalf("turn rejected: %+v", f)
		}
	}
	if len(got) != 1 || got[0].Kind() != enum.ReferenceBrowserTab || got[0].ID() != "t2" || got[0].URL() != "https://tab.example" {
		t.Fatalf("references = %+v", got)
	}

	sendCommand(t, ws, `{"type":"turn.send","requestId":"r2","payload":{"content":"see /a.go","references":[{"kind":"file","id":"/w/a.go","label":"/a.go","url":"https://x","start":4,"end":9}]}}`)
	for {
		f := readFrame(t, ws)
		if f.Type == "error" {
			if f.Code != "invalid_argument" || f.RequestID != "r2" {
				t.Fatalf("error frame = %+v", f)
			}
			break
		}
		if strings.HasPrefix(f.Type, "turn.") {
			t.Fatalf("rejected send produced a turn frame: %+v", f)
		}
	}
}

func (s stubSender) Edit(ctx context.Context, convID, providerID, modelID, msgID string,
	in valueobject.UserInput, keep *[]int,
	opts appjob.SendOptions, onEvent event.TurnEventHandler) error {
	if s.efn == nil {
		return apperror.New(400, "no edit scripted", nil)
	}
	return s.efn(ctx, convID, providerID, modelID, msgID, in, keep, opts, onEvent)
}

func (s stubSender) Resume(ctx context.Context, convID, providerID, modelID string,
	opts appjob.SendOptions, onEvent event.TurnEventHandler) error {
	if s.rfn == nil {
		return apperror.New(400, "no resume scripted", nil)
	}
	return s.rfn(ctx, convID, providerID, modelID, opts, onEvent)
}

// The edit path forwards the picker's per-turn selection — a rewrite
// must reach the model the user switched to, not the binding that failed.
func TestTurnEditPassesSelection(t *testing.T) {
	var gotProviderID, gotModel string
	var gotOpts appjob.SendOptions
	h := newHub(t, stubSender{
		fn: func(context.Context, string, string, string, string, event.TurnEventHandler) (appconversation.SendResult, error) {
			return appconversation.SendResult{UserMessagePersisted: true}, nil
		},
		efn: func(_ context.Context, _, providerID, modelID, _ string,
			_ valueobject.UserInput, _ *[]int, opts appjob.SendOptions, _ event.TurnEventHandler) error {
			gotProviderID, gotModel, gotOpts = providerID, modelID, opts
			return nil
		},
	})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.edit","requestId":"e","conversationId":"c_1","payload":{"messageId":"m_1","content":"x","providerId":"gw2","modelId":"claude-y","effort":"high","upstream":"or-fast","workspace":"/remote/project"}}`)
	for f := readFrame(t, ws); f.Type != "turn.completed"; f = readFrame(t, ws) {
		if f.Type == "error" || f.Type == "turn.failed" {
			t.Fatalf("turn rejected: %+v", f)
		}
	}
	if gotProviderID != "gw2" || gotModel != "claude-y" ||
		gotOpts.Effort != enum.EffortHigh || gotOpts.Upstream != "or-fast" || gotOpts.Workspace != "/remote/project" ||
		gotOpts.Origin.Kind != enum.TurnOriginWeb {
		t.Fatalf("forwarded selection = %q %q %+v", gotProviderID, gotModel, gotOpts)
	}
}

// turn.edit resolves the whole replacement body like turn.send — text,
// references, uploads — and forwards keepAttachments as absent-vs-present:
// missing keeps every stored file, [] drops them all, [0] keeps one.
func TestTurnEditResolvesBodyAndKeep(t *testing.T) {
	var gotIn valueobject.UserInput
	var gotKeep *[]int
	h := newHub(t, stubSender{
		fn: func(context.Context, string, string, string, string, event.TurnEventHandler) (appconversation.SendResult, error) {
			return appconversation.SendResult{UserMessagePersisted: true}, nil
		},
		efn: func(_ context.Context, _, _, _, _ string, in valueobject.UserInput, keep *[]int, _ appjob.SendOptions, _ event.TurnEventHandler) error {
			gotIn, gotKeep = in, keep
			return nil
		},
	})
	ws := dial(t, h)
	run := func(cmd string) {
		t.Helper()
		sendCommand(t, ws, cmd)
		for f := readFrame(t, ws); f.Type != "turn.completed"; f = readFrame(t, ws) {
			if f.Type == "error" || f.Type == "turn.failed" {
				t.Fatalf("turn rejected: %+v", f)
			}
		}
	}

	run(`{"type":"turn.edit","requestId":"e1","conversationId":"c_1","payload":{"messageId":"m_1","content":"see cache.go","references":[{"kind":"file","id":"/p/cache.go","label":"cache.go","start":4,"end":12}],"keepAttachments":[0]}}`)
	if gotIn.Text != "see cache.go" || len(gotIn.References) != 1 || gotIn.References[0].ID() != "/p/cache.go" {
		t.Fatalf("resolved input = %+v", gotIn)
	}
	if gotKeep == nil || len(*gotKeep) != 1 || (*gotKeep)[0] != 0 {
		t.Fatalf("keep = %v, want [0]", gotKeep)
	}

	run(`{"type":"turn.edit","requestId":"e2","conversationId":"c_1","payload":{"messageId":"m_1","content":"x","keepAttachments":[]}}`)
	if gotKeep == nil || len(*gotKeep) != 0 {
		t.Fatalf("empty keep = %v, want present-but-empty", gotKeep)
	}

	run(`{"type":"turn.edit","requestId":"e3","conversationId":"c_1","payload":{"messageId":"m_1","content":"x"}}`)
	if gotKeep != nil {
		t.Fatalf("absent keep = %v, want nil", *gotKeep)
	}
}

// An unknown effort word is a syntactic rejection on edit, same as send.
func TestTurnEditRejectsBadEffort(t *testing.T) {
	h := newHub(t, stubSender{})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.edit","requestId":"e","conversationId":"c_1","payload":{"messageId":"m_1","content":"x","effort":"ludicrous"}}`)
	if f := readFrame(t, ws); f.Type != "error" || f.Code != "invalid_argument" {
		t.Fatalf("bad effort %+v", f)
	}
}

// The resume path forwards the picker's per-turn selection — a retry
// must reach the model the user switched to without rewriting history.
func TestTurnResumePassesSelection(t *testing.T) {
	var gotProviderID, gotModel string
	var gotOpts appjob.SendOptions
	h := newHub(t, stubSender{
		fn: func(context.Context, string, string, string, string, event.TurnEventHandler) (appconversation.SendResult, error) {
			return appconversation.SendResult{UserMessagePersisted: true}, nil
		},
		rfn: func(_ context.Context, _, providerID, modelID string,
			opts appjob.SendOptions, _ event.TurnEventHandler) error {
			gotProviderID, gotModel, gotOpts = providerID, modelID, opts
			return nil
		},
	})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.resume","requestId":"r","conversationId":"c_1","payload":{"providerId":"gw2","modelId":"claude-y","effort":"high","upstream":"or-fast","workspace":"/remote/project"}}`)
	for f := readFrame(t, ws); f.Type != "turn.completed"; f = readFrame(t, ws) {
		if f.Type == "error" || f.Type == "turn.failed" {
			t.Fatalf("turn rejected: %+v", f)
		}
	}
	if gotProviderID != "gw2" || gotModel != "claude-y" ||
		gotOpts.Effort != enum.EffortHigh || gotOpts.Upstream != "or-fast" || gotOpts.Workspace != "/remote/project" ||
		gotOpts.Origin.Kind != enum.TurnOriginWeb {
		t.Fatalf("forwarded selection = %q %q %+v", gotProviderID, gotModel, gotOpts)
	}
}

// An unknown effort word is a syntactic rejection on resume, same as edit.
func TestTurnResumeRejectsBadEffort(t *testing.T) {
	h := newHub(t, stubSender{})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.resume","requestId":"r","conversationId":"c_1","payload":{"effort":"ludicrous"}}`)
	if f := readFrame(t, ws); f.Type != "error" || f.Code != "invalid_argument" {
		t.Fatalf("bad effort %+v", f)
	}
}

// frame is the test-side view of a server envelope.
type frame struct {
	Type           string          `json:"type"`
	RequestID      string          `json:"requestId"`
	ConversationID string          `json:"conversationId"`
	TurnID         string          `json:"turnId"`
	Seq            *int            `json:"seq"`
	Payload        json.RawMessage `json:"payload"`
	Code           string          `json:"code"`
	Message        string          `json:"message"`
}

func newHub(t *testing.T, sender Sender) *Hub {
	t.Helper()
	h := NewHub(t.Context(), sender)
	t.Cleanup(h.Shutdown)
	return h
}

// dial upgrades a raw socket onto the hub — the upgrade edge itself is
// covered by the root handler tests; here the hub is under test.
//
// It returns only once the hub holds the socket. Gorilla's Dial returns
// the moment the 101 lands, and Attach — the goroutine behind the
// upgrade — registers the socket a few allocations later, so a test that
// dials and immediately broadcasts would race an empty socket set and
// wait out its read deadline for a frame nobody was sent. A real tab
// cannot hit this: its first command travels over the socket, so the
// read loop only sees it after Attach registered the conn.
func dial(t *testing.T, h *Hub) *websocket.Conn {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		h.Attach(ws)
	}))
	t.Cleanup(srv.Close)
	before := socketSet(h)
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	// A socket the flood killed may be dropped while this one attaches, so
	// the count can fall as easily as rise: wait for a socket that was not
	// there before, not for a bigger set.
	waitUntil(t, func() bool {
		for c := range socketSet(h) {
			if _, held := before[c]; !held {
				return true
			}
		}
		return false
	})
	t.Cleanup(func() { ws.Close() })
	return ws
}

// socketSet is the test-side view of Attach's registration.
func socketSet(h *Hub) map[*conn]struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make(map[*conn]struct{}, len(h.sockets))
	for c := range h.sockets {
		out[c] = struct{}{}
	}
	return out
}

// readFrame reads the next turn-stream or command frame, stepping over
// conversation.activity broadcasts — they interleave freely with the
// frames a test waits on, and asserting stream order must not depend on
// the room-level notices.
func readFrame(t *testing.T, ws *websocket.Conn) frame {
	t.Helper()
	for {
		f := readAnyFrame(t, ws)
		if f.Type != "conversation.activity" {
			return f
		}
	}
}

// readAnyFrame reads the next frame verbatim — broadcasts included.
func readAnyFrame(t *testing.T, ws *websocket.Conn) frame {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(15 * time.Second))
	_, raw, err := ws.ReadMessage()
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	var f frame
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("frame not JSON: %v", err)
	}
	return f
}

func sendCommand(t *testing.T, ws *websocket.Conn, cmd string) {
	t.Helper()
	_ = ws.SetWriteDeadline(time.Now().Add(15 * time.Second))
	if err := ws.WriteMessage(websocket.TextMessage, []byte(cmd)); err != nil {
		t.Fatalf("send command: %v", err)
	}
}

func TestTurnSendHappyPath(t *testing.T) {
	toolCall, err := entity.NewToolCall("call_1", "read_file", `{"path":"/secret/x"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, providerID, modelID, message string,
		onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		if providerID != "gw1" || modelID != "m1" || message != "hi" {
			return appconversation.SendResult{UserMessagePersisted: true}, fmt.Errorf("bad send args %q %q %q", providerID, modelID, message)
		}
		onEvent(event.NewDeltaEvent("hello"))
		onEvent(event.NewReasoningEvent("PRIVATE-CHAIN-OF-THOUGHT"))
		onEvent(event.NewReasoningSummaryEvent("OFFICIAL-SUMMARY-PART-1 "))
		onEvent(event.NewReasoningSummaryEvent("OFFICIAL-SUMMARY-PART-2"))
		onEvent(event.NewToolCallEvent(toolCall))
		outCall, _ := entity.NewToolCall("call_1", "read_file", "{}", enum.TooltypeOrigin)
		onEvent(event.NewToolOutputEvent(outCall, "SECRET-TOOL-OUTPUT"))
		onEvent(event.NewSteerEvent("USER-STEER-LINE"))
		usage, _ := valueobject.NewUsage(10, 0, 0, 5)
		onEvent(event.NewFinishedEvent(enum.FinishReasonStop, usage))
		onEvent(event.NewErrorEvent(fmt.Errorf("transient retry — never crosses")))
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)

	sendCommand(t, ws, `{"type":"turn.send","requestId":"req-1","payload":{"providerId":"gw1","modelId":"m1","content":"hi"}}`)

	var seqs []int
	var types []string
	var sawRaw strings.Builder
	var term frame
	for {
		_ = ws.SetReadDeadline(time.Now().Add(15 * time.Second))
		_, raw, err := ws.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		sawRaw.Write(raw)
		var f frame
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatalf("frame not JSON: %v", err)
		}
		types = append(types, f.Type)
		if f.Type == "conversation.activity" {
			// The room-level broadcast rides the same socket —
			// unsequenced, outside the turn's ordered record.
			if f.Seq != nil {
				t.Fatalf("broadcast carried seq: %+v", f)
			}
			continue
		}
		if f.Type != "error" {
			if f.Seq == nil {
				t.Fatalf("%s frame missing seq", f.Type)
			}
			seqs = append(seqs, *f.Seq)
			if !strings.HasPrefix(f.ConversationID, "c_") || !strings.HasPrefix(f.TurnID, "t_") {
				t.Fatalf("envelope: %+v", f)
			}
			// requestId rides only opened/terminal — stream frames
			// correlate by turnId, never by requestId.
			wantReq := f.Type == "turn.opened" || f.Type == "turn.completed" || f.Type == "turn.failed"
			if (f.RequestID == "req-1") != wantReq {
				t.Fatalf("%s requestId=%q — want present=%v", f.Type, f.RequestID, wantReq)
			}
		}
		if f.Type == "turn.completed" || f.Type == "turn.failed" {
			term = f
			break
		}
	}

	want := []string{"turn.opened", "conversation.activity", "turn.delta", "turn.phase", "turn.reasoning", "turn.reasoning", "turn.reasoning", "turn.tool_call", "turn.tool_input", "turn.tool_output", "turn.steer", "turn.step_finished", "turn.completed"}
	if fmt.Sprint(types) != fmt.Sprint(want) {
		t.Fatalf("frame types %v, want %v", types, want)
	}
	for i, s := range seqs {
		if s != i {
			t.Fatalf("seq %v — want strict 0..n", seqs)
		}
	}
	// Provider content crosses exactly in arrival order; error causes do not.
	if !strings.Contains(sawRaw.String(), `"text":"hello"`) {
		t.Fatalf("delta text missing: %s", sawRaw.String())
	}
	if !strings.Contains(sawRaw.String(), `"text":"PRIVATE-CHAIN-OF-THOUGHT"`) {
		t.Fatalf("raw reasoning missing: %s", sawRaw.String())
	}
	for _, leak := range []string{"transient retry"} {
		if strings.Contains(sawRaw.String(), leak) {
			t.Fatalf("frame leaked %q", leak)
		}
	}
	p1 := strings.Index(sawRaw.String(), `"text":"OFFICIAL-SUMMARY-PART-1 "`)
	p2 := strings.Index(sawRaw.String(), `"text":"OFFICIAL-SUMMARY-PART-2"`)
	raw := strings.Index(sawRaw.String(), `"text":"PRIVATE-CHAIN-OF-THOUGHT"`)
	if raw < 0 || p1 < 0 || p2 < 0 || !(raw < p1 && p1 < p2) {
		t.Fatalf("reasoning chunks missing or out of order: %s", sawRaw.String())
	}
	if !strings.Contains(sawRaw.String(), `"callId":"call_1"`) ||
		!strings.Contains(sawRaw.String(), `"name":"read_file"`) ||
		!strings.Contains(sawRaw.String(), `"text":"{\"path\":\"/secret/x\"}"`) ||
		!strings.Contains(sawRaw.String(), `"text":"SECRET-TOOL-OUTPUT"`) ||
		!strings.Contains(sawRaw.String(), `"text":"USER-STEER-LINE"`) ||
		!strings.Contains(sawRaw.String(), `"finishReason":"stop"`) ||
		!strings.Contains(sawRaw.String(), `"totalTokens":15`) {
		t.Fatalf("expected projection fields missing: %s", sawRaw.String())
	}
	var termBody terminalPayload
	if err := json.Unmarshal(term.Payload, &termBody); err != nil {
		t.Fatal(err)
	}
	if termBody.UserMessagePersisted == nil || !*termBody.UserMessagePersisted || !termBody.ResyncRequired {
		t.Fatalf("terminal payload: %+v", termBody)
	}
}

// An agent's account of its own context window reaches the client as a
// turn.context frame — whole each time, cost only when the agent priced it.
func TestAgentContextReportBecomesAFrame(t *testing.T) {
	priced, err := valueobject.NewAgentContext(53_000, 200_000, 0.0421, "usd")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := valueobject.NewAgentContext(61_000, 200_000, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string,
		onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		onEvent(event.NewContextEvent(priced))
		onEvent(event.NewContextEvent(plain))
		onEvent(event.NewFinishedEvent(enum.FinishReasonStop, valueobject.Usage{}))
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"req-ctx","payload":{"providerId":"gw1","modelId":"m1","content":"hi"}}`)

	var payloads []string
	for {
		f := readFrame(t, ws)
		if f.Type == "turn.context" {
			payloads = append(payloads, string(f.Payload))
		}
		if f.Type == "turn.completed" || f.Type == "turn.failed" {
			break
		}
	}
	want := []string{
		`{"used":53000,"size":200000,"cost":{"amount":0.0421,"currency":"USD"}}`,
		`{"used":61000,"size":200000}`,
	}
	if fmt.Sprint(payloads) != fmt.Sprint(want) {
		t.Fatalf("turn.context payloads = %v, want %v", payloads, want)
	}
}

// What an agent says about the session, and the files it puts in its reply,
// reach the client as frames of their own: a notice carries its severity, a
// media frame a reference to the file — never its content pin.
func TestAgentNoticeAndMediaBecomeFrames(t *testing.T) {
	file, err := valueobject.NewAttachment("file:///data/uploads/u_1/chart.png", "image/png")
	if err != nil {
		t.Fatal(err)
	}
	file.SetName("chart.png")
	file.SetSHA256("0123abcd")
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string,
		onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		onEvent(event.NewNoticeEvent(enum.NoticeWarning, "Heads up", "Something to know."))
		onEvent(event.NewNoticeEvent(enum.NoticeInfo, "", "No heading."))
		onEvent(event.NewMediaEvent(file))
		onEvent(event.NewTitleEvent("An agent's title"))
		onEvent(event.NewFinishedEvent(enum.FinishReasonStop, valueobject.Usage{}))
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"req-note","payload":{"providerId":"gw1","modelId":"m1","content":"hi"}}`)

	var frames []string
	for {
		f := readFrame(t, ws)
		if f.Type == "turn.notice" || f.Type == "turn.media" {
			frames = append(frames, f.Type+" "+string(f.Payload))
		}
		if f.Type == "turn.title" {
			t.Fatal("a title crossed as a frame; it travels with the saved room")
		}
		if f.Type == "turn.completed" || f.Type == "turn.failed" {
			break
		}
	}
	want := []string{
		`turn.notice {"severity":"warning","title":"Heads up","text":"Something to know."}`,
		`turn.notice {"severity":"info","text":"No heading."}`,
		`turn.media {"mediaType":"image/png","modality":"image","uri":"file:///data/uploads/u_1/chart.png","name":"chart.png"}`,
	}
	if fmt.Sprint(frames) != fmt.Sprint(want) {
		t.Fatalf("frames = %v\nwant     %v", frames, want)
	}
}

func TestTurnSendValidation(t *testing.T) {
	h := newHub(t, stubSender{fn: func(context.Context, string, string, string, string,
		event.TurnEventHandler) (appconversation.SendResult, error) {
		return appconversation.SendResult{UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)

	cases := []struct {
		name    string
		cmd     string
		code    string
		reqEcho string // requestId echoed back on the error frame
	}{
		{"malformed json", `{"type":`, "invalid_argument", ""},
		{"two documents", `{"type":"turn.send","requestId":"r","payload":{"content":"x"}} {}`, "invalid_argument", ""},
		{"unknown field", `{"type":"turn.send","requestId":"r","bogus":1,"payload":{"content":"x"}}`, "invalid_argument", "r"},
		{"missing requestId", `{"type":"turn.send","payload":{"content":"x"}}`, "invalid_argument", ""},
		{"blank requestId", `{"type":"turn.send","requestId":"  ","payload":{"content":"x"}}`, "invalid_argument", ""},
		{"send with turnId", `{"type":"turn.send","requestId":"r","turnId":"t_1","payload":{"content":"x"}}`, "invalid_argument", "r"},
		{"send with afterSeq", `{"type":"turn.send","requestId":"r","afterSeq":3,"payload":{"content":"x"}}`, "invalid_argument", "r"},
		{"missing payload", `{"type":"turn.send","requestId":"r"}`, "invalid_argument", "r"},
		{"payload unknown field", `{"type":"turn.send","requestId":"r","payload":{"content":"x","extra":1}}`, "invalid_argument", "r"},
		{"retired recordingId field", `{"type":"turn.send","requestId":"r","payload":{"content":"x","recordingId":"rec_1"}}`, "invalid_argument", "r"},
		{"unknown environment", `{"type":"turn.send","requestId":"r","payload":{"content":"x","environment":"cloud"}}`, "invalid_argument", "r"},
		{"bad conversationId", `{"type":"turn.send","requestId":"r","conversationId":"a/b","payload":{"content":"x"}}`, "invalid_argument", "r"},
		{"dotdot conversationId", `{"type":"turn.send","requestId":"r","conversationId":"..","payload":{"content":"x"}}`, "invalid_argument", "r"},
		{"unknown command", `{"type":"convo.list","requestId":"r"}`, "invalid_argument", "r"},
		{"edit missing convId", `{"type":"turn.edit","requestId":"r","payload":{"messageId":"m_1","content":"x"}}`, "invalid_argument", "r"},
		{"edit with environment", `{"type":"turn.edit","requestId":"r","conversationId":"c_1","payload":{"messageId":"m_1","content":"x","environment":"local"}}`, "invalid_argument", "r"},
		{"edit bad msgId", `{"type":"turn.edit","requestId":"r","conversationId":"c_1","payload":{"messageId":"a/b","content":"x"}}`, "invalid_argument", "r"},
		{"edit keepAttachments negative", `{"type":"turn.edit","requestId":"r","conversationId":"c_1","payload":{"messageId":"m_1","content":"x","keepAttachments":[-1]}}`, "invalid_argument", "r"},
		{"edit keepAttachments duplicate", `{"type":"turn.edit","requestId":"r","conversationId":"c_1","payload":{"messageId":"m_1","content":"x","keepAttachments":[0,0]}}`, "invalid_argument", "r"},
		{"edit keepAttachments string", `{"type":"turn.edit","requestId":"r","conversationId":"c_1","payload":{"messageId":"m_1","content":"x","keepAttachments":["0"]}}`, "invalid_argument", "r"},
		{"edit keepAttachments float", `{"type":"turn.edit","requestId":"r","conversationId":"c_1","payload":{"messageId":"m_1","content":"x","keepAttachments":[0.5]}}`, "invalid_argument", "r"},
		{"edit empty content", `{"type":"turn.edit","requestId":"r","conversationId":"c_1","payload":{"messageId":"m_1","content":""}}`, "invalid_argument", "r"},
		{"edit blank content empty keep", `{"type":"turn.edit","requestId":"r","conversationId":"c_1","payload":{"messageId":"m_1","content":"   ","keepAttachments":[]}}`, "invalid_argument", "r"},
		{"resume missing convId", `{"type":"turn.resume","requestId":"r","payload":{}}`, "invalid_argument", "r"},
		{"resume with environment", `{"type":"turn.resume","requestId":"r","conversationId":"c_1","payload":{"environment":"local"}}`, "invalid_argument", "r"},
		{"cancel missing convId", `{"type":"turn.cancel","requestId":"r","turnId":"t_1"}`, "invalid_argument", "r"},
		{"cancel bad turnId", `{"type":"turn.cancel","requestId":"r","conversationId":"c_1","turnId":"a/b"}`, "invalid_argument", "r"},
		{"watch missing afterSeq", `{"type":"turn.watch","requestId":"r","conversationId":"c_1","turnId":"t_1"}`, "invalid_argument", "r"},
		{"watch afterSeq below floor", `{"type":"turn.watch","requestId":"r","conversationId":"c_1","turnId":"t_1","afterSeq":-2}`, "invalid_argument", "r"},
		{"literal null", `null`, "invalid_argument", ""},
		{"trailing junk", `{"type":"turn.send","requestId":"r","payload":{"content":"x"}}junk`, "invalid_argument", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sendCommand(t, ws, tc.cmd)
			f := readFrame(t, ws)
			if f.Type != "error" || f.Code != tc.code {
				t.Fatalf("got %+v, want error/%s", f, tc.code)
			}
			if f.RequestID != tc.reqEcho {
				t.Fatalf("requestId echo %q, want %q", f.RequestID, tc.reqEcho)
			}
		})
	}
}

func TestConversationIDBinding(t *testing.T) {
	var gotConv string
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string,
		_ event.TurnEventHandler) (appconversation.SendResult, error) {
		gotConv = convID
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)

	// Supplied valid id flows through untouched.
	sendCommand(t, ws, `{"type":"turn.send","requestId":"r1","conversationId":"my-room","payload":{"content":"x"}}`)
	for f := readFrame(t, ws); f.Type != "turn.completed"; f = readFrame(t, ws) {
		if f.ConversationID != "my-room" {
			t.Fatalf("conversationId not echoed: %+v", f)
		}
	}
	if gotConv != "my-room" {
		t.Fatalf("sender saw convID %q", gotConv)
	}
}

func TestTurnFailedClassification(t *testing.T) {
	cases := []struct {
		name          string
		err           error
		wantStatus    int
		wantCode      string
		wantPersisted bool
		absent        string
	}{
		{"upstream 429", apperror.FromStatus(429, "rate limited", fmt.Errorf("HTTP 429 quota")), 429, "upstream_error", true, "quota"},
		{"local queue 429", apperror.New(429, "conversation mailbox full", nil), 429, "queue_full", true, ""},
		{"bad model", apperror.New(400, "model not in catalog", fmt.Errorf("internal detail")), 400, "invalid_argument", false, "internal detail"},
		{"missing stored agent", apperror.NewCoded(400, "agent_unavailable", "conversation agent unavailable", nil), 400, "agent_unavailable", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string,
				_ event.TurnEventHandler) (appconversation.SendResult, error) {
				return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: tc.wantPersisted}, tc.err
			}})
			ws := dial(t, h)
			sendCommand(t, ws, `{"type":"turn.send","requestId":"r","payload":{"content":"x"}}`)
			var f frame
			for f = readFrame(t, ws); f.Type != "turn.failed"; f = readFrame(t, ws) {
			}
			var p terminalPayload
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				t.Fatal(err)
			}
			if p.Status != tc.wantStatus || p.Code != tc.wantCode {
				t.Fatalf("terminal %+v, want %d/%s", p, tc.wantStatus, tc.wantCode)
			}
			if p.UserMessagePersisted == nil || *p.UserMessagePersisted != tc.wantPersisted || !p.ResyncRequired {
				t.Fatalf("terminal payload: %+v", p)
			}
			if tc.absent != "" && strings.Contains(p.Message, tc.absent) {
				t.Fatalf("cause leaked into message: %q", p.Message)
			}
		})
	}
}

// Empty content is not an envelope error on send — the turn is admitted
// and the use case's 400 lands as turn.failed/invalid_argument (the app
// owns the submittable rule). turn.edit's empty body is different: with
// no kept files and no uploads it is a decode rejection, covered below.
func TestEmptyContentRunsAsFailedTurn(t *testing.T) {
	bad := apperror.New(400, "empty message", fmt.Errorf("no content"))
	h := newHub(t, stubSender{
		fn: func(_ context.Context, convID, _, _, _ string,
			_ event.TurnEventHandler) (appconversation.SendResult, error) {
			return appconversation.SendResult{ConversationID: convID}, bad
		},
		efn: func(_ context.Context, _, _, _, _ string, _ valueobject.UserInput, _ *[]int, _ appjob.SendOptions, _ event.TurnEventHandler) error {
			return bad
		},
	})
	ws := dial(t, h)

	for _, cmd := range []string{
		`{"type":"turn.send","requestId":"r","payload":{"content":""}}`,
		`{"type":"turn.send","requestId":"r","payload":{"content":"   "}}`,
	} {
		sendCommand(t, ws, cmd)
		var f frame
		for f = readFrame(t, ws); f.Type != "turn.failed"; f = readFrame(t, ws) {
			if f.Type == "error" {
				t.Fatalf("empty content must run as a failed turn, got sync error: %+v", f)
			}
		}
		var p terminalPayload
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			t.Fatal(err)
		}
		if p.Status != 400 || p.Code != "invalid_argument" {
			t.Fatalf("terminal %+v, want 400/invalid_argument", p)
		}
	}
}

func TestQueueFullAdmission(t *testing.T) {
	release := make(chan struct{})
	var started sync.WaitGroup
	h := newHub(t, stubSender{fn: func(ctx context.Context, _ string, _, _, _ string,
		_ event.TurnEventHandler) (appconversation.SendResult, error) {
		started.Done()
		select {
		case <-release:
			return appconversation.SendResult{UserMessagePersisted: true}, nil
		case <-ctx.Done():
			return appconversation.SendResult{}, apperror.New(408, "send canceled", ctx.Err())
		}
	}})
	ws := dial(t, h)
	started.Add(maxActiveTurns)

	for i := range maxActiveTurns {
		sendCommand(t, ws, fmt.Sprintf(`{"type":"turn.send","requestId":"a-%d","payload":{"content":"x"}}`, i))
	}
	// All admitted: each emits opened. Wait for the workers to be live
	// before testing the 33rd, so the bound is exercised deterministically.
	for i := range maxActiveTurns {
		if f := readFrame(t, ws); f.Type != "turn.opened" {
			t.Fatalf("admission %d: %+v", i, f)
		}
	}
	started.Wait()
	sendCommand(t, ws, `{"type":"turn.send","requestId":"over","payload":{"content":"x"}}`)
	f := readFrame(t, ws)
	if f.Type != "error" || f.Code != "queue_full" || f.RequestID != "over" {
		t.Fatalf("got %+v, want queue_full rejection", f)
	}
	close(release)
	// Drain the terminal frames so the deferred Shutdown sees a quiet hub.
	for i := range maxActiveTurns {
		if f := readFrame(t, ws); f.Type != "turn.completed" {
			t.Fatalf("terminal %d: %+v", i, f)
		}
	}
}

func TestDisconnectDoesNotCancelTurn(t *testing.T) {
	started := make(chan context.Context, 1)
	done := make(chan struct{})
	h := newHub(t, stubSender{fn: func(ctx context.Context, _ string, _, _, _ string,
		_ event.TurnEventHandler) (appconversation.SendResult, error) {
		started <- ctx
		<-done
		return appconversation.SendResult{UserMessagePersisted: true}, nil
	}})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		h.Attach(ws)
	}))
	defer srv.Close()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	sendCommand(t, ws, `{"type":"turn.send","requestId":"r","payload":{"content":"x"}}`)
	var sendCtx context.Context
	select {
	case sendCtx = <-started:
	case <-time.After(15 * time.Second):
		t.Fatal("send never started")
	}
	ws.Close() // owner socket drops mid-turn
	time.Sleep(50 * time.Millisecond)
	select {
	case <-sendCtx.Done():
		t.Fatal("socket disconnect canceled the turn")
	default:
	}
	close(done)
	// The turn completes on the journal even with no subscriber.
	deadline := time.Now().Add(15 * time.Second)
	for {
		h.mu.Lock()
		var term bool
		for _, tr := range h.turns {
			term = term || tr.terminal
		}
		live := len(h.turns)
		h.mu.Unlock()
		if term || live == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("turn never completed after socket close")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestShutdownTerminalPreservesReceipt(t *testing.T) {
	release := make(chan struct{})
	h := newHub(t, stubSender{fn: func(ctx context.Context, convID string, _, _, _ string,
		_ event.TurnEventHandler) (appconversation.SendResult, error) {
		select {
		case <-release:
			return appconversation.SendResult{ConversationID: convID}, nil
		case <-ctx.Done():
			// User line already committed before shutdown canceled us —
			// the terminal must carry that receipt, not a fabricated one.
			return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true},
				apperror.New(408, "send canceled", ctx.Err())
		}
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"r","payload":{"content":"x"}}`)
	if f := readFrame(t, ws); f.Type != "turn.opened" {
		t.Fatalf("%+v", f)
	}
	go h.Shutdown()
	var f frame
	for f = readFrame(t, ws); f.Type != "turn.failed"; f = readFrame(t, ws) {
	}
	var p terminalPayload
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.Status != 503 || p.Code != "unavailable" {
		t.Fatalf("shutdown terminal %+v, want 503/unavailable", p)
	}
	if p.UserMessagePersisted == nil || !*p.UserMessagePersisted {
		t.Fatal("shutdown terminal dropped the real persistence receipt")
	}
	if !p.ResyncRequired {
		t.Fatal("shutdown terminal must mark resyncRequired")
	}
}

// h.shutting rewrites ANY turn error to "503 server shutting down" — a
// send that returns a genuine provider failure while shutdown is in
// progress is misclassified as a shutdown casualty. The 503 belongs to
// turns the shutdown actually killed; a real error keeps its own
// classification.
func TestShutdownDoesNotRewriteGenuineTurnError(t *testing.T) {
	release := make(chan struct{})
	h := newHub(t, stubSender{fn: func(ctx context.Context, convID string, _, _, _ string,
		_ event.TurnEventHandler) (appconversation.SendResult, error) {
		<-release // the provider call already failed; the send reports it
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true},
			apperror.New(http.StatusBadGateway, "upstream broke", errors.New("provider 502"))
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"r","payload":{"content":"x"}}`)
	if f := readFrame(t, ws); f.Type != "turn.opened" {
		t.Fatalf("%+v", f)
	}
	go h.Shutdown()
	for deadline := time.Now().Add(10 * time.Second); ; {
		h.mu.Lock()
		shutting := h.shutting
		h.mu.Unlock()
		if shutting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("shutdown flag never set")
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	var f frame
	for f = readFrame(t, ws); f.Type != "turn.failed"; f = readFrame(t, ws) {
	}
	var p terminalPayload
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.Code == "unavailable" {
		t.Fatalf("genuine provider error rewritten as shutdown casualty: %+v", p)
	}
}

func TestShutdownNoFalseTerminalOnTimeout(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	var returned sync.WaitGroup
	returned.Add(1)
	h := newHub(t, stubSender{fn: func(ctx context.Context, convID string, _, _, _ string,
		_ event.TurnEventHandler) (appconversation.SendResult, error) {
		defer returned.Done()
		<-release // ignores cancellation until released
		return appconversation.SendResult{ConversationID: convID}, nil
	}})
	h.turnGrace = 100 * time.Millisecond
	h.drainGrace = 100 * time.Millisecond
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"r","payload":{"content":"x"}}`)
	if f := readFrame(t, ws); f.Type != "turn.opened" {
		t.Fatalf("%+v", f)
	}
	start := time.Now()
	h.Shutdown()
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("shutdown blocked %v on a stuck turn", elapsed)
	}
	// Socket is dead; whatever arrives next is the close handshake, and
	// no terminal was fabricated for the still-running send.
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		_, raw, err := ws.ReadMessage()
		if err != nil {
			return
		}
		var f frame
		if json.Unmarshal(raw, &f) == nil && (f.Type == "turn.completed" || f.Type == "turn.failed") {
			t.Fatalf("terminal emitted for a turn that never returned: %s", raw)
		}
	}
}

func TestDeltaChunkingUTF8(t *testing.T) {
	// Chunks must stay within the byte bound and never split a rune.
	big := strings.Repeat("a", outboundChunkBytes) + strings.Repeat("世", 12000) // 36KiB of multibyte
	h := newHub(t, stubSender{fn: func(_ context.Context, _ string, _, _, _ string,
		onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		onEvent(event.NewDeltaEvent(big))
		return appconversation.SendResult{UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"r","payload":{"content":"x"}}`)

	var got strings.Builder
	for {
		f := readFrame(t, ws)
		if f.Type == "turn.completed" {
			break
		}
		if f.Type != "turn.delta" {
			continue
		}
		var p deltaPayload
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			t.Fatal(err)
		}
		if len(p.Text) > outboundChunkBytes {
			t.Fatalf("delta chunk %d bytes exceeds bound", len(p.Text))
		}
		if !utf8.ValidString(p.Text) {
			t.Fatal("delta chunk split a UTF-8 sequence")
		}
		got.WriteString(p.Text)
	}
	if got.String() != big {
		t.Fatalf("reassembled text differs: %d vs %d bytes", got.Len(), len(big))
	}
}

func TestSplitDelta(t *testing.T) {
	if got := splitDelta("", 8); len(got) != 0 {
		t.Fatalf("empty split: %v", got)
	}
	if got := splitDelta("abc", 8); len(got) != 1 || got[0] != "abc" {
		t.Fatalf("small split: %v", got)
	}
	// A rune straddling the boundary backs the cut off, not splits it.
	got := splitDelta("ab世界cd", 4)
	if fmt.Sprint(got) != fmt.Sprint([]string{"ab", "世", "界c", "d"}) {
		t.Fatalf("utf8 boundary split: %q", got)
	}
}

func TestSplitDeltaMalformedBytesStayBounded(t *testing.T) {
	// Tool output can be arbitrary bytes. Splitting must remain bounded
	// and must not rescan the whole prefix for every invalid byte.
	bad := string([]byte{0xff}) + strings.Repeat("a", outboundChunkBytes)
	chunks := splitDelta(bad, outboundChunkBytes)
	if len(chunks) != 2 || len(chunks[0]) != outboundChunkBytes {
		t.Fatalf("malformed split: %d chunks, first=%d", len(chunks), len(chunks[0]))
	}
	if strings.Join(chunks, "") != bad {
		t.Fatal("malformed split did not preserve content")
	}
}

func TestSlowSubscriberNeverStallsTurn(t *testing.T) {
	var done sync.WaitGroup
	done.Add(1)
	h := newHub(t, stubSender{fn: func(_ context.Context, _ string, _, _, _ string,
		onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		defer done.Done()
		for range outboundQueueCap * 3 {
			onEvent(event.NewDeltaEvent(strings.Repeat("x", 100)))
		}
		return appconversation.SendResult{UserMessagePersisted: true}, nil
	}})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		h.Attach(ws)
	}))
	defer srv.Close()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	sendCommand(t, ws, `{"type":"turn.send","requestId":"r","payload":{"content":"x"}}`)
	// Never read: the client is wedged. The turn must still complete —
	// the enqueue path kills the socket instead of blocking the sender.
	waitCh := make(chan struct{})
	go func() { done.Wait(); close(waitCh) }()
	select {
	case <-waitCh:
	case <-time.After(10 * time.Second):
		t.Fatal("turn stalled behind a dead subscriber")
	}
}

func TestOversizedInboundFrame(t *testing.T) {
	h := newHub(t, stubSender{fn: func(context.Context, string, string, string, string,
		event.TurnEventHandler) (appconversation.SendResult, error) {
		return appconversation.SendResult{UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)
	// 64KiB+1 — the server read limit closes the socket (1009).
	if err := ws.WriteMessage(websocket.TextMessage, make([]byte, maxInboundFrameBytes+1)); err != nil {
		t.Fatal(err)
	}
	_ = ws.SetReadDeadline(time.Now().Add(15 * time.Second))
	_, _, err := ws.ReadMessage()
	if err == nil {
		t.Fatal("oversized frame should terminate the socket")
	}
}

func TestBinaryFrameRejected(t *testing.T) {
	h := newHub(t, stubSender{fn: func(context.Context, string, string, string, string,
		event.TurnEventHandler) (appconversation.SendResult, error) {
		return appconversation.SendResult{UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)
	if err := ws.WriteMessage(websocket.BinaryMessage, []byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	// Binary is answered by an error frame then the socket closes.
	var sawErr bool
	_ = ws.SetReadDeadline(time.Now().Add(15 * time.Second))
	for {
		_, raw, err := ws.ReadMessage()
		if err != nil {
			break
		}
		var f frame
		if json.Unmarshal(raw, &f) == nil && f.Type == "error" {
			sawErr = true
		}
	}
	if !sawErr {
		t.Fatal("binary frame should answer an error before close")
	}
}

func TestNoPostTerminalStream(t *testing.T) {
	var mu sync.Mutex
	var handler event.TurnEventHandler
	h := newHub(t, stubSender{fn: func(_ context.Context, _ string, _, _, _ string,
		onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		mu.Lock()
		handler = onEvent
		mu.Unlock()
		return appconversation.SendResult{UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"r","payload":{"content":"x"}}`)
	var last frame
	for last = readFrame(t, ws); last.Type != "turn.completed"; last = readFrame(t, ws) {
	}
	// A late event after the terminal must not reach the socket. The
	// room-activity broadcast is the one legitimate follower — it is
	// not turn stream data.
	mu.Lock()
	if handler != nil {
		handler(event.NewDeltaEvent("late"))
	}
	mu.Unlock()
	_ = ws.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	for {
		_, raw, err := ws.ReadMessage()
		if err != nil {
			return
		}
		var f frame
		if json.Unmarshal(raw, &f) != nil || f.Type != "conversation.activity" {
			t.Fatalf("post-terminal stream frame arrived: %s", raw)
		}
	}
}

func TestActiveTurnOldestLive(t *testing.T) {
	release := make(chan struct{})
	h := newHub(t, stubSender{fn: func(ctx context.Context, id, _, _, _ string, _ event.TurnEventHandler) (appconversation.SendResult, error) {
		select {
		case <-release:
			return appconversation.SendResult{ConversationID: id, UserMessagePersisted: true}, nil
		case <-ctx.Done():
			return appconversation.SendResult{}, ctx.Err()
		}
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"r1","conversationId":"c_room","payload":{"content":"one"}}`)
	first := readFrame(t, ws)
	if first.Type != "turn.opened" {
		t.Fatalf("first: %+v", first)
	}
	sendCommand(t, ws, `{"type":"turn.send","requestId":"r2","conversationId":"c_room","payload":{"content":"two"}}`)
	second := readFrame(t, ws)
	if second.Type != "turn.opened" {
		t.Fatalf("second: %+v", second)
	}
	id, kind, ok := h.ActiveTurn("c_room")
	if !ok || id != first.TurnID || kind != "send" {
		t.Fatalf("active = %q %q %v, want %s send", id, kind, ok, first.TurnID)
	}
	if _, _, other := h.ActiveTurn("c_other"); other {
		t.Fatal("other room reported a turn")
	}
	close(release)
	got := 0
	for got < 2 {
		f := readFrame(t, ws)
		if f.Type == "turn.completed" {
			got++
			continue
		}
		if f.Type == "turn.failed" || f.Type == "error" {
			t.Fatalf("terminal: %+v", f)
		}
	}
	if _, _, still := h.ActiveTurn("c_room"); still {
		t.Fatal("finished turn still reported")
	}
}

func TestActiveTurnEditKind(t *testing.T) {
	release := make(chan struct{})
	h := newHub(t, stubSender{
		fn: func(context.Context, string, string, string, string, event.TurnEventHandler) (appconversation.SendResult, error) {
			return appconversation.SendResult{UserMessagePersisted: true}, nil
		},
		efn: func(ctx context.Context, _, _, _, _ string, _ valueobject.UserInput, _ *[]int, _ appjob.SendOptions, _ event.TurnEventHandler) error {
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.edit","requestId":"e","conversationId":"c_room","payload":{"messageId":"m_1","content":"rewritten"}}`)
	opened := readFrame(t, ws)
	if opened.Type != "turn.opened" {
		t.Fatalf("opened: %+v", opened)
	}
	id, kind, ok := h.ActiveTurn("c_room")
	if !ok || id != opened.TurnID || kind != "edit" {
		t.Fatalf("active = %q %q %v, want %s edit", id, kind, ok, opened.TurnID)
	}
	close(release)
	if f := readFrame(t, ws); f.Type != "turn.completed" {
		t.Fatalf("terminal: %+v", f)
	}
}

// ActiveTurnStartedAt answers the admission stamp of the live turn
// ActiveTurn named — the detail projection's elapsed-time fact. It is a
// lookup by id, so a wrong room, an unknown id, or a finished turn all
// answer false rather than guessing.
func TestActiveTurnStartedAt(t *testing.T) {
	release := make(chan struct{})
	h := newHub(t, stubSender{fn: func(ctx context.Context, _, _, _, _ string, _ event.TurnEventHandler) (appconversation.SendResult, error) {
		select {
		case <-release:
			return appconversation.SendResult{ConversationID: "c_room", UserMessagePersisted: true}, nil
		case <-ctx.Done():
			return appconversation.SendResult{}, ctx.Err()
		}
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"r","conversationId":"c_room","payload":{"content":"x"}}`)
	opened := readFrame(t, ws)
	if opened.Type != "turn.opened" {
		t.Fatalf("opened: %+v", opened)
	}
	started, ok := h.ActiveTurnStartedAt("c_room", opened.TurnID)
	if !ok || started.IsZero() {
		t.Fatalf("started = %v %v, want the admission stamp", started, ok)
	}
	if _, other := h.ActiveTurnStartedAt("c_other", opened.TurnID); other {
		t.Fatal("another room's turn id answered a start")
	}
	if _, unknown := h.ActiveTurnStartedAt("c_room", "t_unknown"); unknown {
		t.Fatal("an unknown turn id answered a start")
	}
	close(release)
	if f := readFrame(t, ws); f.Type != "turn.completed" {
		t.Fatalf("terminal: %+v", f)
	}
	if _, gone := h.ActiveTurnStartedAt("c_room", opened.TurnID); gone {
		t.Fatal("a finished turn still answered a start")
	}
}

// assertActivity validates one conversation.activity broadcast: the
// envelope names the room and turn, the payload reports the edge and
// the opening command's requestId — and nothing sequenced or
// command-correlated leaks (no seq, no top-level requestId).
func assertActivity(t *testing.T, f frame, state, kind, requestID string, opened frame) {
	t.Helper()
	if f.Type != "conversation.activity" {
		t.Fatalf("activity frame: %+v", f)
	}
	if f.Seq != nil {
		t.Fatalf("broadcast must be unsequenced: %+v", f)
	}
	if f.RequestID != "" {
		t.Fatalf("top-level requestId must stay off the broadcast: %+v", f)
	}
	if f.ConversationID != opened.ConversationID || f.TurnID != opened.TurnID {
		t.Fatalf("activity envelope %+v, want conv=%s turn=%s",
			f, opened.ConversationID, opened.TurnID)
	}
	var p activityPayload
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.State != state || p.Kind != kind || p.RequestID != requestID {
		t.Fatalf("activity payload %+v, want %s/%s/%s", p, state, kind, requestID)
	}
}

// The room-activity notice fans out to every socket on the turn's open
// and terminal edges — never journaled, never seq-numbered — so a tab
// that never opened or watched the room still learns it is live.
func TestActivityBroadcast(t *testing.T) {
	release := make(chan struct{})
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string,
		onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		<-release
		onEvent(event.NewDeltaEvent("x"))
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
	}})
	owner := dial(t, h)
	observer := dial(t, h)

	sendCommand(t, owner, `{"type":"turn.send","requestId":"req-send","payload":{"content":"hi"}}`)
	opened := readAnyFrame(t, owner)
	if opened.Type != "turn.opened" || opened.Seq == nil || *opened.Seq != 0 {
		t.Fatalf("opened: %+v", opened)
	}
	// The issuing socket hears its own notice right after seq 0 — the
	// payload's requestId is how it tells the echo from foreign work.
	assertActivity(t, readAnyFrame(t, owner), "opened", "send", "req-send", opened)
	// A socket that never touched the command hears the same notice.
	assertActivity(t, readAnyFrame(t, observer), "opened", "send", "req-send", opened)

	// The notice is not journaled: a watcher replaying the whole
	// journal sees turn frames only — a replayed broadcast must never
	// come back.
	late := dial(t, h)
	sendCommand(t, late, fmt.Sprintf(`{"type":"turn.watch","requestId":"w","conversationId":%q,"turnId":%q,"afterSeq":-1}`,
		opened.ConversationID, opened.TurnID))
	f := readAnyFrame(t, late)
	if f.Type != "turn.opened" || f.Seq == nil || *f.Seq != 0 {
		t.Fatalf("replay: %+v", f)
	}
	close(release)
	// The first stream frame after the broadcast still owns seq 1 —
	// the notice consumed no turn sequence.
	f = readAnyFrame(t, late)
	if f.Type != "turn.delta" || f.Seq == nil || *f.Seq != 1 {
		t.Fatalf("post-broadcast seq: %+v", f)
	}
	// The terminal mirrors into a "completed" notice — after the
	// journaled terminal on every socket, watcher or not.
	f = readAnyFrame(t, late)
	if f.Type != "turn.completed" {
		t.Fatalf("terminal: %+v", f)
	}
	assertActivity(t, readAnyFrame(t, late), "completed", "send", "req-send", opened)
	assertActivity(t, readAnyFrame(t, observer), "completed", "send", "req-send", opened)
}

// The terminal promise is exactly one frame — a provider error body
// that exceeds maxFrameBytes still delivers it: the message clips, the
// frame marshals, subscribers see the verdict. The stored outcome is
// clipped the same way, so a gapped turn.watch replays it inside
// resync_required instead of answering with silence.
func TestOversizedTerminalStillReachesClient(t *testing.T) {
	huge := strings.Repeat("x", maxFrameBytes) // 1 MiB public message → clipped
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string,
		_ event.TurnEventHandler) (appconversation.SendResult, error) {
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true},
			apperror.New(500, huge, nil)
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"r","payload":{"content":"x"}}`)
	opened := readFrame(t, ws)
	if opened.Type != "turn.opened" || opened.Seq == nil || *opened.Seq != 0 {
		t.Fatalf("opened %+v", opened)
	}
	// The terminal must arrive — exactly-once, even over the cap.
	f := readUntil(t, ws, "turn.failed")
	if f.Seq == nil {
		t.Fatalf("terminal must be sequenced: %+v", f)
	}
	var p struct {
		Status  int    `json:"status"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatalf("terminal payload: %v", err)
	}
	if p.Status != 500 {
		t.Fatalf("terminal status = %d, want 500", p.Status)
	}
	if len(p.Message) >= maxFrameBytes {
		t.Fatalf("terminal message = %d bytes — must clip under the frame cap", len(p.Message))
	}

	// A gapped watch answers resync_required carrying the stored —
	// already bounded — outcome.
	ws2 := dial(t, h)
	sendCommand(t, ws2, fmt.Sprintf(`{"type":"turn.watch","requestId":"w1","conversationId":%q,"turnId":%q,"afterSeq":99}`,
		opened.ConversationID, opened.TurnID))
	f = readUntil(t, ws2, "turn.resync_required")
	var rp struct {
		Turn     string `json:"turn"`
		Terminal struct {
			Status  int    `json:"status"`
			Message string `json:"message"`
		} `json:"terminal"`
	}
	if err := json.Unmarshal(f.Payload, &rp); err != nil {
		t.Fatalf("resync payload: %v", err)
	}
	if rp.Turn != "failed" || rp.Terminal.Status != 500 {
		t.Fatalf("resync outcome = %+v, want the stored failed verdict", rp)
	}
}

// A turn's opening frame stamps the server's admission clock — a
// watcher replaying it keeps the working timer on the turn's real age,
// not the moment this tab attached.
func TestOpenedCarriesStartedAt(t *testing.T) {
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string,
		_ event.TurnEventHandler) (appconversation.SendResult, error) {
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"req-1","payload":{"providerId":"gw1","modelId":"m1","content":"hi"}}`)
	f := readFrame(t, ws)
	if f.Type != "turn.opened" {
		t.Fatalf("first frame %q", f.Type)
	}
	var p struct {
		StartedAt int64 `json:"startedAt"`
	}
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.StartedAt <= 0 || p.StartedAt > time.Now().UnixMilli() {
		t.Fatalf("startedAt = %d", p.StartedAt)
	}
	for f := readFrame(t, ws); f.Type != "turn.completed"; {
	}
}

// A watcher whose window slid past the journal gets the turn's bounded
// live snapshot inside resync_required: folded parts of what streamed,
// the admission clock, and a live attach that continues the tail.
func TestWatchGapReplaysLiveSnapshot(t *testing.T) {
	flooded := make(chan struct{})
	release := make(chan struct{})
	// The flood kills the sender's slow socket by design — it must wait
	// until the test has read turn.opened, or the kill races that read.
	openedRead := make(chan struct{})
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string,
		onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		<-openedRead
		// Overrun the journal's frame bound so a late watcher gaps; the
		// flood is signalled before the block so the watch never races it.
		for range journalMaxFrames + 64 {
			onEvent(event.NewDeltaEvent("body"))
		}
		toolCall, _ := entity.NewToolCall("call_1", "exec", `{"command":"ls"}`, enum.TooltypeOrigin)
		onEvent(event.NewToolCallEvent(toolCall))
		outCall, _ := entity.NewToolCall("call_1", "exec", `{}`, enum.TooltypeOrigin)
		onEvent(event.NewToolOutputEvent(outCall, "OUTPUT"))
		close(flooded)
		<-release
		onEvent(event.NewDeltaEvent("tail"))
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"req-1","payload":{"providerId":"gw1","modelId":"m1","content":"hi"}}`)
	opened := readFrame(t, ws)
	if opened.Type != "turn.opened" {
		t.Fatalf("first frame %q", opened.Type)
	}
	close(openedRead)
	<-flooded
	// The flood may have killed the sender's slow socket; the journal —
	// not the socket — is what the watcher needs.
	ws2 := dial(t, h)
	sendCommand(t, ws2, `{"type":"turn.watch","requestId":"req-w","conversationId":"`+opened.ConversationID+`","turnId":"`+opened.TurnID+`","afterSeq":-1}`)
	f := readFrame(t, ws2)
	if f.Type != "turn.resync_required" {
		t.Fatalf("first watcher frame %q", f.Type)
	}
	var p struct {
		Turn      string `json:"turn"`
		StartedAt int64  `json:"startedAt"`
		Dropped   int    `json:"dropped"`
		Parts     []struct {
			Kind   string `json:"kind"`
			Text   string `json:"text"`
			CallID string `json:"callId"`
			Name   string `json:"name"`
			Input  string `json:"input"`
			Output string `json:"output"`
			Status string `json:"status"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.Turn != "active" || p.StartedAt <= 0 {
		t.Fatalf("resync payload %+v", p)
	}
	if p.Dropped != 0 {
		t.Fatalf("short stream dropped %d bytes", p.Dropped)
	}
	if len(p.Parts) < 2 || p.Parts[0].Kind != "text" || !strings.Contains(p.Parts[0].Text, "body") {
		t.Fatalf("snapshot parts %+v", p.Parts)
	}
	last := p.Parts[len(p.Parts)-1]
	if last.Kind != "tool" || last.CallID != "call_1" || last.Name != "exec" || last.Output != "OUTPUT" || last.Status != "streaming" {
		t.Fatalf("tool part %+v", last)
	}
	// Attached: the live tail continues where the snapshot left off.
	close(release)
	for {
		f := readFrame(t, ws2)
		if f.Type == "turn.delta" {
			var d struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal(f.Payload, &d); err != nil {
				t.Fatal(err)
			}
			if d.Text == "tail" {
				break
			}
		}
		if f.Type == "turn.completed" || f.Type == "turn.failed" {
			t.Fatalf("terminal before the tail delta: %v", f.Type)
		}
	}
}

// Past its bound the snapshot keeps the newest text and reports what it
// released — a reattached tab still sees the turn's content and knows it
// was partial.
func TestWatchGapSnapshotBound(t *testing.T) {
	flooded := make(chan struct{})
	release := make(chan struct{})
	// Same race as the snapshot test: the flood kills the sender's
	// socket, so it waits for the test's turn.opened read.
	openedRead := make(chan struct{})
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string,
		onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		<-openedRead
		onEvent(event.NewDeltaEvent("begin"))
		// One delta bigger than the document's bound, and enough frames
		// past the journal's byte bound to guarantee the gap.
		onEvent(event.NewDeltaEvent(strings.Repeat("x", 5<<20)))
		close(flooded)
		<-release
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"req-1","payload":{"providerId":"gw1","modelId":"m1","content":"hi"}}`)
	opened := readFrame(t, ws)
	close(openedRead)
	<-flooded
	ws2 := dial(t, h)
	sendCommand(t, ws2, `{"type":"turn.watch","requestId":"req-w","conversationId":"`+opened.ConversationID+`","turnId":"`+opened.TurnID+`","afterSeq":-1}`)
	f := readFrame(t, ws2)
	if f.Type != "turn.resync_required" {
		t.Fatalf("first watcher frame %q", f.Type)
	}
	var p struct {
		Turn    string `json:"turn"`
		Dropped int    `json:"dropped"`
		Parts   []struct {
			Kind   string `json:"kind"`
			Text   string `json:"text"`
			Input  string `json:"input"`
			Output string `json:"output"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.Dropped <= 0 {
		t.Fatalf("oversize stream dropped nothing: %+v", p)
	}
	held := 0
	for _, part := range p.Parts {
		held += len(part.Text) + len(part.Input) + len(part.Output)
	}
	if held > liveDocMaxBytes {
		t.Fatalf("snapshot holds %d bytes over its bound", held)
	}
	// The newest content survives the trim: the tail is intact even
	// though the head left.
	if got := p.Parts[len(p.Parts)-1].Text; !strings.HasSuffix(got, strings.Repeat("x", 16)) {
		t.Fatalf("snapshot lost the tail: %d bytes", len(got))
	}
	close(release)
}

// A provider turn writes one message per finished step, so the content the
// document's bound releases first is already in the record. A reattached tab
// reads it from history, and the snapshot must not claim it is unavailable —
// only the unpersisted tail is partial recovery.
func TestWatchGapSnapshotDoesNotClaimPersistedContentLost(t *testing.T) {
	flooded := make(chan struct{})
	release := make(chan struct{})
	openedRead := make(chan struct{})
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string,
		onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		<-openedRead
		// Two finished steps, each over half the document's bound, then a
		// short unpersisted tail: the bound releases the first step, which
		// the record already holds. The frames also pass the replay budget,
		// so the watch is answered with the snapshot.
		for _, step := range []string{"a", "b"} {
			for range 40 {
				onEvent(event.NewDeltaEvent(strings.Repeat(step, 6<<10)))
			}
			onEvent(event.NewFinishedEvent(enum.FinishReasonStop, valueobject.Usage{}))
		}
		onEvent(event.NewDeltaEvent("tail"))
		close(flooded)
		<-release
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"req-1","payload":{"providerId":"gw1","modelId":"m1","content":"hi"}}`)
	opened := readFrame(t, ws)
	close(openedRead)
	<-flooded
	ws2 := dial(t, h)
	sendCommand(t, ws2, `{"type":"turn.watch","requestId":"req-w","conversationId":"`+opened.ConversationID+`","turnId":"`+opened.TurnID+`","afterSeq":-1}`)
	f := readFrame(t, ws2)
	if f.Type != "turn.resync_required" {
		t.Fatalf("first watcher frame %q, want the bounded snapshot", f.Type)
	}
	var p struct {
		Turn    string `json:"turn"`
		Dropped int    `json:"dropped"`
		Parts   []struct {
			Kind string `json:"kind"`
			Text string `json:"text"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.Dropped != 0 {
		t.Fatalf("snapshot dropped = %d, want 0 — the released step is in the record", p.Dropped)
	}
	// The bound still held: the snapshot is at the document's bound, not the
	// whole stream, and the newest content is intact.
	held := 0
	for _, part := range p.Parts {
		held += len(part.Text)
	}
	if held != liveDocMaxBytes {
		t.Fatalf("snapshot holds %d bytes, want the document's bound %d", held, liveDocMaxBytes)
	}
	if got := p.Parts[len(p.Parts)-1].Text; !strings.HasSuffix(got, "tail") {
		t.Fatalf("snapshot lost the tail: %q", got)
	}
	close(release)
}

// Card payloads — plan entries, approval options, elicitation schemas —
// sit outside the document's text accounting, so the snapshot's
// marshaled size is the last bound: oversize cards drop from the oldest
// edge and are counted.
func TestBoundSnapshotDropsOversizeCards(t *testing.T) {
	p := resyncPayload{Parts: []*livePart{
		{Kind: "elicitation", Request: elicitationPayload{ID: "e1", Message: strings.Repeat("m", 1<<20)}},
		{Kind: "approval", Request: approvalPayload{ID: "a1", Title: strings.Repeat("t", 1<<20)}},
		{Kind: "text", Text: "tail"},
	}}
	boundSnapshot(&p, 0)
	if p.Dropped <= 0 {
		t.Fatalf("oversize cards dropped nothing: %+v", p)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) >= maxFrameBytes {
		t.Fatalf("snapshot still oversize: %d bytes", len(raw))
	}
	if len(p.Parts) == 0 || p.Parts[len(p.Parts)-1].Kind != "text" || p.Parts[len(p.Parts)-1].Text != "tail" {
		t.Fatalf("snapshot lost the tail: %+v", p.Parts)
	}
}

// A replay window deeper than one socket's burst budget is answered
// with the bounded resync snapshot — not a hundred-frame dump that
// kills the watcher mid-replay. The socket stays alive and subscribed:
// the next live delta still crosses on it.
func TestWatchBurstAnswersResync(t *testing.T) {
	bursted := make(chan struct{})
	release := make(chan struct{})
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string,
		onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		// More journaled frames than one replay may enqueue, but under
		// the journal's truncation bound — a burst, not a gap.
		for range replayBurst + 16 {
			onEvent(event.NewDeltaEvent("body"))
		}
		close(bursted)
		<-release
		onEvent(event.NewDeltaEvent("tail"))
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"req-1","payload":{"content":"hi"}}`)
	opened := readFrame(t, ws)
	if opened.Type != "turn.opened" {
		t.Fatalf("first frame %q", opened.Type)
	}
	<-bursted
	ws2 := dial(t, h)
	sendCommand(t, ws2, `{"type":"turn.watch","requestId":"req-w","conversationId":"`+opened.ConversationID+`","turnId":"`+opened.TurnID+`","afterSeq":-1}`)
	f := readFrame(t, ws2)
	if f.Type != "turn.resync_required" || f.RequestID != "req-w" {
		t.Fatalf("burst watch first frame %q — want resync_required", f.Type)
	}
	var p struct {
		Turn  string `json:"turn"`
		Parts []struct {
			Kind string `json:"kind"`
			Text string `json:"text"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.Turn != "active" || len(p.Parts) == 0 {
		t.Fatalf("resync payload %+v — want an active snapshot", p)
	}
	// Subscribed still: the next live delta crosses on this socket —
	// proof the resync answer did not cost the watcher its connection.
	close(release)
	for {
		f = readFrame(t, ws2)
		if f.Type == "turn.delta" {
			var d struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal(f.Payload, &d); err != nil {
				t.Fatal(err)
			}
			if d.Text == "tail" {
				break
			}
		}
		if f.Type == "turn.completed" || f.Type == "turn.failed" {
			t.Fatalf("terminal before the tail delta: %v", f.Type)
		}
	}
}

// A shallow window still replays the journaled tail frame-for-frame —
// resync is the answer only for windows a socket cannot absorb at once.
func TestWatchTailStillReplays(t *testing.T) {
	release := make(chan struct{})
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string,
		onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		onEvent(event.NewDeltaEvent("one"))
		onEvent(event.NewDeltaEvent("two"))
		<-release
		onEvent(event.NewDeltaEvent("tail"))
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"req-1","payload":{"content":"hi"}}`)
	opened := readFrame(t, ws)
	if opened.Type != "turn.opened" {
		t.Fatalf("first frame %q", opened.Type)
	}
	// Read the two journaled deltas on the sender — once delivered they
	// are retained, so the watcher's replay window is deterministic.
	for seq := 1; seq <= 2; seq++ {
		f := readFrame(t, ws)
		if f.Type != "turn.delta" || f.Seq == nil || *f.Seq != seq {
			t.Fatalf("pre-watch frame %+v", f)
		}
	}
	ws2 := dial(t, h)
	// afterSeq=1 leaves one journaled frame ("two") plus the live tail.
	sendCommand(t, ws2, `{"type":"turn.watch","requestId":"req-w","conversationId":"`+opened.ConversationID+`","turnId":"`+opened.TurnID+`","afterSeq":1}`)
	f := readFrame(t, ws2)
	if f.Type != "turn.delta" || f.Seq == nil || *f.Seq != 2 {
		t.Fatalf("tail replay first frame %+v — want the seq-2 delta, not a resync", f)
	}
	close(release)
	for {
		f = readFrame(t, ws2)
		if f.Type == "turn.delta" {
			var d struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal(f.Payload, &d); err != nil {
				t.Fatal(err)
			}
			if d.Text == "tail" {
				break
			}
		}
		if f.Type == "turn.completed" || f.Type == "turn.failed" {
			t.Fatalf("terminal before the tail delta: %v", f.Type)
		}
	}
}

// A tab that reconnects holding every frame of a live turn reports the
// seq it last saw. There is nothing to replay and nothing to resync, so
// the watch answers no frame at all — but it must still attach: silence
// plus no subscription would strand the tab without the rest of the
// stream, the terminal included, until it reconnected again.
func TestWatchAttachesWhenTheClientIsCaughtUp(t *testing.T) {
	emit := make(chan event.TurnEvent)
	release := make(chan struct{})
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string,
		onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		for ev := range emit {
			onEvent(ev)
		}
		<-release
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
	}})
	owner := dial(t, h)
	sendCommand(t, owner, `{"type":"turn.send","requestId":"req-1","payload":{"content":"hi"}}`)
	opened := readFrame(t, owner)
	if opened.Type != "turn.opened" || opened.Seq == nil || *opened.Seq != 0 {
		t.Fatalf("opened %+v", opened)
	}
	watch := func(socket *websocket.Conn, afterSeq int) {
		t.Helper()
		sendCommand(t, socket, fmt.Sprintf(
			`{"type":"turn.watch","requestId":"req-w","conversationId":%q,"turnId":%q,"afterSeq":%d}`,
			opened.ConversationID, opened.TurnID, afterSeq))
	}
	// stream emits one delta and reads it back on the owner socket, so the
	// test knows the journal holds it before the next watch.
	stream := func(text string, seq int) {
		t.Helper()
		emit <- event.NewDeltaEvent(text)
		if f := readFrame(t, owner); f.Type != "turn.delta" || f.Seq == nil || *f.Seq != seq {
			t.Fatalf("owner frame after %q = %+v, want the seq-%d delta", text, f, seq)
		}
	}
	// attached waits for a watch to land on the turn's subscriber set —
	// the property under test, and the only point a frame can race it.
	attached := func(n int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for {
			h.mu.Lock()
			got := len(h.turns[opened.TurnID].subscribed)
			h.mu.Unlock()
			if got >= n {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("subscribers = %d after the watch, want %d — the watch answered without attaching", got, n)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	// The owner holds the turn's latest seq — a reconnecting tab's state.
	stream("first", 1)

	// Caught up: the answer is no frame, and the live stream continues.
	caughtUp := dial(t, h)
	watch(caughtUp, 1)
	attached(2)
	stream("second", 2)
	if f := readFrame(t, caughtUp); f.Type != "turn.delta" || f.Seq == nil || *f.Seq != 2 {
		t.Fatalf("caught-up watch first frame %+v, want the live seq-2 delta", f)
	}

	// One past the turn's latest seq (t.seq itself): a claim from beyond
	// the journal, answered with the snapshot. The socket must still
	// attach after it — a live turn that answered and left the tab
	// unsubscribed would strand it without the rest of the stream.
	ahead := dial(t, h)
	watch(ahead, 3)
	f := readFrame(t, ahead)
	if f.Type != "turn.resync_required" {
		t.Fatalf("ahead watch first frame %+v, want the bounded snapshot", f)
	}
	var snapshot resyncPayload
	if err := json.Unmarshal(f.Payload, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.Turn != "active" {
		t.Fatalf("ahead watch snapshot = %q, want active", snapshot.Turn)
	}
	attached(3)
	stream("third", 3)
	if f := readFrame(t, ahead); f.Type != "turn.delta" || f.Seq == nil || *f.Seq != 3 {
		t.Fatalf("ahead watch live frame %+v, want the seq-3 delta", f)
	}

	// The terminal reaches every attached socket.
	close(emit)    // no further stream frames
	close(release) // let the send finish
	lastSeq := 0
	for {
		f := readFrame(t, caughtUp)
		if f.Type == "turn.completed" {
			lastSeq = *f.Seq
			break
		}
		if f.Type == "turn.failed" || f.Type == "error" {
			t.Fatalf("terminal frame %+v", f)
		}
	}

	// A finished turn keeps its verdict on the table: a watch past its
	// last seq still answers the retained snapshot, never silence.
	late := dial(t, h)
	watch(late, lastSeq+5)
	f = readFrame(t, late)
	if f.Type != "turn.resync_required" {
		t.Fatalf("late watch frame = %+v, want resync_required", f)
	}
	var p resyncPayload
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.Turn != "completed" || p.Terminal == nil {
		t.Fatalf("late watch payload = %+v, want the retained completed verdict", p)
	}

	// A window that is genuinely behind still replays frame-for-frame —
	// the attach branch must not swallow it.
	behind := dial(t, h)
	watch(behind, 1)
	for seq := 2; seq <= lastSeq; seq++ {
		f := readFrame(t, behind)
		if f.Seq == nil || *f.Seq != seq {
			t.Fatalf("replay frame %+v, want seq %d", f, seq)
		}
	}
}

// A queued message is visible: the room's surface names how many wait, and the
// number is read from the queue when the frame is emitted — a drained queue
// reports zero instead of a count kept beside it.
func TestQueuedNoticeNamesTheWaitingCount(t *testing.T) {
	emit := make(chan event.TurnEvent, 4)
	release := make(chan struct{})
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string, onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		for ev := range emit {
			onEvent(ev)
		}
		<-release
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
	}})
	depth := 0
	h.UseQueueDepth(func(string) int { return depth })
	ws := dial(t, h)

	depth = 3
	h.QueueChanged("c_room")
	f := readFrame(t, ws)
	if f.Type != "conversation.queued" || f.ConversationID != "c_room" {
		t.Fatalf("notice = %+v, want conversation.queued for the room", f)
	}
	if f.Seq != nil {
		t.Fatalf("queued notice carries seq %v — it belongs to no turn", *f.Seq)
	}
	var p queuedPayload
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.Waiting != 3 {
		t.Fatalf("waiting = %d, want the queue depth at emit", p.Waiting)
	}

	// The queue drained: the same frame says zero, from the queue itself.
	depth = 0
	h.QueueChanged("c_room")
	f = readFrame(t, ws)
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.Waiting != 0 {
		t.Fatalf("waiting after drain = %d, want 0", p.Waiting)
	}

	// It never enters a journal: a turn's watch replay carries turn frames
	// only, so an old count cannot come back on a reattach.
	owner := dial(t, h)
	sendCommand(t, owner, `{"type":"turn.send","requestId":"q1","payload":{"content":"x"}}`)
	opened := readFrame(t, owner)
	if opened.Type != "turn.opened" {
		t.Fatalf("opened %+v", opened)
	}
	h.QueueChanged("c_room")
	depth = 3
	h.QueueChanged("c_room")
	watcher := dial(t, h)
	sendCommand(t, watcher, fmt.Sprintf(`{"type":"turn.watch","requestId":"w1","conversationId":%q,"turnId":%q,"afterSeq":-1}`,
		opened.ConversationID, opened.TurnID))
	// The live notice reaches every socket; the replay that follows carries
	// only the turn's own opened frame.
	close(emit)
	f = readFrame(t, watcher)
	for f.Type == "conversation.queued" {
		f = readFrame(t, watcher)
	}
	if f.Type != "turn.opened" || f.Seq == nil || *f.Seq != 0 {
		t.Fatalf("replay first frame = %+v, want the journaled opened frame", f)
	}
	close(release)
}

// B-110: only the opening tool_call frame carries the adapter-neutral
// subagent key family. Later frames correlate by callId and never repeat it.
func TestToolCallFrameCarriesOnlyScopedSubagentKeysOnce(t *testing.T) {
	member, err := entity.NewToolCall("member", "read_file", `{}`, enum.TooltypeDelegated)
	if err != nil {
		t.Fatal(err)
	}
	member.SetOptionalContent("acp.subagent.parent", "run-1")
	member.SetOptionalContent("gemini.thought_signature", "do-not-cross")
	ordinary, err := entity.NewToolCall("ordinary", "exec", `{}`, enum.TooltypeDelegated)
	if err != nil {
		t.Fatal(err)
	}
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string, onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		onEvent(event.NewToolCallEvent(member))
		onEvent(event.NewToolOutputEvent(member, "work"))
		onEvent(event.NewToolResultEvent(member, false))
		onEvent(event.NewToolCallEvent(ordinary))
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"keys","payload":{"providerId":"gw1","modelId":"m1","content":"hi"}}`)

	payloads := map[string][]map[string]any{}
	for {
		f := readFrame(t, ws)
		var payload map[string]any
		if len(f.Payload) > 0 {
			if err := json.Unmarshal(f.Payload, &payload); err != nil {
				t.Fatalf("%s payload: %v", f.Type, err)
			}
		}
		payloads[f.Type] = append(payloads[f.Type], payload)
		if f.Type == "turn.completed" || f.Type == "turn.failed" {
			break
		}
	}
	if len(payloads["turn.tool_call"]) != 2 {
		t.Fatalf("tool_call frames = %+v", payloads["turn.tool_call"])
	}
	memberKeys, ok := payloads["turn.tool_call"][0]["keys"].(map[string]any)
	if !ok || memberKeys["acp.subagent.parent"] != "run-1" {
		t.Fatalf("member keys = %#v", payloads["turn.tool_call"][0]["keys"])
	}
	if _, leaked := memberKeys["gemini.thought_signature"]; leaked {
		t.Fatalf("raw optionalContent crossed: %#v", memberKeys)
	}
	if _, present := payloads["turn.tool_call"][1]["keys"]; present {
		t.Fatalf("ordinary tool carried keys: %#v", payloads["turn.tool_call"][1])
	}
	for _, typ := range []string{"turn.tool_input", "turn.tool_output", "turn.tool_result"} {
		for _, payload := range payloads[typ] {
			if _, repeated := payload["keys"]; repeated {
				t.Fatalf("%s repeated keys: %#v", typ, payload)
			}
		}
	}
}

// A lifecycle fact is a second turn.tool_call for the same callId. The
// live row is the same one, input is not streamed again, and input,
// output, and result frames still carry no keys.
func TestLaterToolCallReplacesSubagentKeys(t *testing.T) {
	first, err := entity.NewToolCall("run-b", "Ran explore", `{"title":"Beta"}`, enum.TooltypeDelegated)
	if err != nil {
		t.Fatal(err)
	}
	second, err := entity.NewToolCall("run-b", "Ran explore", `{"title":"Beta"}`, enum.TooltypeDelegated)
	if err != nil {
		t.Fatal(err)
	}
	second.SetOptionalContent("acp.subagent.id", "agent-beta")
	second.SetOptionalContent("acp.subagent.profile", "explore")
	second.SetOptionalContent("acp.subagent.success", "false")
	second.SetOptionalContent("acp.subagent.extra", "nope")
	second.SetOptionalContent("cognition.ai/subagent_started", "nope")

	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string, onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		onEvent(event.NewToolCallEvent(first))
		onEvent(event.NewToolOutputEvent(first, "the report"))
		onEvent(event.NewToolResultEvent(first, false))
		onEvent(event.NewToolCallEvent(second))
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"keys","payload":{"providerId":"gw1","modelId":"m1","content":"hi"}}`)
	var calls, inputs []map[string]any
	for {
		f := readFrame(t, ws)
		var payload map[string]any
		if len(f.Payload) > 0 {
			if err := json.Unmarshal(f.Payload, &payload); err != nil {
				t.Fatalf("%s payload: %v", f.Type, err)
			}
		}
		switch f.Type {
		case "turn.tool_call":
			calls = append(calls, payload)
		case "turn.tool_input":
			inputs = append(inputs, payload)
		case "turn.tool_output", "turn.tool_result":
			if _, ok := payload["keys"]; ok {
				t.Fatalf("%s carried keys: %#v", f.Type, payload)
			}
		}
		if f.Type == "turn.completed" || f.Type == "turn.failed" {
			break
		}
	}
	if len(calls) != 2 || calls[0]["callId"] != "run-b" || calls[1]["callId"] != "run-b" {
		t.Fatalf("tool_call frames = %#v", calls)
	}
	if _, ok := calls[0]["keys"]; ok {
		t.Fatalf("opening frame invented keys: %#v", calls[0])
	}
	keys, ok := calls[1]["keys"].(map[string]any)
	if !ok || keys["acp.subagent.id"] != "agent-beta" || keys["acp.subagent.profile"] != "explore" {
		t.Fatalf("replacement keys = %#v", calls[1]["keys"])
	}
	if _, ok := keys["acp.subagent.success"]; ok {
		t.Fatalf("success false crossed: %#v", keys)
	}
	if _, ok := keys["acp.subagent.extra"]; ok || keys["cognition.ai/subagent_started"] != nil {
		t.Fatalf("a key outside the family crossed: %#v", keys)
	}
	if len(inputs) != 1 {
		t.Fatalf("tool_input frames = %d, want the opening input only", len(inputs))
	}

	row := &turn{
		id: "t_keys", conversationID: "c_keys", kind: turnSend,
		live: newLiveDoc(), subscribed: map[*conn]struct{}{},
	}
	h.onEvent(row, event.NewToolCallEvent(first))
	h.onEvent(row, event.NewToolCallEvent(second))
	var tools int
	for _, p := range row.live.parts {
		if p.Kind != "tool" {
			continue
		}
		tools++
		if p.CallID != "run-b" || p.Keys["acp.subagent.id"] != "agent-beta" {
			t.Fatalf("row = %+v", p)
		}
		if strings.Count(p.Input, "Beta") != 1 {
			t.Fatalf("input was streamed again: %q", p.Input)
		}
	}
	if tools != 1 {
		t.Fatalf("tool rows = %d, want the same row", tools)
	}
}

// Plan usage belongs to no room and no turn: every socket hears the
// changed reading as an unsequenced payload-only notice.
func TestPlanUsageBroadcastsServerLevelNotice(t *testing.T) {
	h := newHub(t, stubSender{})
	ws := dial(t, h)
	h.PlanUsage(map[string]any{"kind": "agent", "id": "claude"})
	f := readFrame(t, ws)
	if f.Type != "plan.usage" || f.ConversationID != "" || f.TurnID != "" || f.Seq != nil {
		t.Fatalf("plan usage frame = %+v", f)
	}
	var payload struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	}
	if err := json.Unmarshal(f.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Kind != "agent" || payload.ID != "claude" {
		t.Fatalf("payload = %+v", payload)
	}
}

// A room change belongs to no turn: every socket hears the resource
// notice as an unsequenced payload-only frame.
func TestRoomChangedBroadcastsResourceNotice(t *testing.T) {
	h := newHub(t, stubSender{})
	ws := dial(t, h)
	h.RoomChanged("c_1")
	f := readFrame(t, ws)
	if f.Type != "resource.changed" || f.ConversationID != "" || f.TurnID != "" || f.Seq != nil {
		t.Fatalf("resource frame = %+v", f)
	}
	var payload struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	}
	if err := json.Unmarshal(f.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Kind != "conversation" || payload.ID != "c_1" {
		t.Fatalf("payload = %+v", payload)
	}
}

// A board change belongs to no room and no turn: every socket hears the
// project ticket notice as an unsequenced payload-only frame.
func TestBoardChangedBroadcastsServerLevelNotice(t *testing.T) {
	h := newHub(t, stubSender{})
	ws := dial(t, h)
	h.BoardChanged("p_1", "tk_1")
	f := readFrame(t, ws)
	if f.Type != "resource.changed" || f.ConversationID != "" || f.TurnID != "" || f.Seq != nil {
		t.Fatalf("board frame = %+v", f)
	}
	var payload struct {
		Kind      string `json:"kind"`
		ID        string `json:"id"`
		ProjectID string `json:"projectId"`
	}
	if err := json.Unmarshal(f.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Kind != "ticket" || payload.ID != "tk_1" || payload.ProjectID != "p_1" {
		t.Fatalf("payload = %+v", payload)
	}
}

// A comment edit or delete rides the same resource.changed frame with the
// targeted commentChange: an edit carries id and body — the empty string
// included — while a delete carries id and deleted instead.
func TestBoardCommentChangedBroadcastsTargetedNotice(t *testing.T) {
	h := newHub(t, stubSender{})
	ws := dial(t, h)
	// The commentChange frame carries identifiers only — the comment body
	// never leaves the server in an event.
	h.BoardCommentChanged("p_1", "tk_1", appboard.CommentChange{ID: "cm_1", Deleted: false})
	f := readFrame(t, ws)
	if f.Type != "resource.changed" || f.ConversationID != "" || f.TurnID != "" || f.Seq != nil {
		t.Fatalf("board frame = %+v", f)
	}
	var payload struct {
		Kind          string         `json:"kind"`
		ID            string         `json:"id"`
		ProjectID     string         `json:"projectId"`
		CommentChange map[string]any `json:"commentChange"`
	}
	if err := json.Unmarshal(f.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Kind != "ticket" || payload.ID != "tk_1" || payload.ProjectID != "p_1" {
		t.Fatalf("payload = %+v", payload)
	}
	change := payload.CommentChange
	if change["id"] != "cm_1" || change["deleted"] != false || len(change) != 2 {
		t.Fatalf("edit commentChange = %v", change)
	}
	if strings.Contains(string(f.Payload), "body") {
		t.Fatalf("comment body leaked into frame: %s", f.Payload)
	}

	h.BoardCommentChanged("p_1", "tk_1", appboard.CommentChange{ID: "cm_2", Deleted: true})
	f = readFrame(t, ws)
	var deleted struct {
		CommentChange map[string]any `json:"commentChange"`
	}
	if err := json.Unmarshal(f.Payload, &deleted); err != nil {
		t.Fatal(err)
	}
	change = deleted.CommentChange
	if change["id"] != "cm_2" || change["deleted"] != true || len(change) != 2 {
		t.Fatalf("delete commentChange = %v", change)
	}
	if strings.Contains(string(f.Payload), "body") {
		t.Fatalf("comment body leaked into frame: %s", f.Payload)
	}
}

// A provider change belongs to no room and no turn: every socket hears the
// provider notice as an unsequenced payload-only frame.
func TestProvidersChangedBroadcastsServerLevelNotice(t *testing.T) {
	h := newHub(t, stubSender{})
	ws := dial(t, h)
	h.ProvidersChanged("or")
	f := readFrame(t, ws)
	if f.Type != "resource.changed" || f.ConversationID != "" || f.TurnID != "" || f.Seq != nil {
		t.Fatalf("providers frame = %+v", f)
	}
	var payload struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	}
	if err := json.Unmarshal(f.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Kind != "provider" || payload.ID != "or" {
		t.Fatalf("payload = %+v", payload)
	}
}

// The queued notice carries the durable queue's own projection beside the
// worker depth — the same {waiting, held?} the room DTO renders, so a tab
// never reads two truths.
func TestQueuedNoticeCarriesDurableInputs(t *testing.T) {
	h := newHub(t, stubSender{})
	held, err := entity.NewAcceptedInput("in_held", "c_room", "gen1", "app", "", "held words", `{"kind":"send"}`, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := held.Hold(time.Now(), enum.InputHoldReasonFailed); err != nil {
		t.Fatal(err)
	}
	h.UseInputQueue(func(string) appconversation.InputQueueState {
		return appconversation.InputQueueState{Waiting: 2, Held: &held}
	})
	ws := dial(t, h)

	h.QueueChanged("c_room")
	f := readFrame(t, ws)
	if f.Type != "conversation.queued" {
		t.Fatalf("frame = %q, want conversation.queued", f.Type)
	}
	var p queuedPayload
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.Inputs == nil || p.Inputs.Waiting != 2 {
		t.Fatalf("inputs = %+v, want waiting 2", p.Inputs)
	}
	if p.Inputs.Held == nil || p.Inputs.Held.InputID != "in_held" || p.Inputs.Held.HoldReason != "failed" {
		t.Fatalf("held = %+v", p.Inputs.Held)
	}
}

// A send whose durable acceptance stayed queued — held or behind older
// records — seals as turn.queued, not a fabricated completed turn: the
// inputId names the acceptance the drain will run later.
func TestDeferredSendSealsTurnQueued(t *testing.T) {
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string, onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		return appconversation.SendResult{ConversationID: convID, Queued: true, InputID: "in_deferred"}, nil
	}})
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"q1","payload":{"content":"wait please"}}`)
	for {
		f := readFrame(t, ws)
		if f.Type == "turn.queued" {
			var p terminalPayload
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				t.Fatal(err)
			}
			if !p.Queued || p.InputID != "in_deferred" {
				t.Fatalf("queued terminal = %+v", p)
			}
			return
		}
		if f.Type == "turn.failed" || f.Type == "turn.completed" {
			t.Fatalf("deferred send sealed as %s", f.Type)
		}
	}
}

// A combo moving on reaches a watching tab as turn.switched, and a tab that
// opens later as a part of the snapshot, both naming the stored line.
func TestSwitchedReachesLiveAndLateTabs(t *testing.T) {
	seen, flooded, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	record := valueobject.BindingFallbackNotice{
		From:  valueobject.BindingEndpoint{ProviderID: "a", ModelID: "m"},
		To:    valueobject.BindingEndpoint{AgentID: "claude"},
		Combo: &valueobject.ComboSwitch{ID: "combo_1", Name: "Travel", Passed: []valueobject.ComboPass{{BindingEndpoint: valueobject.BindingEndpoint{ProviderID: "a", ModelID: "m"}, Reason: enum.ComboQuota}}},
	}
	h := newHub(t, stubSender{fn: func(_ context.Context, convID, _, _, _ string, onEvent event.TurnEventHandler) (appconversation.SendResult, error) {
		onEvent(event.NewSwitchedEvent(event.Switched{RecordID: "m_switch", Notice: record}))
		<-seen
		// Past the journal's bound, a late watcher is sent the snapshot.
		for range journalMaxFrames + 64 {
			onEvent(event.NewDeltaEvent("body"))
		}
		close(flooded)
		<-release
		return appconversation.SendResult{ConversationID: convID, UserMessagePersisted: true}, nil
	}})
	t.Cleanup(func() { close(release) })
	check := func(raw json.RawMessage) {
		t.Helper()
		var p switchedPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		if p.RecordID != "m_switch" || p.BindingFallback.To.AgentID != "claude" || p.BindingFallback.Combo == nil || p.BindingFallback.Combo.Passed[0].Reason != enum.ComboQuota {
			t.Fatalf("switched = %s", raw)
		}
	}
	ws := dial(t, h)
	sendCommand(t, ws, `{"type":"turn.send","requestId":"combo","payload":{"providerId":"combo","modelId":"combo_1","content":"hi"}}`)
	opened := readFrame(t, ws)
	live := readFrame(t, ws)
	if live.Type != "turn.switched" {
		t.Fatalf("frames %q, %q", opened.Type, live.Type)
	}
	check(live.Payload)
	close(seen)
	<-flooded

	late := dial(t, h)
	sendCommand(t, late, `{"type":"turn.watch","requestId":"w","conversationId":"`+opened.ConversationID+`","turnId":"`+opened.TurnID+`","afterSeq":-1}`)
	f := readFrame(t, late)
	var p struct {
		Parts []json.RawMessage `json:"parts"`
	}
	if err := json.Unmarshal(f.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if f.Type != "turn.resync_required" || len(p.Parts) != 2 || !strings.Contains(string(p.Parts[0]), `"kind":"switched"`) {
		t.Fatalf("snapshot = %s %s", f.Type, f.Payload)
	}
	check(p.Parts[0])
}
