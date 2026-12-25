package planusage

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appplanusage "github.com/jahrulnr/nusashell/application/planusage"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type fakeService struct {
	readings []appplanusage.Reading
	listErr  error
	reading  appplanusage.Reading
	err      error
	icon     valueobject.Icon
	iconErr  error
	iconID   string
	gotKind  appplanusage.Kind
	gotID    string
}

func (f *fakeService) Readings(context.Context) ([]appplanusage.Reading, error) {
	return f.readings, f.listErr
}
func (f *fakeService) Refresh(_ context.Context, kind appplanusage.Kind, id string) (appplanusage.Reading, error) {
	f.gotKind, f.gotID = kind, id
	return f.reading, f.err
}
func (f *fakeService) ProviderIcon(_ context.Context, id string) (valueobject.Icon, error) {
	f.iconID = id
	return f.icon, f.iconErr
}

func engine(svc Service) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), svc)
	return r
}

func serve(r http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return got
}

func TestListProjectsReadings(t *testing.T) {
	readAt := time.Date(2026, 12, 7, 1, 0, 0, 0, time.UTC)
	resets := readAt.Add(5 * time.Hour)
	svc := &fakeService{readings: []appplanusage.Reading{{
		Kind: appplanusage.KindAgent, ID: "claude", Name: "Claude Agent", ReadAt: readAt,
		Usage: valueobject.PlanUsage{Provider: "claude", Plan: "pro", Primary: &valueobject.UsageWindow{UsedPercent: 16, Window: 5 * time.Hour, ResetsAt: resets}},
	}}}
	rec := serve(engine(svc), http.MethodGet, "/api/usage")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	got := decode(t, rec)["readings"].([]any)[0].(map[string]any)
	if got["kind"] != "agent" || got["id"] != "claude" || got["name"] != "Claude Agent" || got["provider"] != "claude" || got["plan"] != "pro" || got["stale"] != false {
		t.Fatalf("reading = %v", got)
	}
	primary := got["primary"].(map[string]any)
	if primary["usedPercent"] != float64(16) || primary["windowMinutes"] != float64(300) || primary["resetsAt"] == nil {
		t.Fatalf("primary = %v", primary)
	}
	if got["secondary"] != nil || got["readAt"] == nil {
		t.Fatalf("nullability = %v", got)
	}
	others, ok := got["others"].([]any)
	if !ok || len(others) != 0 {
		t.Fatalf("others is not an empty array: %v", got["others"])
	}
}

func TestListProjectsOtherWindows(t *testing.T) {
	resets := time.Date(2026, 12, 19, 19, 39, 31, 0, time.UTC)
	svc := &fakeService{readings: []appplanusage.Reading{{
		Kind: appplanusage.KindProvider, ID: "opencodego", Name: "OpenCodeGo",
		Usage: valueobject.PlanUsage{Provider: "opencode", Others: []valueobject.UsageWindow{{UsedPercent: 71, Window: 7 * 24 * time.Hour, ResetsAt: resets}}},
	}}}
	rec := serve(engine(svc), http.MethodGet, "/api/usage")
	got := decode(t, rec)["readings"].([]any)[0].(map[string]any)
	others := got["others"].([]any)
	if len(others) != 1 {
		t.Fatalf("others = %v", others)
	}
	other := others[0].(map[string]any)
	if other["usedPercent"] != float64(71) || other["windowMinutes"] != float64(10080) || other["resetsAt"] == nil {
		t.Fatalf("other = %v", other)
	}
}

func TestRefreshReturnsDTO(t *testing.T) {
	svc := &fakeService{reading: appplanusage.Reading{Kind: appplanusage.KindAgent, ID: "claude", Name: "Claude", Error: "sign-in expired or refused",
		ReadAt: time.Date(2026, 12, 7, 1, 0, 0, 0, time.UTC), Usage: valueobject.PlanUsage{Provider: "claude"}}}
	rec := serve(engine(svc), http.MethodPost, "/api/usage/agent/claude/refresh")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	got := decode(t, rec)
	if svc.gotKind != appplanusage.KindAgent || svc.gotID != "claude" || got["provider"] != "claude" || got["error"] != "sign-in expired or refused" || got["stale"] != true {
		t.Fatalf("refresh kind=%q id=%q body=%v", svc.gotKind, svc.gotID, got)
	}
}

