package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	stdhttp "net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	httpskill "github.com/jahrulnr/nusashell/infrastructure/delivery/http/skill"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

const testAuthority = "127.0.0.1:8080"

// TestMode silences gin's debug route banners in test output; the mode
// is a test-process choice here, not a NewHandler side effect.
func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}

// --- fakes: the consumer-defined interfaces, not the apps ---

type fakeConversations struct {
	infos    []drepo.ConversationInfo
	pending  map[string]drepo.PendingSelection
	history  []entity.Message
	feedback map[string]valueobject.MessageFeedback
	tools    []valueobject.ToolSchema
	err      error
}

func (f *fakeConversations) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	for _, i := range f.infos {
		if i.ID == id {
			return i, nil
		}
	}
	return drepo.ConversationInfo{}, apperror.New(404, "conversation not found", errors.New("no row"))
}

func (f *fakeConversations) CanCompact(_ context.Context, id string) (bool, error) {
	_, err := f.Info(context.Background(), id)
	return false, err
}

func (f *fakeConversations) List(context.Context) ([]drepo.ConversationInfo, error) {
	return f.infos, f.err
}

func (f *fakeConversations) Workers(_ context.Context, parentID string) ([]drepo.ConversationInfo, error) {
	if parentID == "" {
		return nil, nil
	}
	var out []drepo.ConversationInfo
	for _, i := range f.infos {
		if i.WorkerOf == parentID {
			out = append(out, i)
		}
	}
	return out, nil
}

func (f *fakeConversations) SkillBuilds(context.Context) ([]drepo.ConversationInfo, error) {
	var out []drepo.ConversationInfo
	for _, i := range f.infos {
		if !i.Build.IsZero() {
			out = append(out, i)
		}
	}
	return out, nil
}

func (f *fakeConversations) History(_ context.Context, id string, start, end int) ([]entity.Message, error) {
	if _, err := f.Info(context.Background(), id); err != nil {
		return nil, err
	}
	if f.err != nil {
		return nil, f.err
	}
	if start > len(f.history) {
		start = len(f.history)
	}
	if end > len(f.history) {
		end = len(f.history)
	}
	return f.history[start:end], nil
}

func (f *fakeConversations) ToolSchemas(context.Context, string) ([]valueobject.ToolSchema, error) {
	return f.tools, nil
}

func (f *fakeConversations) MessageFeedbacks(_ context.Context, id string) (map[string]valueobject.MessageFeedback, error) {
	for _, i := range f.infos {
		if i.ID == id {
			return f.feedback, nil
		}
	}
	return nil, apperror.New(404, "conversation not found", errors.New("no row"))
}

// pending is what a room waits to apply on its next turn, by room id.
func (f *fakeConversations) Pending(_ context.Context, id string) (drepo.PendingSelection, bool, error) {
	sel, ok := f.pending[id]
	return sel, ok, nil
}

func (f *fakeConversations) ContextFooterStats(context.Context, string, string, string) (appconversation.ContextFooterStats, error) {
	return appconversation.ContextFooterStats{}, nil
}

type fakeProviders struct {
	infos []appprovider.ProviderInfo
}

func (f *fakeProviders) DiscoverUpstreams(context.Context, string, string) ([]dservice.Upstream, error) {
	return nil, nil
}

func (f *fakeProviders) List(context.Context) ([]appprovider.ProviderInfo, error) {
	return f.infos, nil
}

func (f *fakeProviders) Get(_ context.Context, id string) (appprovider.ProviderInfo, error) {
	for _, i := range f.infos {
		if i.ID == id {
			return i, nil
		}
	}
	return appprovider.ProviderInfo{}, apperror.New(404, "provider not found", nil)
}

type fakeSettings struct{ raw []byte }

func (f *fakeSettings) Show() ([]byte, error) { return f.raw, nil }

// --- harness ---

func newTestHandler(t *testing.T, d Deps) *stdhttp.Handler {
	t.Helper()
	if len(d.Authorities) == 0 {
		d.Authorities = []string{testAuthority}
	}
	h := stdhttp.Handler(NewHandler(d))
	return &h
}

func do(t *testing.T, h *stdhttp.Handler, method, path, host, origin string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://"+testAuthority+path, nil)
	if host != "" {
		req.Host = host
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	(*h).ServeHTTP(rec, req)
	return rec
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("response is not JSON: %v — body: %s", err, rec.Body.String())
	}
	return doc
}

// --- security envelope ---

func TestHostMismatchFailsClosed(t *testing.T) {
	h := newTestHandler(t, Deps{})
	rec := do(t, h, "GET", "/api/health", "evil.example", "")
	if rec.Code != 403 {
		t.Fatalf("want 403, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		t.Fatalf("want problem+json, got %q", ct)
	}
	doc := decodeBody(t, rec)
	if doc["code"] != "forbidden_origin" {
		t.Fatalf("want forbidden_origin, got %v", doc["code"])
	}
}

func TestUnsafeMethodsRequireExactOrigin(t *testing.T) {
	h := newTestHandler(t, Deps{})
	// No route exists for POST /api/health — the point is the guard runs
	// before routing and fails closed on Origin.
	for _, origin := range []string{"", "https://evil.example", "http://127.0.0.1:9999"} {
		rec := do(t, h, "POST", "/api/health", "", origin)
		if rec.Code != 403 {
			t.Fatalf("origin %q: want 403, got %d", origin, rec.Code)
		}
		if decodeBody(t, rec)["code"] != "forbidden_origin" {
			t.Fatalf("origin %q: want forbidden_origin problem", origin)
		}
	}
	// Exact origin passes the guard; the unhandled route answers 404.
	rec := do(t, h, "POST", "/api/health", "", "http://"+testAuthority)
	if rec.Code != 404 {
		t.Fatalf("exact origin should pass the guard, got %d", rec.Code)
	}
}

func TestGetNeedsNoOrigin(t *testing.T) {
	h := newTestHandler(t, Deps{})
	rec := do(t, h, "GET", "/api/health", "", "")
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	// No CORS headers are ever emitted.
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("CORS allow-origin must not be emitted")
	}
	// A trailing slash matches no mounted route. An /api path that matched
	// none is route_not_mounted; the detail stays the same words.
	rec = do(t, h, "GET", "/api/health/", "", "")
	if rec.Code != 404 || decodeBody(t, rec)["code"] != "route_not_mounted" || decodeBody(t, rec)["detail"] != "no such route" {
		t.Fatalf("trailing slash = %d %s, want 404 route_not_mounted", rec.Code, rec.Body.String())
	}
}

