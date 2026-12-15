package codexsearch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSearchRequestShape(t *testing.T) {
	for _, base := range []string{"/backend-api/codex", "/backend-api/codex/responses"} {
		t.Run(base, func(t *testing.T) {
			var sawPath, sawAuth, sawOriginator, sawAccount, sawSession, sawThread, sawReqID string
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sawPath = r.URL.Path
				sawAuth = r.Header.Get("Authorization")
				sawOriginator = r.Header.Get("originator")
				sawAccount = r.Header.Get("ChatGPT-Account-ID")
				sawSession = r.Header.Get("session-id")
				sawThread = r.Header.Get("thread-id")
				sawReqID = r.Header.Get("x-client-request-id")
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"output":"ok","results":[]}`))
			}))
			defer srv.Close()

			res, err := (&Client{HTTP: srv.Client()}).Search(context.Background(), Request{
				Endpoint: srv.URL + base, Token: "tok-1", AccountID: "acct-1",
				Model: "gpt-5-codex", Query: "latest Go release", SessionID: "conv-1",
			})
			if err != nil {
				t.Fatal(err)
			}
			if res.Output != "ok" {
				t.Fatalf("output = %q", res.Output)
			}
			if sawPath != "/backend-api/codex/alpha/search" {
				t.Fatalf("path = %q", sawPath)
			}
			if body["id"] != "conv-1" || body["model"] != "gpt-5-codex" {
				t.Fatalf("body = %#v", body)
			}
			cmds, _ := body["commands"].(map[string]any)
			queries, _ := cmds["search_query"].([]any)
			if len(queries) != 1 || queries[0].(map[string]any)["q"] != "latest Go release" {
				t.Fatalf("commands = %#v", body["commands"])
			}
			if sawAuth != "Bearer tok-1" || sawOriginator != "codex_cli_rs" || sawAccount != "acct-1" {
				t.Fatalf("headers auth=%q originator=%q account=%q", sawAuth, sawOriginator, sawAccount)
			}
			if sawSession != "conv-1" || sawThread != "conv-1" || sawReqID != "conv-1" {
				t.Fatalf("session headers %q %q %q", sawSession, sawThread, sawReqID)
			}
		})
	}
}

func TestSearchMintsSessionIDAndMapsResults(t *testing.T) {
	var sawID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		sawID, _ = body["id"].(string)
		_, _ = w.Write([]byte(`{"output":"summary","results":[
			{"type":"text_result","ref_id":"t0","url":"https://a.test","title":"A","snippet":"sa"},
			{"type":"text_result","url":"","title":"no url"},
			{"type":"image_result","url":"https://img.test","title":"I"},
			{"type":"future_kind","url":"https://x.test","extra":{"k":1}}
		]}`))
	}))
	defer srv.Close()

	res, err := (&Client{HTTP: srv.Client()}).Search(context.Background(), Request{
		Endpoint: srv.URL + "/codex", Token: "t", Model: "m", Query: "q",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sawID, "nusashell-search-") || len(sawID) != len("nusashell-search-")+16 {
		t.Fatalf("minted id = %q", sawID)
	}
	if res.Output != "summary" || len(res.Results) != 1 {
		t.Fatalf("res = %+v", res)
	}
	if res.Results[0] != (Result{Title: "A", URL: "https://a.test", Snippet: "sa"}) {
		t.Fatalf("result = %+v", res.Results[0])
	}
}

func TestSearchResultsAbsentNullEmpty(t *testing.T) {
	for _, results := range []string{"", `,"results":null`, `,"results":[]`} {
		body := `{"output":"ok"` + results + `}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		res, err := (&Client{HTTP: srv.Client()}).Search(context.Background(), Request{
			Endpoint: srv.URL, Token: "t", Model: "m", Query: "q",
		})
		srv.Close()
		if err != nil || len(res.Results) != 0 {
			t.Fatalf("body %s: res=%+v err=%v", body, res, err)
		}
	}
}

func TestSearchErrorShapes(t *testing.T) {
	t.Run("401 redacts the token", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"bad token tok-secret-1 here"}`))
		}))
		defer srv.Close()
		_, err := (&Client{HTTP: srv.Client()}).Search(context.Background(), Request{
			Endpoint: srv.URL, Token: "tok-secret-1", Model: "m", Query: "q",
		})
		if err == nil || !strings.Contains(err.Error(), "[token]") || strings.Contains(err.Error(), "tok-secret-1") {
			t.Fatalf("err = %v", err)
		}
		if !strings.HasPrefix(err.Error(), "chatgpt search answered 401: ") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("500 body is cut at 300 bytes", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(strings.Repeat("x", 1000)))
		}))
		defer srv.Close()
		_, err := (&Client{HTTP: srv.Client()}).Search(context.Background(), Request{
			Endpoint: srv.URL, Token: "t", Model: "m", Query: "q",
		})
		if err == nil {
			t.Fatal("expected an error")
		}
		// prefix + status + ": " + 300 body bytes
		if len(err.Error()) > len("chatgpt search answered 500: ")+300 {
			t.Fatalf("err len = %d: %q", len(err.Error()), err.Error()[:80])
		}
	})

	t.Run("malformed JSON", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{not json`))
		}))
		defer srv.Close()
		_, err := (&Client{HTTP: srv.Client()}).Search(context.Background(), Request{
			Endpoint: srv.URL, Token: "t", Model: "m", Query: "q",
		})
		if err == nil || !strings.Contains(err.Error(), "chatgpt search answer is malformed") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("missing or non-string output", func(t *testing.T) {
		for _, body := range []string{`{"results":[]}`, `{"output":42}`, `{"output":null}`, `{}`} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			_, err := (&Client{HTTP: srv.Client()}).Search(context.Background(), Request{
				Endpoint: srv.URL, Token: "t", Model: "m", Query: "q",
			})
			srv.Close()
			if err == nil || err.Error() != "chatgpt search answer has no output" {
				t.Fatalf("body %s: err = %v", body, err)
			}
		}
	})
}

func TestSearchRequiresModelAndQuery(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()
	for _, r := range []Request{
		{Endpoint: srv.URL, Token: "t", Query: "q"},
		{Endpoint: srv.URL, Token: "t", Model: "m"},
	} {
		_, err := (&Client{HTTP: srv.Client()}).Search(context.Background(), r)
		if err == nil {
			t.Fatalf("%+v: expected an error", r)
		}
	}
	if called {
		t.Fatal("a request was sent for an incomplete Request")
	}
}
