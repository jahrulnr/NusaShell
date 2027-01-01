package conversation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeExecSessions is the ExecSessionSurface double: canned rows and a
// scripted stop outcome, with the calls recorded.
type fakeExecSessions struct {
	items   []dservice.LiveExecSession
	listErr error
	stopErr error
	stopped []string
}

func (f *fakeExecSessions) LiveExecSessions(context.Context, string) ([]dservice.LiveExecSession, error) {
	return f.items, f.listErr
}
func (f *fakeExecSessions) StopExecSession(_ context.Context, convID string, id int) error {
	f.stopped = append(f.stopped, convID+"/"+strconv.Itoa(id))
	return f.stopErr
}

func (f *fakeExecSessions) StopCommand(_ context.Context, convID, callID string) error {
	f.stopped = append(f.stopped, convID+"/"+callID)
	return f.stopErr
}

func execSessionRouter(f *fakeExecSessions) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), Deps{ExecSessions: f})
	return r
}

// The list answers {"items":[…]} — an empty roster is an empty array,
// never null.
func TestExecSessionsListRoute(t *testing.T) {
	r := execSessionRouter(&fakeExecSessions{})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/conversations/c_room/exec-sessions", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Items == nil || len(body.Items) != 0 {
		t.Fatalf("empty roster = %s", rec.Body.String())
	}

	r = execSessionRouter(&fakeExecSessions{items: []dservice.LiveExecSession{
		{ID: 4242, Label: "control tests", StartedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
	}})
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/conversations/c_room/exec-sessions", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	var full struct {
		Items []struct {
			ID        int    `json:"id"`
			Label     string `json:"label"`
			StartedAt string `json:"startedAt"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &full); err != nil {
		t.Fatal(err)
	}
	if len(full.Items) != 1 || full.Items[0].ID != 4242 || full.Items[0].Label != "control tests" || full.Items[0].StartedAt == "" {
		t.Fatalf("items = %+v", full.Items)
	}
}

// The stop route parses the session id, reaches the use case, and maps
// its errors onto the contract's statuses.
func TestExecSessionsStopRoute(t *testing.T) {
	f := &fakeExecSessions{}
	r := execSessionRouter(f)

	for _, bad := range []string{"abc", "0", "-3", "1.5"} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/conversations/c_room/exec-sessions/"+bad, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("sessionId %q = %d %s", bad, rec.Code, rec.Body.String())
		}
		var problem struct {
			Detail string `json:"detail"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil || problem.Detail != "invalid session id" {
			t.Fatalf("sessionId %q problem = %s", bad, rec.Body.String())
		}
	}
	if len(f.stopped) != 0 {
		t.Fatalf("bad ids reached the use case: %v", f.stopped)
	}

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/conversations/c_room/exec-sessions/4242", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("stop = %d %s", rec.Code, rec.Body.String())
	}
	if len(f.stopped) != 1 || f.stopped[0] != "c_room/4242" {
		t.Fatalf("stopped = %v", f.stopped)
	}

	f.stopErr = apperror.New(404, "exec session is no longer running", dservice.ErrTerminalSessionGone)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/conversations/c_room/exec-sessions/4242", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("gone stop = %d %s", rec.Code, rec.Body.String())
	}
	var gone struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &gone); err != nil || gone.Detail != "exec session is no longer running" {
		t.Fatalf("gone problem = %s", rec.Body.String())
	}

	f.stopErr = apperror.New(500, "could not stop exec session", errors.New("kill refused"))
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/conversations/c_room/exec-sessions/4242", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("failed stop = %d %s", rec.Code, rec.Body.String())
	}
	var failed struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &failed); err != nil || failed.Detail != "could not stop exec session" {
		t.Fatalf("failed problem = %s", rec.Body.String())
	}
}

// A command is stopped by the call id its row carries. The id is a provider's
// own string — slashes included — so the body carries it.
func TestStopCommandRoute(t *testing.T) {
	f := &fakeExecSessions{}
	r := execSessionRouter(f)
	post := func(body string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/conversations/c_room/commands/stop", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, req)
		return rec.Code
	}
	for _, bad := range []string{`{}`, `{"callId":""}`, `nope`} {
		if code := post(bad); code != http.StatusBadRequest {
			t.Fatalf("body %s = %d", bad, code)
		}
	}
	if len(f.stopped) != 0 {
		t.Fatalf("bad bodies reached the use case: %v", f.stopped)
	}
	if code := post(`{"callId":"functions.exec/0:1"}`); code != http.StatusNoContent || len(f.stopped) != 1 || f.stopped[0] != "c_room/functions.exec/0:1" {
		t.Fatalf("stop = %d, %v", code, f.stopped)
	}
	f.stopErr = apperror.New(404, "the command is no longer running", nil)
	if code := post(`{"callId":"x"}`); code != http.StatusNotFound {
		t.Fatalf("gone = %d", code)
	}
}