func TestUnmountedAPIPathIsRouteNotMounted(t *testing.T) {
	h := newTestHandler(t, Deps{})
	for _, path := range []string{"/api/skills", "/api/skill-changes", "/api/skill-changes/sprop_x", "/api/no-such-route"} {
		rec := do(t, h, "GET", path, "", "")
		doc := decodeBody(t, rec)
		if rec.Code != 404 || doc["code"] != "route_not_mounted" || doc["detail"] != "no such route" {
			t.Fatalf("%s = %d %v, want 404 route_not_mounted and the same detail", path, rec.Code, doc)
		}
	}
	rec := do(t, h, "GET", "/nope", "", "")
	doc := decodeBody(t, rec)
	if rec.Code != 404 || doc["code"] != "not_found" {
		t.Fatalf("a non-api miss = %d %v, want 404 not_found", rec.Code, doc["code"])
	}
}

// --- reads ---

func TestHealth(t *testing.T) {
	h := newTestHandler(t, Deps{})
	rec := do(t, h, "GET", "/api/health", "", "")
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	if doc := decodeBody(t, rec); doc["status"] != "ok" {
		t.Fatalf("want status ok, got %v", doc)
	}
}

func mkInfo(id string) drepo.ConversationInfo {
	return drepo.ConversationInfo{ID: id, Title: "t-" + id, ProviderID: "openrouter",
		ModelID: "openai/gpt-5", CreatedAt: time.Now(), UpdatedAt: time.Now(),
		MessageCount: 4, ActiveCount: 4}
}

func TestConversationListPaging(t *testing.T) {
	fc := &fakeConversations{infos: []drepo.ConversationInfo{
		mkInfo("c_1"), mkInfo("c_2"), mkInfo("c_3"), mkInfo("c_4"), mkInfo("c_5"),
	}}
	h := newTestHandler(t, Deps{Conversations: fc})

	rec := do(t, h, "GET", "/api/conversations?offset=1&limit=2", "", "")
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	doc := decodeBody(t, rec)
	data := doc["data"].([]any)
	if len(data) != 2 || data[0].(map[string]any)["id"] != "c_2" {
		t.Fatalf("unexpected page: %v", data)
	}
	page := doc["page"].(map[string]any)
	if page["offset"] != 1.0 || page["limit"] != 2.0 || page["total"] != 5.0 || page["hasMore"] != true {
		t.Fatalf("bad page meta: %v", page)
	}

	// Last page: hasMore false.
	rec = do(t, h, "GET", "/api/conversations?offset=4&limit=2", "", "")
	doc = decodeBody(t, rec)
	if doc["page"].(map[string]any)["hasMore"] != false || len(doc["data"].([]any)) != 1 {
		t.Fatalf("tail page wrong: %v", doc)
	}

	for _, q := range []string{"offset=-1", "limit=0", "limit=101", "limit=abc", "offset=x"} {
		rec = do(t, h, "GET", "/api/conversations?"+q, "", "")
		if rec.Code != 400 {
			t.Fatalf("%s: want 400, got %d", q, rec.Code)
		}
		if decodeBody(t, rec)["code"] != "invalid_argument" {
			t.Fatalf("%s: want invalid_argument", q)
		}
	}
}

type scriptedTurn struct {
	id, kind, room string
	startedAt      time.Time
}

func (s scriptedTurn) ActiveTurn(conversationID string) (string, string, bool) {
	if s.id == "" || conversationID != s.room {
		return "", "", false
	}
	return s.id, s.kind, true
}

func (s scriptedTurn) ActiveTurnStartedAt(conversationID, turnID string) (time.Time, bool) {
	if s.startedAt.IsZero() || conversationID != s.room || turnID != s.id {
		return time.Time{}, false
	}
	return s.startedAt, true
}

func TestConversationDetailActiveTurn(t *testing.T) {
	fc := &fakeConversations{infos: []drepo.ConversationInfo{mkInfo("c_1"), mkInfo("c_2")}}
	h := newTestHandler(t, Deps{
		Conversations: fc,
		LiveTurns:     scriptedTurn{id: "t_live", kind: "send", room: "c_1"},
	})
	rec := do(t, h, "GET", "/api/conversations/c_1", "", "")
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	doc := decodeBody(t, rec)
	if doc["activeTurnId"] != "t_live" || doc["activeTurnKind"] != "send" {
		t.Fatalf("detail turn: %v %v", doc["activeTurnId"], doc["activeTurnKind"])
	}
	rec = do(t, h, "GET", "/api/conversations/c_2", "", "")
	if _, ok := decodeBody(t, rec)["activeTurnId"]; ok {
		t.Fatal("idle room must omit activeTurnId")
	}
	rec = do(t, h, "GET", "/api/conversations?limit=10", "", "")
	for _, item := range decodeBody(t, rec)["data"].([]any) {
		m := item.(map[string]any)
		if m["id"] == "c_1" {
			if m["activeTurnId"] != "t_live" || m["activeTurnKind"] != "send" {
				t.Fatalf("list item for the live room must carry the turn: %v", m)
			}
		} else if _, ok := m["activeTurnId"]; ok {
			t.Fatalf("idle room's list item must omit activeTurnId: %v", m)
		}
	}
	h = newTestHandler(t, Deps{Conversations: fc})
	rec = do(t, h, "GET", "/api/conversations/c_1", "", "")
	if _, ok := decodeBody(t, rec)["activeTurnId"]; ok {
		t.Fatal("detail without a turn hub must omit activeTurnId")
	}
	rec = do(t, h, "GET", "/api/conversations?limit=10", "", "")
	for _, item := range decodeBody(t, rec)["data"].([]any) {
		if _, ok := item.(map[string]any)["activeTurnId"]; ok {
			t.Fatal("list without a turn hub must omit activeTurnId")
		}
	}
}

