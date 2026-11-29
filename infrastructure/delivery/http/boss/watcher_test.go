package boss

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appboss "github.com/jahrulnr/nusashell/application/boss"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	repoboss "github.com/jahrulnr/nusashell/infrastructure/repository/boss"
	"github.com/jahrulnr/nusashell/infrastructure/service/watch"
)

func startWatcherHTTP(t *testing.T, path string) (*appboss.App, *httptest.Server) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	app := appboss.New(appboss.Deps{
		Watchers: repoboss.NewWatchers(path), Probe: watch.New(),
		Settings: func() (config.BossConfig, error) { return config.BossConfig{Heartbeat: "off"}, nil },
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	app.Start(ctx) // restore + load are synchronous; the canceled loops exit
	r := gin.New()
	Register(r.Group("/api"), app)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return app, srv
}

func watcherRequest(t *testing.T, srv *httptest.Server, method, path, body string, want int) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != want {
		t.Fatalf("%s %s: status %d, want %d; body %s", method, path, resp.StatusCode, want, raw)
	}
	return raw
}

func watcherProblem(t *testing.T, raw []byte, code, detail string) {
	t.Helper()
	var p struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatalf("problem body %s: %v", raw, err)
	}
	if p.Code != code || p.Detail != detail {
		t.Fatalf("problem = %+v, want code %q detail %q", p, code, detail)
	}
}

func TestWatcherCatalogAndCRUDUseSafeChecks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watchers.json")
	_, srv := startWatcherHTTP(t, path)
	raw := watcherRequest(t, srv, http.MethodGet, "/api/boss/watchers/catalog", "", http.StatusOK)
	var catalog struct {
		Data []appboss.WatcherCheck `json:"data"`
	}
	if err := json.Unmarshal(raw, &catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog.Data) != 2 || catalog.Data[0].ID != "tcp" || catalog.Data[1].ID != "url" ||
		catalog.Data[0].Label != "TCP port" || catalog.Data[1].Label != "URL health" {
		t.Fatalf("catalog = %+v", catalog.Data)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("catalog touched watcher storage: %v", err)
	}

	for _, tc := range []struct{ body, detail string }{
		{`{"name":"old","check":"command","target":"touch /tmp/never"}`, "check is tcp or url"},
		{`{"name":"old","check":"path","target":"/tmp"}`, "check is tcp or url"},
		{`{"name":"old","check":"tcp","target":"localhost"}`, "a TCP check needs host:port with a numeric port from 1 to 65535"},
		{`{"name":"old","check":"tcp","target":"localhost:65536"}`, "a TCP check needs host:port with a numeric port from 1 to 65535"},
		{`{"name":"old","check":"url","target":"file:///tmp/x"}`, "a URL check needs an http or https URL"},
	} {
		raw = watcherRequest(t, srv, http.MethodPost, "/api/boss/watchers", tc.body, http.StatusBadRequest)
		watcherProblem(t, raw, "invalid_argument", tc.detail)
	}
	raw = watcherRequest(t, srv, http.MethodPost, "/api/boss/watchers", `{"name":"x","check":"tcp","target":"localhost:80","bogus":true}`, http.StatusBadRequest)
	watcherProblem(t, raw, "invalid_argument", "body must be a single JSON document matching the schema")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("refused requests wrote watcher storage: %v", err)
	}

	watcherRequest(t, srv, http.MethodPost, "/api/boss/watchers", `{"name":"database","check":"tcp","target":"127.0.0.1:5432"}`, http.StatusCreated)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("healthy")) }))
	defer up.Close()
	body, _ := json.Marshal(map[string]any{"name": "site", "check": "url", "target": up.URL})
	watcherRequest(t, srv, http.MethodPost, "/api/boss/watchers", string(body), http.StatusCreated)
	raw = watcherRequest(t, srv, http.MethodPost, "/api/boss/watchers", `{"name":"database","check":"url","target":"https://example.com"}`, http.StatusConflict)
	var problem struct{ Code string }
	_ = json.Unmarshal(raw, &problem)
	if problem.Code != "conflict" {
		t.Fatalf("duplicate problem = %s", raw)
	}

	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw = watcherRequest(t, srv, http.MethodPatch, "/api/boss/watchers/database", `{"check":"command","target":"true"}`, http.StatusBadRequest)
	watcherProblem(t, raw, "invalid_argument", "check is tcp or url")
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("refused command edit changed the watcher store")
	}
	watcherRequest(t, srv, http.MethodPatch, "/api/boss/watchers/database", `{"target":"127.0.0.1:5433","every":"1m"}`, http.StatusOK)
	raw = watcherRequest(t, srv, http.MethodPost, "/api/boss/watchers/site/run", "", http.StatusOK)
	var ran appboss.WatcherView
	if err := json.Unmarshal(raw, &ran); err != nil {
		t.Fatal(err)
	}
	if ran.Status != "ok" || !strings.HasPrefix(ran.Detail, "HTTP 200\nhealthy") {
		t.Fatalf("real URL run = %+v", ran)
	}
	watcherRequest(t, srv, http.MethodDelete, "/api/boss/watchers/database", "", http.StatusNoContent)
	watcherRequest(t, srv, http.MethodDelete, "/api/boss/watchers/site", "", http.StatusNoContent)
}

