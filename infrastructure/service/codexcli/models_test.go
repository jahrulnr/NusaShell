package codexcli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

func TestListModelsRequestShape(t *testing.T) {
	var gotPath, gotQuery, gotAuth, gotAccount, gotOriginator, gotSKU, gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.Query().Get("client_version")
		gotAuth = r.Header.Get("Authorization")
		gotAccount = r.Header.Get("ChatGPT-Account-ID")
		gotOriginator = r.Header.Get("originator")
		gotSKU = r.Header.Get("OAI-Product-Sku")
		gotUA = r.Header.Get("User-Agent")
		w.Write([]byte(`{"models":[{"slug":"gpt-a"}]}`))
	}))
	defer srv.Close()

	if _, err := ListModels(context.Background(), nil, srv.URL, "tok-1", "acct-1"); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/models" || gotQuery != ClientVersion {
		t.Fatalf("path=%q client_version=%q", gotPath, gotQuery)
	}
	if gotAuth != "Bearer tok-1" || gotAccount != "acct-1" {
		t.Fatalf("auth=%q account=%q", gotAuth, gotAccount)
	}
	if gotOriginator != "codex_cli_rs" || gotSKU != "codex" {
		t.Fatalf("originator=%q sku=%q", gotOriginator, gotSKU)
	}
	if gotUA != wire.UserAgent() {
		t.Fatalf("User-Agent = %q, want %q", gotUA, wire.UserAgent())
	}

	if _, err := ListModels(context.Background(), nil, srv.URL, "tok-1", ""); err != nil {
		t.Fatal(err)
	}
	if gotAccount != "" {
		t.Fatalf("ChatGPT-Account-ID sent with empty accountID: %q", gotAccount)
	}
}

func TestListModelsDecodesEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"models":[
			{"slug":"gpt-a","display_name":"GPT A","context_window":200000,"supported_in_api":true},
			{"slug":"gpt-b","context_window":0,"max_context_window":300000,"supported_in_api":true},
			{"slug":"gpt-hidden","supported_in_api":false}
		]}`))
	}))
	defer srv.Close()

	infos, err := ListModels(context.Background(), nil, srv.URL, "tok", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 3 {
		t.Fatalf("got %d ModelInfo values, want 3 (filter lives in the catalog)", len(infos))
	}
	if infos[0].Slug != "gpt-a" || infos[1].MaxContextWindow != 300000 || infos[2].SupportedInAPI {
		t.Fatalf("unexpected decode: %+v", infos)
	}
}

func TestListModelsStatusErrorHidesBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"error":"secret-body-detail"}`))
	}))
	defer srv.Close()

	_, err := ListModels(context.Background(), nil, srv.URL, "tok", "")
	if err == nil || err.Error() != "codex models: status 403" {
		t.Fatalf("err = %v", err)
	}
}

func TestListModelsDecodeError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`not json`))
	}))
	defer srv.Close()

	_, err := ListModels(context.Background(), nil, srv.URL, "tok", "")
	if err == nil || err.Error() != "codex models: decode answer" {
		t.Fatalf("err = %v", err)
	}
}