// activeTurnStartedAt is the detail read's elapsed-time fact for the turn
// activeTurnId names — present only there, only while the hub still holds
// the turn, and never on a list item, which pays no second lookup.
func TestConversationDetailActiveTurnStartedAt(t *testing.T) {
	fc := &fakeConversations{infos: []drepo.ConversationInfo{mkInfo("c_1"), mkInfo("c_2")}}
	started := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	h := newTestHandler(t, Deps{
		Conversations: fc,
		LiveTurns:     scriptedTurn{id: "t_live", kind: "send", room: "c_1", startedAt: started},
	})
	doc := decodeBody(t, do(t, h, "GET", "/api/conversations/c_1", "", ""))
	if doc["activeTurnId"] != "t_live" {
		t.Fatalf("detail turn: %v", doc["activeTurnId"])
	}
	got, ok := doc["activeTurnStartedAt"].(string)
	if !ok || got != started.Format(time.RFC3339) {
		t.Fatalf("activeTurnStartedAt = %v, want %s", doc["activeTurnStartedAt"], started.Format(time.RFC3339))
	}
	// A room whose turn the hub cannot date omits the field, and so does
	// every list item even for the live room.
	h = newTestHandler(t, Deps{
		Conversations: fc,
		LiveTurns:     scriptedTurn{id: "t_live", kind: "send", room: "c_1"},
	})
	if _, ok := decodeBody(t, do(t, h, "GET", "/api/conversations/c_1", "", ""))["activeTurnStartedAt"]; ok {
		t.Fatal("a turn with no admission stamp must omit activeTurnStartedAt")
	}
	h = newTestHandler(t, Deps{
		Conversations: fc,
		LiveTurns:     scriptedTurn{id: "t_live", kind: "send", room: "c_1", startedAt: started},
	})
	rec := do(t, h, "GET", "/api/conversations?limit=10", "", "")
	for _, item := range decodeBody(t, rec)["data"].([]any) {
		m := item.(map[string]any)
		if m["id"] == "c_1" {
			if m["activeTurnId"] != "t_live" {
				t.Fatalf("list item for the live room must carry the turn: %v", m)
			}
			if _, ok := m["activeTurnStartedAt"]; ok {
				t.Fatalf("list item must never carry activeTurnStartedAt: %v", m)
			}
		}
	}
}

// A tab that opens a room without ever hearing a conversation.queued frame
// still learns the depth: the read carries the worker's count. A room with
// nothing waiting stays silent, and a composition with no queue at all leaves
// the field off the wire.
// turnActive says work is executing in the room now — including a fold, which
// has no stream to watch. An idle room keeps the old wire shape.
func TestConversationRowsCarryTurnActive(t *testing.T) {
	fc := &fakeConversations{infos: []drepo.ConversationInfo{mkInfo("c_1"), mkInfo("c_2")}}
	h := newTestHandler(t, Deps{Conversations: fc, TurnActive: scriptedTurns{"c_1": true}})

	doc := decodeBody(t, do(t, h, "GET", "/api/conversations/c_1", "", ""))
	if doc["turnActive"] != true {
		t.Fatalf("detail turnActive = %v, want true while a job runs", doc["turnActive"])
	}
	if _, ok := decodeBody(t, do(t, h, "GET", "/api/conversations/c_2", "", ""))["turnActive"]; ok {
		t.Fatal("an idle room must omit turnActive")
	}
	for _, item := range decodeBody(t, do(t, h, "GET", "/api/conversations?limit=10", "", ""))["data"].([]any) {
		m := item.(map[string]any)
		switch m["id"] {
		case "c_1":
			if m["turnActive"] != true {
				t.Fatalf("list item for the busy room = %v", m)
			}
		case "c_2":
			if _, ok := m["turnActive"]; ok {
				t.Fatalf("idle room's list item must omit turnActive: %v", m)
			}
		}
	}
	// A composition without the port leaves the field off entirely.
	h = newTestHandler(t, Deps{Conversations: fc})
	if _, ok := decodeBody(t, do(t, h, "GET", "/api/conversations/c_1", "", ""))["turnActive"]; ok {
		t.Fatal("detail without a liveness port must omit turnActive")
	}
}

func TestConversationRowsCarryTheRoomsWait(t *testing.T) {
	fc := &fakeConversations{infos: []drepo.ConversationInfo{mkInfo("c_1"), mkInfo("c_2")}}
	h := newTestHandler(t, Deps{Conversations: fc, Queue: scriptedQueue{"c_1": 2}})

	doc := decodeBody(t, do(t, h, "GET", "/api/conversations/c_1", "", ""))
	if doc["waiting"] != float64(2) {
		t.Fatalf("detail waiting = %v, want the worker's 2", doc["waiting"])
	}
	if _, ok := decodeBody(t, do(t, h, "GET", "/api/conversations/c_2", "", ""))["waiting"]; ok {
		t.Fatal("a room with an empty queue must omit waiting")
	}
	// The list is the sidebar read — and the reconnect path, where a tab
	// never saw the frame that would have told it.
	for _, item := range decodeBody(t, do(t, h, "GET", "/api/conversations?limit=10", "", ""))["data"].([]any) {
		m := item.(map[string]any)
		switch m["id"] {
		case "c_1":
			if m["waiting"] != float64(2) {
				t.Fatalf("list item for the waiting room = %v", m)
			}
		case "c_2":
			if _, ok := m["waiting"]; ok {
				t.Fatalf("idle room's list item must omit waiting: %v", m)
			}
		}
	}
	h = newTestHandler(t, Deps{Conversations: fc})
	if _, ok := decodeBody(t, do(t, h, "GET", "/api/conversations/c_1", "", ""))["waiting"]; ok {
		t.Fatal("detail without a queue must omit waiting")
	}
	for _, item := range decodeBody(t, do(t, h, "GET", "/api/conversations?limit=10", "", ""))["data"].([]any) {
		if _, ok := item.(map[string]any)["waiting"]; ok {
			t.Fatal("list without a queue must omit waiting")
		}
	}
}

// scriptedTurns answers which rooms are executing work, by room id.
type scriptedTurns map[string]bool

func (s scriptedTurns) TurnActive(convID string) bool { return s[convID] }

func (s scriptedTurns) Compacting(string) bool { return false }

type scriptedQueue map[string]int

func (q scriptedQueue) QueueDepth(convID string) int { return q[convID] }

func TestConversationDetail404(t *testing.T) {
	h := newTestHandler(t, Deps{Conversations: &fakeConversations{}})
	rec := do(t, h, "GET", "/api/conversations/c_missing", "", "")
	if rec.Code != 404 {
		t.Fatalf("want 404, got %d", rec.Code)
	}
	doc := decodeBody(t, rec)
	if doc["code"] != "not_found" || doc["status"] != 404.0 {
		t.Fatalf("bad problem body: %v", doc)
	}
	if strings.Contains(rec.Body.String(), "no row") {
		t.Fatal("internal cause leaked into problem detail")
	}
}

