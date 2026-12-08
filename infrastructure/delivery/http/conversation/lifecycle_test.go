package conversation

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// List and detail both write lifecycle. An interrupted terminal and a
// terminal that cannot be read are never idle.
func TestListAndDetailDoNotMapInterruptedOrUnreadableToIdle(t *testing.T) {
	room := &liveRoom{
		info:    drepo.ConversationInfo{ID: "c_cut", Terminal: "interrupted"},
		histErr: errors.New("history unreadable"),
		extra: []drepo.ConversationInfo{
			{ID: "c_dark", MessageCount: 3},
			{ID: "c_fail", Terminal: "failed"},
		},
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), Deps{Reads: room, Writes: room, Agent: room})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/conversations", nil)
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	rows := listRowsByID(t, rec)
	for _, id := range []string{"c_cut", "c_dark", "c_fail"} {
		raw, ok := rows[id]["lifecycle"]
		if !ok {
			t.Fatalf("%s omitted lifecycle: %s", id, rec.Body.String())
		}
		var word string
		if err := json.Unmarshal(raw, &word); err != nil {
			t.Fatal(err)
		}
		if word == "idle" {
			t.Fatalf("%s lifecycle = idle", id)
		}
		rows[id]["lifecycle"] = raw
		switch id {
		case "c_cut":
			if word != "interrupted" {
				t.Fatalf("interrupted = %q", word)
			}
		case "c_dark":
			if word != "unknown" {
				t.Fatalf("unreadable = %q", word)
			}
		case "c_fail":
			if word != "failed" {
				t.Fatalf("failed = %q", word)
			}
		}
	}
	detail := httptest.NewRecorder()
	r.ServeHTTP(detail, httptest.NewRequest(http.MethodGet, "/api/conversations/c_cut", nil))
	if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), `"lifecycle":"interrupted"`) {
		t.Fatalf("detail = %d %s", detail.Code, detail.Body.String())
	}
}

// A failed room carries its stored outcome on the wire, classified with the
// same machine code a terminal frame would use; other states carry null.
func TestFailedLifecycleProjectsStoredFailure(t *testing.T) {
	at := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
	room := &liveRoom{
		extra: []drepo.ConversationInfo{
			{ID: "c_fail", Terminal: "failed", Failure: &valueobject.TurnFailure{Status: 503, Code: "offline", Message: "no internet connection", At: at}},
			{ID: "c_done", Terminal: "completed"},
		},
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), Deps{Reads: room, Writes: room})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/conversations", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	rows := listRowsByID(t, rec)
	var failure struct {
		Status  int    `json:"status"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rows["c_fail"]["failure"], &failure); err != nil {
		t.Fatalf("failure did not decode: %s", rows["c_fail"]["failure"])
	}
	if failure.Status != 503 || failure.Code != "offline" || failure.Message != "no internet connection" {
		t.Fatalf("failure = %+v", failure)
	}
	if string(rows["c_done"]["failure"]) != "null" {
		t.Fatalf("completed failure = %s, want null", rows["c_done"]["failure"])
	}
}

// meta.terminal completed while the tail yields no messages is not idle,
// and a compact read that fails does not turn detail into a 500.
func TestUnreadableTailIsUnknownOnListAndDetail(t *testing.T) {
	room := &liveRoom{
		info: drepo.ConversationInfo{
			ID: "c_gone", Terminal: "completed", MessageCount: 5, ActiveCount: 5,
		},
		compactErr: errors.New("active.jsonl empty while metadata records 5 tail messages"),
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), Deps{Reads: room, Writes: room})
	list := httptest.NewRecorder()
	r.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/api/conversations", nil))
	if list.Code != http.StatusOK {
		t.Fatalf("list = %d %s", list.Code, list.Body.String())
	}
	rows := listRowsByID(t, list)
	var word string
	if err := json.Unmarshal(rows["c_gone"]["lifecycle"], &word); err != nil {
		t.Fatalf("list lifecycle: %s", list.Body.String())
	}
	if word != "unknown" {
		t.Fatalf("unreadable history = %q, want unknown", word)
	}
	detail := httptest.NewRecorder()
	r.ServeHTTP(detail, httptest.NewRequest(http.MethodGet, "/api/conversations/c_gone", nil))
	if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), `"lifecycle":"unknown"`) {
		t.Fatalf("detail = %d %s", detail.Code, detail.Body.String())
	}
}

// afterText rides the stored failure onto the wire: a client that reloaded
// the room learns the partial answer is incomplete without replaying frames.
func TestFailedLifecycleProjectsAfterText(t *testing.T) {
	at := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
	room := &liveRoom{
		extra: []drepo.ConversationInfo{
			{ID: "c_partial", Terminal: "failed", Failure: &valueobject.TurnFailure{Status: 502, Code: "upstream_error", Message: "stream broke", At: at, AfterText: true}},
			{ID: "c_clean", Terminal: "failed", Failure: &valueobject.TurnFailure{Status: 500, Code: "internal", Message: "boom", At: at}},
		},
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), Deps{Reads: room, Writes: room})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/conversations", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	rows := listRowsByID(t, rec)
	var partial, clean struct {
		AfterText bool `json:"afterText"`
	}
	if err := json.Unmarshal(rows["c_partial"]["failure"], &partial); err != nil {
		t.Fatalf("failure did not decode: %s", rows["c_partial"]["failure"])
	}
	if !partial.AfterText {
		t.Fatalf("after-text failure = %+v, want afterText", partial)
	}
	if err := json.Unmarshal(rows["c_clean"]["failure"], &clean); err != nil {
		t.Fatalf("failure did not decode: %s", rows["c_clean"]["failure"])
	}
	if clean.AfterText {
		t.Fatalf("clean failure = %+v, want no afterText", clean)
	}
}

// An interrupted room carries its stored cause on the wire — why the turn
// was cut — beside lifecycle, and null on every other state.
func TestInterruptedLifecycleProjectsStoredInterruption(t *testing.T) {
	at := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	room := &liveRoom{
		extra: []drepo.ConversationInfo{
			{ID: "c_cut", Terminal: "interrupted", Interruption: &valueobject.TurnInterruption{Cause: enum.InterruptCauseUser, At: at}},
			{ID: "c_done", Terminal: "completed"},
		},
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), Deps{Reads: room, Writes: room})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/conversations", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	rows := listRowsByID(t, rec)
	var cut struct {
		Cause     string    `json:"cause"`
		At        time.Time `json:"at"`
		Attempted bool      `json:"attempted"`
	}
	if err := json.Unmarshal(rows["c_cut"]["interruption"], &cut); err != nil {
		t.Fatalf("interruption did not decode: %s", rows["c_cut"]["interruption"])
	}
	if cut.Cause != "user" || !cut.At.Equal(at) || cut.Attempted {
		t.Fatalf("interruption = %+v", cut)
	}
	if string(rows["c_done"]["interruption"]) != "null" {
		t.Fatalf("completed interruption = %s, want null", rows["c_done"]["interruption"])
	}
}
