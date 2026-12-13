package benchmark

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

type arenaRow struct {
	ModelName string  `json:"model_name"`
	Rating    float64 `json:"rating"`
	Publish   string  `json:"leaderboard_publish_date"`
}

func arenaPageJSON(rows []arenaRow, total int, partial bool) string {
	wrapped := make([]map[string]any, 0, len(rows))
	for i, r := range rows {
		wrapped = append(wrapped, map[string]any{
			"row_idx": i,
			"row": map[string]any{
				"model_name":               r.ModelName,
				"rating":                   r.Rating,
				"leaderboard_publish_date": r.Publish,
			},
			"truncated_cells": []int{},
		})
	}
	raw, _ := json.Marshal(map[string]any{
		"rows":              wrapped,
		"num_rows_total":    total,
		"num_rows_per_page": len(rows),
		"partial":           partial,
	})
	return string(raw)
}

// arenaServer implements the filter contract: it slices the full row set
// by the request's offset/length and records every query.
func arenaServer(all []arenaRow, total int, seen *[]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*seen = append(*seen, r.URL.RawQuery)
		if r.URL.Path != "/filter" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		q := r.URL.Query()
		offset, _ := strconv.Atoi(q.Get("offset"))
		length, _ := strconv.Atoi(q.Get("length"))
		end := offset + length
		if end > len(all) {
			end = len(all)
		}
		var rows []arenaRow
		if offset < len(all) {
			rows = all[offset:end]
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(arenaPageJSON(rows, total, false)))
	}))
}

func arenaRows(n int) []arenaRow {
	rows := make([]arenaRow, n)
	for i := range rows {
		rows[i] = arenaRow{
			ModelName: fmt.Sprintf("Model %d", i),
			Rating:    float64(1500 - i),
			Publish:   "2026-11-22",
		}
	}
	return rows
}

func TestArenaFetchPages(t *testing.T) {
	all := arenaRows(150)
	all[0] = arenaRow{"Gemini 4 Carbon (High)", 1538.9, "2026-11-22"}
	var seen []string
	srv := arenaServer(all, 150, &seen)
	defer srv.Close()

	got, err := NewArena(srv.URL, srv.Client()).Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(got.Entries) != 150 {
		t.Fatalf("entries = %d, want 150 across two pages", len(got.Entries))
	}
	if len(seen) != 2 {
		t.Fatalf("requests = %d, want 2 pages: %v", len(seen), seen)
	}
	q, _ := url.ParseQuery(seen[0])
	if q.Get("dataset") != "lmarena-ai/leaderboard-dataset" || q.Get("config") != "text" ||
		q.Get("split") != "latest" || q.Get("where") != `"category"='overall'` ||
		q.Get("length") != "100" || q.Get("offset") != "0" {
		t.Fatalf("filter query = %v", q)
	}
	q2, _ := url.ParseQuery(seen[1])
	if q2.Get("offset") != "100" {
		t.Fatalf("second page offset = %q, want 100", q2.Get("offset"))
	}
	if got.UpstreamDate != "2026-11-22" {
		t.Fatalf("upstream date = %q", got.UpstreamDate)
	}
	e := got.Entries[0]
	if e.Source != valueobject.SourceArena || e.ModelDisplay != "Gemini 4 Carbon (High)" ||
		e.Key != "4 carbon gemini" || e.Effort != enum.EffortHigh ||
		e.Score != 1538.9 || e.Agent != "" || e.Submitted != "2026-11-22" {
		t.Fatalf("entry = %+v", e)
	}
}

func TestArenaFetchReportsFailingPage(t *testing.T) {
	stubRetryTiming(t, []time.Duration{time.Millisecond}, time.Second)
	all := arenaRows(150)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		offset, _ := strconv.Atoi(q.Get("offset"))
		if offset == 0 {
			_, _ = w.Write([]byte(arenaPageJSON(all[:100], 150, false)))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	_, err := NewArena(srv.URL, srv.Client()).Fetch(context.Background())
	if err == nil {
		t.Fatal("expected error when page 2 fails")
	}
	msg := err.Error()
	if !strings.Contains(msg, "arena: page 2 failed") || !strings.Contains(msg, "HTTP 400") {
		t.Fatalf("error = %q, want the failing page named", msg)
	}
	if strings.Contains(msg, srv.URL) || strings.Contains(msg, "?") {
		t.Fatalf("error %q leaks the URL", msg)
	}
}

func TestArenaFetchPartialIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(arenaPageJSON([]arenaRow{{"M", 100, "2026-11-22"}}, 500, true)))
	}))
	defer srv.Close()
	if _, err := NewArena(srv.URL, srv.Client()).Fetch(context.Background()); err == nil {
		t.Fatal("partial page must fail the fetch")
	}
}

func TestArenaFetchEmptyIsValid(t *testing.T) {
	var seen []string
	srv := arenaServer(nil, 0, &seen)
	defer srv.Close()
	got, err := NewArena(srv.URL, srv.Client()).Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(got.Entries) != 0 {
		t.Fatalf("entries = %d, want 0", len(got.Entries))
	}
	if len(seen) != 1 {
		t.Fatalf("requests = %d, want 1", len(seen))
	}
}