func mkMessages(t *testing.T) []entity.Message {
	t.Helper()
	user, err := entity.NewMessage(enum.RoleUser, "look at cache.go")
	if err != nil {
		t.Fatal(err)
	}
	user.SetUserType(enum.LLMUserTypeOrigin)
	att, err := valueobject.NewAttachment("file:///home/user/secret/keys.png", "image/png")
	if err != nil {
		t.Fatal(err)
	}
	att.SetName("../../secret/keys.png")
	att.SetSHA256("deadbeef")
	user.AddAttachment(att)
	user.SetOptionalContent("gemini.thought_signature", "SHOULD-NOT-SERIALIZE")

	assistant, err := entity.NewMessage(enum.RoleAssistant, "found it")
	if err != nil {
		t.Fatal(err)
	}
	assistant.SetFinishReason(enum.FinishReasonToolCalls)
	assistant.SetParts([]entity.MessagePart{
		{Kind: entity.MessagePartText, Text: "found it"},
		{Kind: entity.MessagePartReasoning, Text: "PRIVATE-REASONING"},
		{Kind: entity.MessagePartToolCall, ToolCallID: "call_1"},
		{Kind: entity.MessagePartToolCall, ToolCallID: "call_2"},
	})
	tc, err := entity.NewToolCall("call_1", "read_file", `{"path":"/etc/passwd"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	assistant.AddToolCall(tc)
	tc2, err := entity.NewToolCall("call_2", "run_shell", `{"cmd":"ls -la"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	tc2.SetCallAt(time.Date(2026, 9, 28, 1, 2, 3, 0, time.UTC))
	tc2.SetStoredOutput("total 0", "12ms")
	outAtt, err := valueobject.NewAttachment("file:///home/user/secret/out.png", "image/png")
	if err != nil {
		t.Fatal(err)
	}
	outAtt.SetSHA256("cafebabe")
	tc2.SetOutputAttachments([]valueobject.Attachment{outAtt})
	assistant.AddToolCall(tc2)
	return []entity.Message{user, assistant}
}

func TestMessagesWindowAndSanitization(t *testing.T) {
	hist := mkMessages(t)
	fc := &fakeConversations{
		infos:   []drepo.ConversationInfo{{ID: "c_1", MessageCount: len(hist)}},
		history: hist,
	}
	h := newTestHandler(t, Deps{Conversations: fc})

	// Negative start counts back from the end.
	rec := do(t, h, "GET", "/api/conversations/c_1/messages?start=-1", "", "")
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	doc := decodeBody(t, rec)
	if doc["effectiveStart"] != 1.0 || doc["total"] != 2.0 ||
		doc["hasMore"] != false || doc["nextStart"] != nil {
		t.Fatalf("bad window meta: %v", doc)
	}
	msgs := doc["messages"].([]any)
	if len(msgs) != 1 || msgs[0].(map[string]any)["role"] != "assistant" {
		t.Fatalf("unexpected messages: %v", msgs)
	}
	calls := msgs[0].(map[string]any)["toolCalls"].([]any)
	if len(calls) != 2 {
		t.Fatalf("expected 2 tool calls: %v", msgs[0])
	}
	parts := msgs[0].(map[string]any)["parts"].([]any)
	if len(parts) != 4 || parts[0].(map[string]any)["text"] != "found it" ||
		parts[1].(map[string]any)["kind"] != "reasoning" ||
		parts[1].(map[string]any)["text"] != "PRIVATE-REASONING" ||
		parts[2].(map[string]any)["toolCallId"] != "call_1" ||
		parts[3].(map[string]any)["toolCallId"] != "call_2" {
		t.Fatalf("ordered message parts projection wrong: %v", parts)
	}
	pending := calls[0].(map[string]any)
	if pending["id"] != "call_1" || pending["name"] != "read_file" ||
		pending["type"] != "origin" ||
		pending["status"] != "pending" ||
		pending["input"] != `{"path":"/etc/passwd"}` {
		t.Fatalf("pending tool call projection wrong: %v", pending)
	}
	if _, ok := pending["output"]; ok {
		t.Fatalf("pending call must omit output: %v", pending)
	}
	done := calls[1].(map[string]any)
	if done["id"] != "call_2" || done["name"] != "run_shell" ||
		done["type"] != "origin" ||
		done["status"] != "completed" ||
		done["input"] != `{"cmd":"ls -la"}` ||
		done["output"] != "total 0" ||
		done["calledAt"] != "2026-09-28T01:02:03Z" {
		t.Fatalf("completed tool call projection wrong: %v", done)
	}
	outAtts := done["attachments"].([]any)
	if len(outAtts) != 1 {
		t.Fatalf("tool output attachment missing: %v", done)
	}
	oa := outAtts[0].(map[string]any)
	if oa["uri"] != "file:///home/user/secret/out.png" || oa["mediaType"] != "image/png" ||
		oa["modality"] != "image" || len(oa) != 3 {
		t.Fatalf("tool output attachment projection wrong: %v", oa)
	}

	// Provider replay artifacts and sha256 content pins remain internal;
	// normalized reasoning parts and tool I/O cross to the owner UI.
	rec = do(t, h, "GET", "/api/conversations/c_1/messages?start=0&limit=50", "", "")
	body := rec.Body.String()
	for _, leak := range []string{
		"SHOULD-NOT-SERIALIZE", "deadbeef", "cafebabe",
		"optionalContent", "sha256",
	} {
		if strings.Contains(body, leak) {
			t.Fatalf("response leaks %q: %s", leak, body)
		}
	}
	if !strings.Contains(body, "PRIVATE-REASONING") {
		t.Fatalf("provider reasoning part missing from history: %s", body)
	}
	for _, want := range []string{
		`"calledAt"`, "/etc/passwd",
		`"uri":"file:///home/user/secret/keys.png"`,
		`"name":"../../secret/keys.png"`,
		`"uri":"file:///home/user/secret/out.png"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected projection field missing %q: %s", want, body)
		}
	}
	doc = decodeBody(t, rec)
	first := doc["messages"].([]any)[0].(map[string]any)
	if first["userType"] != "origin" || first["content"] != "look at cache.go" {
		t.Fatalf("message projection wrong: %v", first)
	}
	atts := first["attachments"].([]any)
	if len(atts) != 1 {
		t.Fatalf("attachments missing: %v", first)
	}
	att := atts[0].(map[string]any)
	if att["mediaType"] != "image/png" || att["modality"] != "image" ||
		att["uri"] != "file:///home/user/secret/keys.png" ||
		att["name"] != "../../secret/keys.png" || len(att) != 4 {
		t.Fatalf("attachment projection wrong: %v", att)
	}
	if doc["hasMore"] != false || doc["effectiveStart"] != 0.0 {
		t.Fatalf("window meta wrong: %v", doc)
	}
}

func TestMessagesCompletedEmptyToolOutput(t *testing.T) {
	msg, _ := entity.NewMessage(enum.RoleAssistant, "")
	call, _ := entity.NewToolCall("call-empty", "exec", "{}", enum.TooltypeOrigin)
	call.SetOutput("")
	msg.AddToolCall(call)
	h := newTestHandler(t, Deps{Conversations: &fakeConversations{
		infos:   []drepo.ConversationInfo{{ID: "c_1", MessageCount: 1}},
		history: []entity.Message{msg},
	}})
	rec := do(t, h, "GET", "/api/conversations/c_1/messages", "", "")
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	msgs := decodeBody(t, rec)["messages"].([]any)
	result := msgs[0].(map[string]any)["toolCalls"].([]any)[0].(map[string]any)
	if result["status"] != "completed" || result["output"] != "" {
		t.Fatalf("empty completed tool output misclassified: %v", result)
	}
}

// A delegated call — recorded, never executed — projects its provenance
// so the UI can tell it apart from model work.
func TestMessagesDelegatedCallType(t *testing.T) {
	msg, _ := entity.NewMessage(enum.RoleAssistant, "")
	call, _ := entity.NewToolCall("call_ws", "project_context", `{"path":"/srv/ws"}`, enum.TooltypeDelegated)
	call.SetStoredOutput("workspace changed to /srv/ws", "")
	msg.AddToolCall(call)
	h := newTestHandler(t, Deps{Conversations: &fakeConversations{
		infos:   []drepo.ConversationInfo{{ID: "c_1", MessageCount: 1}},
		history: []entity.Message{msg},
	}})
	rec := do(t, h, "GET", "/api/conversations/c_1/messages", "", "")
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	msgs := decodeBody(t, rec)["messages"].([]any)
	got := msgs[0].(map[string]any)["toolCalls"].([]any)[0].(map[string]any)
	if got["type"] != "delegated" || got["output"] != "workspace changed to /srv/ws" {
		t.Fatalf("delegated call projection wrong: %v", got)
	}
}

func TestMessagesForwardPaging(t *testing.T) {
	hist := mkMessages(t)
	hist = append(hist, hist[0], hist[1]) // 4 total
	fc := &fakeConversations{
		infos:   []drepo.ConversationInfo{{ID: "c_9", MessageCount: len(hist)}},
		history: hist,
	}
	h := newTestHandler(t, Deps{Conversations: fc})

	rec := do(t, h, "GET", "/api/conversations/c_9/messages?start=0&limit=3", "", "")
	doc := decodeBody(t, rec)
	if doc["hasMore"] != true || doc["nextStart"] != 3.0 || doc["effectiveStart"] != 0.0 {
		t.Fatalf("forward paging meta wrong: %v", doc)
	}
	if len(doc["messages"].([]any)) != 3 {
		t.Fatalf("want 3 messages, got %v", doc["messages"])
	}

	// start past the end clamps to an empty page.
	rec = do(t, h, "GET", "/api/conversations/c_9/messages?start=99", "", "")
	doc = decodeBody(t, rec)
	if doc["effectiveStart"] != 4.0 || len(doc["messages"].([]any)) != 0 {
		t.Fatalf("overrun window wrong: %v", doc)
	}
}

// --- providers ---

func TestProviderListCredentialStates(t *testing.T) {
	model, err := entity.NewModel("openai/gpt-5")
	if err != nil {
		t.Fatal(err)
	}
	model.SetOptionalContent("gemini.thought_signature", "HIDDEN")
	keyed := valueobject.NewAPIKeyCredential("RESOLVED-KEY-MATERIAL")
	fg := &fakeProviders{infos: []appprovider.ProviderInfo{
		{ID: "openrouter", Name: "OpenRouter", Style: enum.StyleCompletion,
			Endpoint: "https://openrouter.ai/api/v1", KeyRef: "env:OPENROUTER_API_KEY",
			KeySet: true, KeyResolved: true, Credential: keyed,
			Stream: true, Models: []entity.Model{model}},
		{ID: "localvault", Style: enum.StyleMessages, Endpoint: "https://x",
			KeyRef: "secret:provider/localvault/api_key", KeySet: true,
			KeyResolved: true, Credential: keyed},
		{ID: "inline", Style: enum.StyleResponses, Endpoint: "https://y",
			KeySet: true, KeyResolved: true, Credential: keyed},
		{ID: "plain", Style: enum.StyleGenerateContent, Endpoint: "https://z"},
		{ID: "busted", Broken: true},
	}}
	h := newTestHandler(t, Deps{Providers: fg})

	rec := do(t, h, "GET", "/api/providers", "", "")
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	for _, leak := range []string{"env:OPENROUTER_API_KEY", "secret:provider", "HIDDEN",
		"apiKey", "keyRef", "RESOLVED-KEY-MATERIAL"} {
		if strings.Contains(body, leak) {
			t.Fatalf("provider response leaks %q: %s", leak, body)
		}
	}
	doc := decodeBody(t, rec)
	data := doc["data"].([]any)
	want := map[string][3]string{
		"openrouter": {"api_key", "api_key_set", "env"},
		"localvault": {"api_key", "api_key_set", "vaulted"},
		"inline":     {"api_key", "api_key_set", "vaulted"},
		"plain":      {"none", "unset", ""},
		"busted":     {"none", "unset", ""},
	}
	for _, raw := range data {
		g := raw.(map[string]any)
		w := want[g["id"].(string)]
		cred := g["credential"].(map[string]any)
		source, _ := cred["source"].(string)
		if cred["kind"] != w[0] || cred["state"] != w[1] || source != w[2] {
			t.Fatalf("credential for %v: want %v got %v", g["id"], w, cred)
		}
	}
	g0 := data[0].(map[string]any)
	if g0["style"] != "completion" || g0["stream"] != true {
		t.Fatalf("provider projection wrong: %v", g0)
	}
	for k := range g0 {
		// keySignInSupported is a capability flag, not key material.
		if k != "keySignInSupported" && strings.HasPrefix(strings.ToLower(k), "key") {
			t.Fatalf("provider projection carries a key field %q: %v", k, g0)
		}
	}
	m := g0["models"].([]any)[0].(map[string]any)
	if m["id"] != "openai/gpt-5" {
		t.Fatalf("model projection wrong: %v", m)
	}
}

func TestProviderDetail404(t *testing.T) {
	h := newTestHandler(t, Deps{Providers: &fakeProviders{}})
	rec := do(t, h, "GET", "/api/providers/nope", "", "")
	if rec.Code != 404 || decodeBody(t, rec)["code"] != "not_found" {
		t.Fatalf("want 404 not_found, got %d %s", rec.Code, rec.Body.String())
	}
}

// --- settings ---

func TestSettingsProjectionDropsStorageAndApp(t *testing.T) {
	raw, err := json.Marshal(config.NewConfig())
	if err != nil {
		t.Fatal(err)
	}
	h := newTestHandler(t, Deps{Settings: &fakeSettings{raw: raw}})
	rec := do(t, h, "GET", "/api/settings", "", "")
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "storage") || strings.Contains(body, "dir") ||
		strings.Contains(body, "./data") || strings.Contains(body, "App") {
		t.Fatalf("settings leaks internals: %s", body)
	}
	doc := decodeBody(t, rec)
	for _, k := range []string{"conversation", "service", "log"} {
		if _, ok := doc[k]; !ok {
			t.Fatalf("settings missing section %q: %v", k, doc)
		}
	}
	if doc["conversation"].(map[string]any)["mailbox_cap"] == nil {
		t.Fatalf("conversation section incomplete: %v", doc["conversation"])
	}
}

// --- tools ---

func TestToolsCatalog(t *testing.T) {
	ts, err := valueobject.NewToolSchema("read_file", "Read a file",
		json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
		true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	disabled, err := valueobject.NewToolSchema("secret_tool", "internal",
		json.RawMessage(`{"type":"object"}`), false, enum.ToolPermissionSystem)
	if err != nil {
		t.Fatal(err)
	}
	h := newTestHandler(t, Deps{Tools: &fakeConversations{tools: []valueobject.ToolSchema{ts, disabled}}})

	rec := do(t, h, "GET", "/api/tools", "", "")
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	doc := decodeBody(t, rec)
	data := doc["data"].([]any)
	if len(data) != 2 {
		t.Fatalf("want 2 tools, got %v", data)
	}
	tool := data[0].(map[string]any)
	if tool["name"] != "read_file" || tool["enabled"] != true || tool["permission"] != "agent" {
		t.Fatalf("tool projection wrong: %v", tool)
	}
	params := tool["parameters"].(map[string]any)
	if params["type"] != "object" {
		t.Fatalf("parameters schema not preserved: %v", params)
	}
	if data[1].(map[string]any)["permission"] != "system" {
		t.Fatal("system tool permission must be visible")
	}
}

// --- error mapping ---

func TestNonAppErrorBecomes500WithoutCause(t *testing.T) {
	fc := &fakeConversations{err: errors.New("sqlite: database is locked at /data/conversations/x.db")}
	h := newTestHandler(t, Deps{Conversations: fc})
	rec := do(t, h, "GET", "/api/conversations", "", "")
	if rec.Code != 500 {
		t.Fatalf("want 500, got %d", rec.Code)
	}
	doc := decodeBody(t, rec)
	if doc["code"] != "internal" {
		t.Fatalf("want internal, got %v", doc)
	}
	if strings.Contains(rec.Body.String(), "sqlite") || strings.Contains(rec.Body.String(), "/data/") {
		t.Fatalf("raw error leaked: %s", rec.Body.String())
	}
}

// --- skills routes ---

// The fakes answer nothing; the point is the wiring, not the data — a
// handler that forgets to pass Deps.Skills through to Register answers 404
// while the boundary's own tests stay green, so this shot goes through the
// constructor.
type noSkillCatalog struct{}

func (noSkillCatalog) List(context.Context, string) (drepo.SkillCatalog, error) {
	return drepo.SkillCatalog{Skills: []drepo.Skill{}}, nil
}
func (noSkillCatalog) ListAcross(context.Context, string, []string) (drepo.SkillCatalog, map[string]string, error) {
	return drepo.SkillCatalog{Skills: []drepo.Skill{}}, map[string]string{}, nil
}
func (noSkillCatalog) Read(context.Context, string, string) (drepo.Skill, string, error) {
	return drepo.Skill{}, "", apperror.New(404, "no such skill", nil)
}

type noSkillResources struct{}

func (noSkillResources) ReadResource(context.Context, string, string, string) (string, error) {
	return "", apperror.New(404, "no such skill file", nil)
}
func (noSkillResources) ListResources(context.Context, string, string) (drepo.SkillResourceList, error) {
	return drepo.SkillResourceList{Resources: []drepo.SkillResource{}}, nil
}

type noSkillOwnership struct{}

func (noSkillOwnership) List(context.Context) ([]*aggregate.SkillOwnership, error) { return nil, nil }
func (noSkillOwnership) Get(_ context.Context, _ enum.SkillRoot, _ string) (*aggregate.SkillOwnership, error) {
	return nil, apperror.New(404, "no ownership row for this skill", nil)
}
func (noSkillOwnership) Save(context.Context, *aggregate.SkillOwnership, string) error { return nil }

type noSkillProposals struct{}

func (noSkillProposals) Add(context.Context, *aggregate.SkillProposal) error { return nil }
func (noSkillProposals) Get(context.Context, string) (*aggregate.SkillProposal, error) {
	return nil, apperror.New(404, "no such skill proposal", nil)
}
func (noSkillProposals) Pending(context.Context) ([]*aggregate.SkillProposal, error) { return nil, nil }
func (noSkillProposals) Applying(context.Context, int) ([]*aggregate.SkillProposal, error) {
	return nil, nil
}
func (noSkillProposals) Seen(context.Context, string, enum.SkillProposalOp, time.Time) (bool, error) {
	return false, nil
}
func (noSkillProposals) Declined(context.Context, time.Time, int) ([]*aggregate.SkillProposal, error) {
	return nil, nil
}
func (noSkillProposals) Changes(context.Context, int) ([]*aggregate.SkillProposal, error) {
	return nil, nil
}

// noSkillDecisions and noSkillWriter are the write ports Register requires: an
// accept writes through them, so without either the feature registers nothing.
type noSkillDecisions struct{}

func (noSkillDecisions) BeginApply(context.Context, *aggregate.SkillProposal) error { return nil }
func (noSkillDecisions) ReleaseApply(context.Context, *aggregate.SkillProposal) error {
	return nil
}
func (noSkillDecisions) Commit(context.Context, *aggregate.SkillProposal, *aggregate.SkillOwnership) error {
	return nil
}
func (noSkillDecisions) CommitRevert(context.Context, *aggregate.SkillProposal, *aggregate.SkillOwnership) error {
	return nil
}

type noSkillDeletions struct{}

func (noSkillDeletions) DeleteLearned(context.Context, *aggregate.SkillOwnership, *aggregate.SkillProposalRetirement, string) error {
	return nil
}
func (noSkillDeletions) ForgetMissing(context.Context, *aggregate.SkillProposalRetirement) ([]string, error) {
	return nil, nil
}

type noSkillWriter struct{}

func (noSkillWriter) Write(context.Context, enum.SkillRoot, drepo.SkillDocument, string) (drepo.SkillWritten, error) {
	return drepo.SkillWritten{}, nil
}
func (noSkillWriter) Render(drepo.SkillDocument) (string, string, error) { return "", "", nil }
func (noSkillWriter) Digest(drepo.SkillDocument) (string, error)         { return "", nil }
func (noSkillWriter) DigestManifest(drepo.SkillDocument) (string, error) { return "", nil }
func (noSkillWriter) WriteManifest(context.Context, enum.SkillRoot, drepo.SkillDocument, map[string]string, string) (drepo.SkillWritten, error) {
	return drepo.SkillWritten{}, nil
}
func (noSkillWriter) WriteManifestFile(context.Context, enum.SkillRoot, string, map[string]string, map[string]string, string) (drepo.SkillWritten, error) {
	return drepo.SkillWritten{}, nil
}
func (noSkillWriter) RemoveManifestFiles(context.Context, enum.SkillRoot, string, map[string]string) error {
	return nil
}
func (noSkillWriter) ReadFiles(context.Context, enum.SkillRoot, string) (map[string]string, error) {
	return nil, nil
}
func (noSkillWriter) ValidateFile(string) (drepo.SkillDocument, string, error) {
	return drepo.SkillDocument{}, "", nil
}
func (noSkillWriter) DigestFile(string) string { return "" }
func (noSkillWriter) WriteFile(context.Context, enum.SkillRoot, string, string) (drepo.SkillWritten, error) {
	return drepo.SkillWritten{}, nil
}
func (noSkillWriter) Archive(context.Context, enum.SkillRoot, string, string) error {
	return nil
}
func (noSkillWriter) PrepareDelete(context.Context, enum.SkillRoot, string, string) (drepo.SkillFileDelete, error) {
	return noSkillFileDelete{}, nil
}
func (noSkillWriter) PendingDeletes(context.Context, enum.SkillRoot) ([]drepo.SkillFileDelete, error) {
	return nil, nil
}

type noSkillResets struct{}

func (noSkillResets) ResetLearned(context.Context) (drepo.SkillResetResult, error) {
	return drepo.SkillResetResult{}, nil
}
func (noSkillResets) ResetSummary(context.Context) (drepo.SkillResetSummary, error) {
	return drepo.SkillResetSummary{}, nil
}
func (noSkillResets) CheckResetPending(context.Context) error { return nil }

type noSkillFileDelete struct{}

func (noSkillFileDelete) Name() string { return "" }
func (noSkillFileDelete) LiveExists(context.Context) (bool, error) {
	return false, nil
}
func (noSkillFileDelete) Finish(context.Context) error  { return nil }
func (noSkillFileDelete) Restore(context.Context) error { return nil }

// oneWorkspace is the explicit single-workspace answer: no other folder holds
// a skill. Register refuses a nil source, so a test writes the answer out.
type oneWorkspace struct{}

func (oneWorkspace) Folders(context.Context) ([]string, error) { return nil, nil }

func TestSkillsRoutesRegisterThroughTheConstructor(t *testing.T) {
	full := httpskill.Deps{
		Catalog:   noSkillCatalog{},
		Ownership: noSkillOwnership{},
		Proposals: noSkillProposals{},
		Decisions: noSkillDecisions{},
		Deletions: noSkillDeletions{},
		Resets:    noSkillResets{},
		Writer:    noSkillWriter{},
		Resources: noSkillResources{},
		Folders:   oneWorkspace{},
	}
	h := newTestHandler(t, Deps{Skills: full})
	rec := do(t, h, "GET", "/api/skills", "", "")
	if rec.Code != 200 {
		t.Fatalf("with the ports wired the page answered %d: %s", rec.Code, rec.Body)
	}
	rec = do(t, h, "GET", "/api/skill-changes", "", "")
	if rec.Code != 200 {
		t.Fatalf("with the ports wired the changes answered %d: %s", rec.Code, rec.Body)
	}
	// The revert route is mounted: an unknown change is the handler's own
	// 404, not the router's.
	rec = doBody(t, h, "POST", "/api/skill-changes/sprop_missing/revert", "application/json", `{}`)
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), "no such skill proposal") {
		t.Fatalf("revert of a missing change answered %d: %s", rec.Code, rec.Body)
	}
	// The owner's queue is gone for good.
	for _, path := range []string{"/api/skill-proposals", "/api/skill-decisions"} {
		if rec := do(t, h, "GET", path, "", ""); rec.Code != 404 {
			t.Fatalf("the retired %s answered %d, want no route: %s", path, rec.Code, rec.Body)
		}
	}
	// Register is all or nothing: a port that is missing leaves the whole
	// surface unmounted, the page included, so no page judges or decides
	// with a half of the feature.
	noDecisions := full
	noDecisions.Decisions = nil
	noDeletions := full
	noDeletions.Deletions = nil
	noWriter := full
	noWriter.Writer = nil
	noResources := full
	noResources.Resources = nil
	noFolders := full
	noFolders.Folders = nil
	for name, partial := range map[string]httpskill.Deps{"decisions": noDecisions, "deletions": noDeletions, "writer": noWriter, "resources": noResources, "folders": noFolders} {
		h := newTestHandler(t, Deps{Skills: partial})
		if rec := do(t, h, "GET", "/api/skills", "", ""); rec.Code != 404 {
			t.Fatalf("without %s the page answered %d, want no route: %s", name, rec.Code, rec.Body)
		}
		if rec := do(t, h, "GET", "/api/skill-changes", "", ""); rec.Code != 404 {
			t.Fatalf("without %s the changes answered %d, want no route: %s", name, rec.Code, rec.Body)
		}
	}
	// Without the ports no route answers at all — a hand-built handler
	// keeps working and the feature stays invisible.
	h = newTestHandler(t, Deps{})
	rec = do(t, h, "GET", "/api/skills", "", "")
	if rec.Code != 404 {
		t.Fatalf("without the ports the page answered %d, want no route: %s", rec.Code, rec.Body)
	}
}

// channelLinkInfo is one chat a room answers, as the application decorates it
// from the link store.
func channelLinkInfo(channel, chatID, thread string, group bool, since time.Time) drepo.ChatLinkInfo {
	key := channel + ":" + chatID + ":" + thread
	return drepo.ChatLinkInfo{Channel: channel, ChatID: chatID, Thread: thread, Key: key,
		Display: chatID, Group: group, Since: since}
}

// A room a chat answers carries its chats, and ?channelLinked=true is how the
// sidebar asks for exactly those rooms — the ones no chat answers stay out.
func TestConversationRowsCarryTheirChatLinks(t *testing.T) {
	since := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	linked := mkInfo("c_linked")
	linked.ChatLinks = []drepo.ChatLinkInfo{
		channelLinkInfo("whatsapp", "6281234567890@s.whatsapp.net", "", false, since),
		channelLinkInfo("telegram", "-100123", "42", true, since.Add(time.Minute)),
	}
	plain := mkInfo("c_plain")
	fc := &fakeConversations{infos: []drepo.ConversationInfo{linked, plain}}
	h := newTestHandler(t, Deps{Conversations: fc})

	// The plain list carries the links of a linked room and nothing on an
	// unlinked one.
	rows := decodeBody(t, do(t, h, "GET", "/api/conversations?limit=10", "", ""))["data"].([]any)
	if len(rows) != 2 {
		t.Fatalf("rows = %v", rows)
	}
	for _, item := range rows {
		row := item.(map[string]any)
		switch row["id"] {
		case "c_linked":
			links, _ := row["links"].([]any)
			if len(links) != 2 {
				t.Fatalf("linked row links = %v", row["links"])
			}
			first, _ := links[0].(map[string]any)
			if first["channel"] != "whatsapp" || first["chatId"] != "6281234567890@s.whatsapp.net" || first["key"] != "whatsapp:6281234567890@s.whatsapp.net:" ||
				first["group"] != false || first["since"] == nil {
				t.Fatalf("first link = %v", first)
			}
			if _, ok := first["thread"]; ok {
				t.Fatalf("a private chat carries no thread: %v", first)
			}
			second, _ := links[1].(map[string]any)
			if second["channel"] != "telegram" || second["thread"] != "42" || second["group"] != true {
				t.Fatalf("second link = %v", second)
			}
		case "c_plain":
			if _, ok := row["links"]; ok {
				t.Fatalf("an unlinked room must omit links: %v", row)
			}
		}
	}

	// The channels filter answers the linked room alone, with both links, and
	// never as a page: it is the complete set whatever the list's own size.
	doc := decodeBody(t, do(t, h, "GET", "/api/conversations?channelLinked=true", "", ""))
	data := doc["data"].([]any)
	if len(data) != 1 || data[0].(map[string]any)["id"] != "c_linked" {
		t.Fatalf("channelLinked rows = %v", data)
	}
	if links, _ := data[0].(map[string]any)["links"].([]any); len(links) != 2 {
		t.Fatalf("channelLinked row links = %v", data[0])
	}
	if page := doc["page"].(map[string]any); page["total"] != float64(1) || page["offset"] != float64(0) ||
		page["limit"] != float64(1) || page["hasMore"] != false {
		t.Fatalf("page = %v, want the whole set: offset 0, limit = total, hasMore false", page)
	}
	// A paged request together with the filter is refused, not quietly sliced:
	// a Channels section that saw a page would silently miss rooms.
	for _, q := range []string{"channelLinked=true&limit=100", "channelLinked=true&offset=0", "channelLinked=true&offset=0&limit=2"} {
		rec := do(t, h, "GET", "/api/conversations?"+q, "", "")
		if rec.Code != 400 || decodeBody(t, rec)["code"] != "invalid_argument" {
			t.Fatalf("%s = %d %v, want 400 invalid_argument", q, rec.Code, rec.Body.String())
		}
		if detail := decodeBody(t, rec)["detail"]; detail != "channelLinked answers every linked room; offset and limit do not apply" {
			t.Fatalf("%s detail = %v", q, detail)
		}
	}

	// The same row from the single-room read keeps its links, so a sidebar row
	// replaced from it cannot lose the chats it was grouped by.
	detail := decodeBody(t, do(t, h, "GET", "/api/conversations/c_linked", "", ""))
	if links, _ := detail["links"].([]any); len(links) != 2 {
		t.Fatalf("detail links = %v", detail["links"])
	}

	// Any other value says nothing this route can answer for.
	for _, q := range []string{"channelLinked=1", "channelLinked=false", "channelLinked=yes"} {
		rec := do(t, h, "GET", "/api/conversations?"+q, "", "")
		if rec.Code != 400 || decodeBody(t, rec)["code"] != "invalid_argument" {
			t.Fatalf("%s = %d %v, want 400 invalid_argument", q, rec.Code, rec.Body.String())
		}
	}
}

// More chat-linked rooms than a page holds: the filter is the complete set in
// one answer, with no cursor to follow.
func TestChannelLinkedAnswersEveryLinkedRoom(t *testing.T) {
	infos := make([]drepo.ConversationInfo, 0, 130)
	for i := range 130 {
		row := mkInfo(fmt.Sprintf("c_linked_%03d", i))
		row.ChatLinks = []drepo.ChatLinkInfo{channelLinkInfo("telegram", fmt.Sprintf("-%d", 1000+i), "", false, time.Now())}
		infos = append(infos, row)
		if i%3 == 0 {
			infos = append(infos, mkInfo(fmt.Sprintf("c_plain_%03d", i)))
		}
	}
	h := newTestHandler(t, Deps{Conversations: &fakeConversations{infos: infos}})
	doc := decodeBody(t, do(t, h, "GET", "/api/conversations?channelLinked=true", "", ""))
	data := doc["data"].([]any)
	if len(data) != 130 {
		t.Fatalf("channelLinked rows = %d, want every one of the 130 linked rooms", len(data))
	}
	for _, item := range data {
		if links, _ := item.(map[string]any)["links"].([]any); len(links) != 1 {
			t.Fatalf("row lost its links: %v", item)
		}
	}
	if page := doc["page"].(map[string]any); page["total"] != float64(130) || page["limit"] != float64(130) || page["hasMore"] != false {
		t.Fatalf("page = %v, want offset 0, limit = total = 130, hasMore false", page)
	}
}
