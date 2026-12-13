package benchmark

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const swebenchFixture = `{
  "leaderboards": [
    {"name": "Lite", "results": [
      {"agent": "LiteAgent", "model_display": "Lite Model", "resolved": 99.9, "date": "2026-01-01", "tags": ["Model: lite-1"]}
    ]},
    {"name": "Verified", "results": [
      {"agent": "AgentB", "model_display": "Claude Sonnet 4.5", "resolved": 70.0, "date": "2026-02-01", "tags": ["Model: claude-sonnet-4-5", "Org: Anthropic", "System: Attempts - 1"]},
      {"agent": "AgentA", "model_display": "Claude Sonnet 4.5", "resolved": 72.5, "date": "2026-02-26", "tags": ["Model: claude-sonnet-4-5"]},
      {"agent": "MultiAgent", "model_display": "Multiple", "resolved": 80.0, "date": "2026-02-20", "tags": ["Model: m1", "Model: m2"]},
      {"agent": "SecretAgent", "model_display": "Undisclosed", "resolved": 75.0, "date": "2026-02-21", "tags": []},
      {"agent": "Ensemble", "model_display": "Ensemble Model", "resolved": 76.0, "date": "2026-02-22", "tags": ["Model: m1", "Model: m2", "Model: m3"]},
      {"agent": "DisplayOnly", "model_display": "Tools + Claude 3.7 Sonnet", "resolved": 63.2, "date": "2026-02-10", "tags": []},
      {"agent": "NewestAgent", "model_display": "GPT-5", "resolved": 65.0, "date": "2026-03-01", "tags": ["Model: gpt-5"]}
    ]}
  ]
}`

func TestSwebenchFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(swebenchFixture))
	}))
	defer srv.Close()

	f := NewSwebench(srv.URL, srv.Client())
	got, err := f.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got.UpstreamDate != "2026-03-01" {
		t.Fatalf("upstream date = %q, want max Verified date 2026-03-01", got.UpstreamDate)
	}
	// Kept: two Claude Sonnet 4.5 rows (dedupe is the domain's job, not
	// the adapter's), DisplayOnly with no Model: tag, GPT-5.
	// Dropped: Lite split, Multiple, Undisclosed, multi-Model: Ensemble.
	if len(got.Entries) != 4 {
		t.Fatalf("entries = %d, want 4: %+v", len(got.Entries), got.Entries)
	}
	for _, e := range got.Entries {
		if e.Source != valueobject.SourceSwebench {
			t.Fatalf("entry source = %q", e.Source)
		}
		switch e.ModelDisplay {
		case "Claude Sonnet 4.5":
			if e.Key != "4 5 claude sonnet" {
				t.Fatalf("key = %q", e.Key)
			}
		case "Tools + Claude 3.7 Sonnet":
			if e.Agent != "DisplayOnly" || e.Score != 63.2 {
				t.Fatalf("display-only entry = %+v", e)
			}
		case "GPT-5":
		default:
			t.Fatalf("unexpected entry %+v", e)
		}
	}
}

func TestSwebenchFetchHTTPError(t *testing.T) {
	stubRetryTiming(t, []time.Duration{time.Millisecond, time.Millisecond}, time.Second)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	if _, err := NewSwebench(srv.URL, srv.Client()).Fetch(context.Background()); err == nil {
		t.Fatal("expected error on 500")
	}
}

func TestSwebenchFetchBadJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv.Close()
	if _, err := NewSwebench(srv.URL, srv.Client()).Fetch(context.Background()); err == nil {
		t.Fatal("expected decode error")
	}
}

func TestSwebenchFetchNoVerified(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"leaderboards":[{"name":"Lite","results":[]}]}`))
	}))
	defer srv.Close()
	got, err := NewSwebench(srv.URL, srv.Client()).Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(got.Entries) != 0 || got.UpstreamDate != "" {
		t.Fatalf("got %+v, want empty fetch", got)
	}
}
