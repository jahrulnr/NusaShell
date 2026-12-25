package codexcli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

func refreshInput() valueobject.OAuthToken {
	return valueobject.OAuthToken{
		AccessToken:  "at-old-secret",
		RefreshToken: "rt-old-secret",
		ExpiresAt:    time.Now().Add(-time.Hour),
		Account:      valueobject.OAuthAccount{ID: "acct-keep", Email: "old@example.com", Name: "Old Name"},
		ClientID:     "oaiapp_test123",
	}
}

func TestRefreshSendsExactBodyAndReplacesFields(t *testing.T) {
	var gotBody map[string]string
	var gotUA string
	var hits atomic.Int32
	exp := time.Now().Add(90 * time.Minute).Unix()
	newAccess := testJWT(t, map[string]any{"exp": float64(exp)})
	newID := testJWT(t, map[string]any{"email": "new@example.com", "name": "New Name"})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotUA = r.Header.Get("User-Agent")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"` + newAccess + `","refresh_token":"rt-new","id_token":"` + newID + `"}`))
	}))
	defer srv.Close()

	ref := NewRefresher(srv.URL, srv.Client())
	out, err := ref.Refresh(context.Background(), nil, refreshInput())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"client_id":     "oaiapp_test123",
		"grant_type":    "refresh_token",
		"refresh_token": "rt-old-secret",
	}
	if len(gotBody) != 3 {
		t.Fatalf("request body = %v, want exactly 3 keys", gotBody)
	}
	for k, v := range want {
		if gotBody[k] != v {
			t.Fatalf("body[%q] = %q, want %q (all: %v)", k, gotBody[k], v, gotBody)
		}
	}
	if out.AccessToken != newAccess || out.RefreshToken != "rt-new" {
		t.Fatalf("tokens not replaced: %+v", out)
	}
	if !out.ExpiresAt.Equal(time.Unix(exp, 0).UTC()) {
		t.Fatalf("ExpiresAt = %v", out.ExpiresAt)
	}
	if out.Account.ID != "acct-keep" || out.Account.Email != "new@example.com" || out.Account.Name != "New Name" {
		t.Fatalf("Account = %+v", out.Account)
	}
	if out.ClientID != "oaiapp_test123" {
		t.Fatalf("ClientID = %q", out.ClientID)
	}
	if gotUA != wire.UserAgent() {
		t.Fatalf("User-Agent = %q, want %q", gotUA, wire.UserAgent())
	}
}

func TestRefreshKeepsOldRefreshTokenWhenAbsent(t *testing.T) {
	newAccess := testJWT(t, map[string]any{"exp": float64(time.Now().Add(time.Hour).Unix())})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"` + newAccess + `"}`))
	}))
	defer srv.Close()

	out, err := NewRefresher(srv.URL, srv.Client()).Refresh(context.Background(), nil, refreshInput())
	if err != nil {
		t.Fatal(err)
	}
	if out.RefreshToken != "rt-old-secret" {
		t.Fatalf("RefreshToken = %q, want the old one kept", out.RefreshToken)
	}
	if out.Account.Email != "old@example.com" || out.Account.Name != "Old Name" {
		t.Fatalf("Account = %+v, want unchanged without id_token", out.Account)
	}
}

func TestRefreshRevokedAndServerError(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		body        string
		wantRevoked bool
	}{
		{"invalid_grant", 400, `{"error":"invalid_grant"}`, true},
		{"refresh_token_reused", 401, `{"error":"refresh_token_reused"}`, true},
		{"server error", 500, `{"error":"server_error"}`, false},
		{"bad request other", 400, `{"error":"invalid_request"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			_, err := NewRefresher(srv.URL, srv.Client()).Refresh(context.Background(), nil, refreshInput())
			if err == nil {
				t.Fatal("expected error")
			}
			if errors.Is(err, valueobject.ErrRefreshRevoked) != tc.wantRevoked {
				t.Fatalf("err = %v, wantRevoked %v", err, tc.wantRevoked)
			}
			if strings.Contains(err.Error(), "rt-old-secret") || strings.Contains(err.Error(), "at-old-secret") {
				t.Fatalf("error leaked token material: %v", err)
			}
		})
	}
}

func TestRefreshEmptyClientIDNoRequest(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
	}))
	defer srv.Close()

	in := refreshInput()
	in.ClientID = ""
	_, err := NewRefresher(srv.URL, srv.Client()).Refresh(context.Background(), nil, in)
	if err == nil {
		t.Fatal("expected error for empty ClientID")
	}
	if hits != 0 {
		t.Fatalf("server saw %d requests, want 0", hits)
	}
	if strings.Contains(err.Error(), "rt-old-secret") || strings.Contains(err.Error(), "at-old-secret") {
		t.Fatalf("error leaked token material: %v", err)
	}
}