func TestRefreshPassesProviderKind(t *testing.T) {
	svc := &fakeService{reading: appplanusage.Reading{Kind: appplanusage.KindProvider, ID: "opencodego", Name: "OpenCodeGo"}}
	rec := serve(engine(svc), http.MethodPost, "/api/usage/provider/opencodego/refresh")
	if rec.Code != http.StatusOK || svc.gotKind != appplanusage.KindProvider || svc.gotID != "opencodego" {
		t.Fatalf("status=%d kind=%q id=%q body=%s", rec.Code, svc.gotKind, svc.gotID, rec.Body.String())
	}
}

// A subject with no meter refreshes to its empty reading: a 404 would make the
// web drop a ring the list still names.
func TestRefreshOfAnUnsupportedSubjectAnswersItsReading(t *testing.T) {
	svc := &fakeService{err: dservice.ErrPlanUsageUnsupported, reading: appplanusage.Reading{Kind: appplanusage.KindAgent, ID: "devin", Name: "Devin", Usage: valueobject.PlanUsage{Provider: "devin"}}}
	rec := serve(engine(svc), http.MethodPost, "/api/usage/agent/devin/refresh")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if got := decode(t, rec); got["provider"] != "devin" || got["error"] != "" {
		t.Fatalf("body %v", got)
	}
}

// A provider limiting usage checks surfaces as the contract's upstream 429:
// the ring's refresh answers it without a reading.
func TestRefreshOfALimitedSubjectAnswers429Upstream(t *testing.T) {
	svc := &fakeService{err: apperror.FromStatus(http.StatusTooManyRequests, "claude is limiting usage checks; NusaShell will try again later", errors.New("plan usage: Claude answered 429 Too Many Requests"))}
	rec := serve(engine(svc), http.MethodPost, "/api/usage/agent/claude/refresh")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if got := decode(t, rec); got["code"] != "upstream_error" {
		t.Fatalf("body %v", got)
	}
}

func TestRefreshErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
		detail string
	}{
		{apperror.NewNotFoundError("agent claude", errors.New("missing")), 404, "not_found", "agent claude not found"},
		{apperror.New(400, `usage kind must be "agent" or "provider"`, nil), 400, "invalid_argument", `usage kind must be "agent" or "provider"`},
	} {
		svc := &fakeService{err: tc.err}
		rec := serve(engine(svc), http.MethodPost, "/api/usage/agent/claude/refresh")
		if rec.Code != tc.status {
			t.Fatalf("%v: status %d, want %d", tc.err, rec.Code, tc.status)
		}
		if got := decode(t, rec); got["detail"] != tc.detail || got["code"] != tc.code {
			t.Fatalf("%v: body %v", tc.err, got)
		}
	}
}

func TestProviderIconServesSniffedImageWithCacheHeaders(t *testing.T) {
	svc := &fakeService{icon: valueobject.Icon{Bytes: []byte{0x89, 'P', 'N', 'G'}, MIME: "image/png"}}
	rec := serve(engine(svc), http.MethodGet, "/api/usage/provider/together/icon")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if svc.iconID != "together" || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("Cache-Control") != "private, max-age=86400" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("id=%q headers=%v", svc.iconID, rec.Header())
	}
	if rec.Body.Bytes()[0] != 0x89 {
		t.Fatalf("body %v", rec.Body.Bytes())
	}
}

func TestProviderIconSVGIsSandboxed(t *testing.T) {
	svc := &fakeService{icon: valueobject.Icon{Bytes: []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), MIME: "image/svg+xml"}}
	rec := serve(engine(svc), http.MethodGet, "/api/usage/provider/x/icon")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'; sandbox" {
		t.Fatalf("status=%d csp=%q", rec.Code, rec.Header().Get("Content-Security-Policy"))
	}
}

func TestProviderWithoutAnIconAnswersNoContent(t *testing.T) {
	rec := serve(engine(&fakeService{}), http.MethodGet, "/api/usage/provider/together/icon")
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("status %d body %q", rec.Code, rec.Body.String())
	}
}

func TestProviderIconErrorProjectsTheServiceStatus(t *testing.T) {
	svc := &fakeService{iconErr: apperror.NewNotFoundError("provider", errors.New("no such provider"))}
	rec := serve(engine(svc), http.MethodGet, "/api/usage/provider/missing/icon")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	if got := decode(t, rec); got["detail"] != "provider not found" {
		t.Fatalf("body %v", got)
	}
}

func TestNilServiceRegistersNothing(t *testing.T) {
	r := engine(nil)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/usage"},
		{http.MethodPost, "/api/usage/agent/claude/refresh"},
	} {
		if rec := serve(r, tc.method, tc.path); rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404", tc.method, tc.path, rec.Code)
		}
	}
}
