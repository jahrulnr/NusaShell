package http

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appautomation "github.com/jahrulnr/nusashell/application/automation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type loginRequiredAuth struct{}

func (loginRequiredAuth) Required() bool                            { return true }
func (loginRequiredAuth) HasPassword(context.Context) (bool, error) { return true, nil }
func (loginRequiredAuth) Login(context.Context, string, string) (string, string, error) {
	return "", "", errors.New("not used")
}
func (loginRequiredAuth) ChangePassword(context.Context, string, string, string) (string, string, error) {
	return "", "", errors.New("not used")
}
func (loginRequiredAuth) Authenticate(context.Context, string) (valueobject.Session, error) {
	return valueobject.Session{}, apperror.New(401, "login required", nil)
}
func (loginRequiredAuth) Logout(context.Context, string) error { return nil }

type fakeHooks struct {
	secret   string
	result   appautomation.HookResult
	called   bool
	event    appautomation.Event
	verified bool
}

func (f *fakeHooks) Deliver(_ context.Context, _ string, ev appautomation.Event, verify func(string) bool) (appautomation.HookResult, error) {
	f.called = true
	f.event = ev
	f.verified = verify(f.secret)
	if !f.verified {
		return appautomation.HookResult{}, apperror.New(404, "no such hook", nil)
	}
	return f.result, nil
}

func hookRequest(t *testing.T, h *stdhttp.Handler, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "http://"+testAuthority+"/api/hooks/au_1", bytes.NewReader(body))
	req.Host = "hooks.example"
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	(*h).ServeHTTP(rec, req)
	return rec
}

func githubSignature(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestHookIngressBypassesOnlyTheHookEnvelope(t *testing.T) {
	hooks := &fakeHooks{secret: "hook-secret", result: appautomation.HookResult{Status: "started", RunID: "run_1"}}
	handler := stdhttp.Handler(NewHandler(Deps{Authorities: []string{testAuthority}, Auth: loginRequiredAuth{}, Hooks: hooks}))
	h := &handler
	body := []byte(`{"action":"opened","number":7}`)
	rec := hookRequest(t, h, body, map[string]string{
		"X-GitHub-Event":      "pull_request",
		"X-GitHub-Delivery":   "delivery-1",
		"X-Hub-Signature-256": githubSignature("hook-secret", body),
	})
	if rec.Code != 202 {
		t.Fatalf("valid GitHub HMAC = %d %s", rec.Code, rec.Body.String())
	}
	if !hooks.called || !hooks.verified || hooks.event.Name != "pull_request" || hooks.event.Action != "opened" ||
		hooks.event.DeliveryID != "delivery-1" || !bytes.Equal(hooks.event.Payload, body) {
		t.Fatalf("delivery = %+v verified=%v", hooks.event, hooks.verified)
	}

	// A foreign Host and no Origin still fail everywhere outside /api/hooks/.
	req := httptest.NewRequest("POST", "http://"+testAuthority+"/api/health", strings.NewReader(`{}`))
	req.Host = "hooks.example"
	plain := httptest.NewRecorder()
	(*h).ServeHTTP(plain, req)
	if plain.Code != 403 || decodeBody(t, plain)["code"] != "forbidden_origin" {
		t.Fatalf("non-hook envelope = %d %s", plain.Code, plain.Body.String())
	}
}

func TestHookAuthenticationFormsAndFailures(t *testing.T) {
	body := []byte(`{"object_kind":"push","object_attributes":{"action":"created"},"type":"ignored"}`)
	for _, c := range []struct {
		name    string
		headers map[string]string
		want    int
		verify  bool
	}{
		{"wrong GitHub HMAC", map[string]string{"X-Hub-Signature-256": "sha256=bad"}, 404, false},
		{"bearer", map[string]string{"Authorization": "Bearer hook-secret"}, 202, true},
		{"gitlab token", map[string]string{"X-Gitlab-Token": "hook-secret", "X-Gitlab-Event": "Push Hook", "X-Gitlab-Event-UUID": "gl-1"}, 202, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			hooks := &fakeHooks{secret: "hook-secret", result: appautomation.HookResult{Status: "started", RunID: "run_1"}}
			handler := stdhttp.Handler(NewHandler(Deps{Authorities: []string{testAuthority}, Auth: loginRequiredAuth{}, Hooks: hooks}))
			h := &handler
			rec := hookRequest(t, h, body, c.headers)
			if rec.Code != c.want || hooks.verified != c.verify {
				t.Fatalf("%s = %d verified=%v body=%s", c.name, rec.Code, hooks.verified, rec.Body.String())
			}
			if c.want == 404 && decodeBody(t, rec)["detail"] != "no such hook" {
				t.Fatalf("wrong authentication detail = %s", rec.Body.String())
			}
		})
	}

	// The GitLab object_kind/action win over the display-ish header, and the
	// delivery UUID is extracted.
	hooks := &fakeHooks{secret: "hook-secret", result: appautomation.HookResult{Status: "started", RunID: "run_1"}}
	handler := stdhttp.Handler(NewHandler(Deps{Authorities: []string{testAuthority}, Auth: loginRequiredAuth{}, Hooks: hooks}))
	h := &handler
	rec := hookRequest(t, h, body, map[string]string{"X-Gitlab-Token": "hook-secret", "X-Gitlab-Event": "Push Hook", "X-Gitlab-Event-UUID": "gl-1"})
	if rec.Code != 202 || hooks.event.Name != "push" || hooks.event.Action != "created" || hooks.event.DeliveryID != "gl-1" {
		t.Fatalf("gitlab extraction = %d %+v", rec.Code, hooks.event)
	}
}

func TestHookPayloadLimitAndIgnoredResult(t *testing.T) {
	hooks := &fakeHooks{secret: "hook-secret", result: appautomation.HookResult{Status: "ignored", Reason: "paused"}}
	handler := stdhttp.Handler(NewHandler(Deps{Authorities: []string{testAuthority}, Auth: loginRequiredAuth{}, Hooks: hooks}))
	h := &handler
	rec := hookRequest(t, h, []byte(`{"type":"x"}`), map[string]string{"Authorization": "Bearer hook-secret"})
	if rec.Code != 200 || decodeBody(t, rec)["reason"] != "paused" {
		t.Fatalf("ignored = %d %s", rec.Code, rec.Body.String())
	}

	hooks.called = false
	rec = hookRequest(t, h, bytes.Repeat([]byte("x"), (1<<20)+1), map[string]string{"Authorization": "Bearer hook-secret"})
	if rec.Code != 413 || decodeBody(t, rec)["code"] != "payload_too_large" || hooks.called {
		t.Fatalf("oversized = %d %s called=%v", rec.Code, rec.Body.String(), hooks.called)
	}
}

func TestHookGitHubPingIsIgnoredWithoutLookup(t *testing.T) {
	hooks := &fakeHooks{secret: "hook-secret", result: appautomation.HookResult{Status: "started", RunID: "run_1"}}
	handler := stdhttp.Handler(NewHandler(Deps{Authorities: []string{testAuthority}, Auth: loginRequiredAuth{}, Hooks: hooks}))
	h := &handler
	rec := hookRequest(t, h, []byte(`{"zen":"keep it logically awesome"}`), map[string]string{"X-GitHub-Event": "ping"})
	if rec.Code != 200 || hooks.called {
		t.Fatalf("ping = %d called=%v body=%s", rec.Code, hooks.called, rec.Body.String())
	}
	body := decodeBody(t, rec)
	if body["status"] != "ignored" || body["reason"] != "ping" {
		t.Fatalf("ping body = %s", rec.Body.String())
	}
}