func TestLegacyWatcherHTTPIsReadAndDeleteOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watchers.json")
	created := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	record := map[string]any{"id": "wa_old", "name": "old", "check": "command", "target": "printf old > proof.txt",
		"every": (5 * time.Minute).Nanoseconds(), "fireOn": "fail", "wake": "now", "enabled": true, "status": "firing",
		"detail": "old output", "digest": "old-digest", "lastRunAt": created.Add(time.Hour), "firingSince": created.Add(time.Hour),
		"createdAt": created, "updatedAt": created.Add(2 * time.Minute)}
	raw, err := json.Marshal([]any{record})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	_, srv := startWatcherHTTP(t, path)

	raw = watcherRequest(t, srv, http.MethodGet, "/api/boss/watchers", "", http.StatusOK)
	var list struct {
		Data []appboss.WatcherView `json:"data"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 || list.Data[0].Check != "command" || list.Data[0].Status != "unsupported" || list.Data[0].Enabled || list.Data[0].Running {
		t.Fatalf("legacy list = %+v", list.Data)
	}
	raw = watcherRequest(t, srv, http.MethodGet, "/api/boss/watchers/old", "", http.StatusOK)
	var got appboss.WatcherView
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Target != "printf old > proof.txt" || got.Detail != "Command watchers are disabled. Recreate this check from the TCP or URL catalog." {
		t.Fatalf("legacy detail = %+v", got)
	}

	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, request := range []struct{ method, body string }{
		{http.MethodPatch, `{"enabled":true}`},
		{http.MethodPatch, `{"note":"edit"}`},
	} {
		raw = watcherRequest(t, srv, request.method, "/api/boss/watchers/old", request.body, http.StatusConflict)
		watcherProblem(t, raw, "conflict", "this watcher is unsupported; delete it and recreate it from the catalog")
	}
	raw = watcherRequest(t, srv, http.MethodPost, "/api/boss/watchers/old/run", "", http.StatusConflict)
	watcherProblem(t, raw, "conflict", "this watcher is unsupported; delete it and recreate it from the catalog")
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("refused legacy mutation changed the watcher store")
	}
	watcherRequest(t, srv, http.MethodDelete, "/api/boss/watchers/old", "", http.StatusNoContent)
	raw = watcherRequest(t, srv, http.MethodGet, "/api/boss/watchers", "", http.StatusOK)
	if err := json.Unmarshal(raw, &list); err != nil || len(list.Data) != 0 {
		t.Fatalf("legacy delete = %s, %v", raw, err)
	}
}
