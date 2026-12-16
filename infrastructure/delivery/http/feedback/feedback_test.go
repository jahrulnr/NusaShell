package feedback

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type rateCall struct {
	convID, msgID, verdict, reason string
}

type fakeService struct {
	fb       valueobject.MessageFeedback
	rateErr  error
	clearErr error
	rates    []rateCall
	clears   []string
}

func (f *fakeService) RateMessage(_ context.Context, convID, msgID, verdict, reason string) (valueobject.MessageFeedback, error) {
	f.rates = append(f.rates, rateCall{convID, msgID, verdict, reason})
	if f.rateErr != nil {
		return valueobject.MessageFeedback{}, f.rateErr
	}
	if f.fb.Verdict() == "" {
		fb, _ := valueobject.NewMessageFeedback(verdict, reason, time.UnixMilli(1_700_000_000_000))
		return fb, nil
	}
	return f.fb, nil
}

func (f *fakeService) ClearMessageFeedback(_ context.Context, convID, msgID string) error {
	f.clears = append(f.clears, convID+"/"+msgID)
	return f.clearErr
}

func router(svc Service) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), svc)
	return r
}

func doPut(t *testing.T, r *gin.Engine, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("PUT", "/api/conversations/c_1/messages/m_1/feedback", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestPutRatesAndRenders(t *testing.T) {
	svc := &fakeService{}
	rec := doPut(t, router(svc), `{"verdict":"dislike","reason":"missed it"}`)
	if rec.Code != 200 {
		t.Fatalf("PUT = %d: %s", rec.Code, rec.Body.String())
	}
	if len(svc.rates) != 1 || svc.rates[0] != (rateCall{"c_1", "m_1", "dislike", "missed it"}) {
		t.Fatalf("service saw %+v", svc.rates)
	}
	var doc struct {
		Verdict   string `json:"verdict"`
		Reason    string `json:"reason"`
		UpdatedAt int64  `json:"updatedAt"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Verdict != "dislike" || doc.Reason != "missed it" || doc.UpdatedAt != 1_700_000_000_000 {
		t.Fatalf("body = %s", rec.Body.String())
	}

	// An absent reason is a valid empty one.
	rec = doPut(t, router(&fakeService{}), `{"verdict":"like"}`)
	if rec.Code != 200 {
		t.Fatalf("reasonless PUT = %d: %s", rec.Code, rec.Body.String())
	}
}

// Every refusal the use case can answer keeps its contract status.
func TestPutErrorRows(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"bad verdict", apperror.New(400, valueobject.ErrFeedbackVerdict.Error(), valueobject.ErrFeedbackVerdict), 400},
		{"long reason", apperror.New(400, valueobject.ErrFeedbackReasonTooLong.Error(), valueobject.ErrFeedbackReasonTooLong), 400},
		{"missing thread", apperror.NewNotFoundError("conversation c_x", nil), 404},
		{"missing message", apperror.NewNotFoundError("message m_x", nil), 404},
		{"not rateable", apperror.New(409, appconversation.ErrMessageNotRateable.Error(), appconversation.ErrMessageNotRateable), 409},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doPut(t, router(&fakeService{rateErr: tc.err}), `{"verdict":"like"}`)
			if rec.Code != tc.want {
				t.Fatalf("PUT = %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

func TestPutRejectsBadBodies(t *testing.T) {
	svc := &fakeService{}
	r := router(svc)
	for _, body := range []string{
		`{"verdict":"like","extra":1}`,
		`{"verdict":"like"} trailing`,
		`not json`,
		`{"verdict":3}`,
	} {
		if rec := doPut(t, r, body); rec.Code != 400 {
			t.Fatalf("body %s = %d: %s", body, rec.Code, rec.Body.String())
		}
	}
	if len(svc.rates) != 0 {
		t.Fatalf("service saw %+v for refused bodies", svc.rates)
	}
	req := httptest.NewRequest("PUT", "/api/conversations/c_1/messages/m_1/feedback", strings.NewReader(`{"verdict":"like"}`))
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("wrong content type = %d", rec.Code)
	}
}

func TestDeleteClears(t *testing.T) {
	svc := &fakeService{}
	r := router(svc)
	req := httptest.NewRequest("DELETE", "/api/conversations/c_1/messages/m_1/feedback", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 204 {
		t.Fatalf("DELETE = %d: %s", rec.Code, rec.Body.String())
	}
	if len(svc.clears) != 1 || svc.clears[0] != "c_1/m_1" {
		t.Fatalf("service saw %+v", svc.clears)
	}

	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"missing thread", apperror.NewNotFoundError("conversation c_x", nil), 404},
		{"missing message", apperror.NewNotFoundError("message m_x", nil), 404},
		{"not rateable", apperror.New(409, appconversation.ErrMessageNotRateable.Error(), appconversation.ErrMessageNotRateable), 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeService{clearErr: tc.err}
			req := httptest.NewRequest("DELETE", "/api/conversations/c_1/messages/m_1/feedback", nil)
			rec := httptest.NewRecorder()
			router(svc).ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("DELETE = %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

// A nil service registers nothing — the composition can leave feedback
// unwired without the routes existing.
func TestNilServiceRegistersNothing(t *testing.T) {
	r := router(nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/conversations/c_1/messages/m_1/feedback", strings.NewReader(`{"verdict":"like"}`)))
	if rec.Code == 200 {
		t.Fatal("unwired feedback route answered")
	}
}
