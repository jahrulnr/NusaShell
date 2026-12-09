package telemetry

import (
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	apptelemetry "github.com/jahrulnr/nusashell/application/telemetry"
	repolog "github.com/jahrulnr/nusashell/infrastructure/repository/log"
	"github.com/jahrulnr/nusashell/infrastructure/system/serverlog"
)

// surfacesRouter wires the real app over a seeded ring, a real
// diagnostic log in a temp dir, and a temp storage tree.
func surfacesRouter(t *testing.T) *gin.Engine {
	t.Helper()
	ring := serverlog.New(5000)
	log := slog.New(ring.Handler(slog.NewTextHandler(discardWriter{}, nil)))
	log.Info("server starting", "port", 8080)
	log.Warn("careful now", "room", "kitchen")
	log.Error("boom", "secret", "sk-1234567890abcdefghij")

	logDir := t.TempDir()
	dlog, err := repolog.New(filepath.Join(logDir, "logs"), repolog.Options{MaxLines: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dlog.Close() })
	for _, rec := range []struct{ kind string }{
		{"provider.request"}, {"provider.response"}, {"send.ok"}, {"provider.error"},
	} {
		if err := dlog.Append(t.Context(), rec.kind, map[string]any{"status": 200}); err != nil {
			t.Fatal(err)
		}
	}

	storage := t.TempDir()
	if err := os.WriteFile(filepath.Join(storage, "nusashell.db"), []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(storage, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storage, "conversations", "meta"), []byte("01234"), 0o644); err != nil {
		t.Fatal(err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), apptelemetry.New(apptelemetry.Options{
		Logs: dlog, Ring: ring, StorageDir: storage, Version: "1.2.3-test",
	}))
	return r
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

func TestServerLogRoute(t *testing.T) {
	r := surfacesRouter(t)
	code, body := do(t, r, "/api/telemetry/server-log")
	if code != 200 {
		t.Fatalf("server-log = %d %v", code, body)
	}
	if body["capacity"] != float64(5000) {
		t.Fatalf("capacity = %v", body["capacity"])
	}
	if body["startedAt"] == nil || body["startedAt"] == "" {
		t.Fatalf("startedAt = %v", body["startedAt"])
	}
	counts, _ := body["counts"].(map[string]any)
	if counts["info"] != float64(1) || counts["warn"] != float64(1) || counts["error"] != float64(1) || counts["debug"] != float64(0) {
		t.Fatalf("counts = %v", counts)
	}
	entries, _ := body["entries"].([]any)
	if len(entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(entries))
	}
	top := entries[0].(map[string]any)
	if top["level"] != "ERROR" || top["message"] != "boom" {
		t.Fatalf("newest entry: %v", top)
	}
	// The secret attr value is redacted in the ring.
	attrs, _ := top["attrs"].([]any)
	secretVal := ""
	for _, a := range attrs {
		am := a.(map[string]any)
		if am["key"] == "secret" {
			secretVal, _ = am["value"].(string)
		}
	}
	if secretVal == "" || strings.Contains(secretVal, "sk-1234") {
		t.Fatalf("secret attr = %q, want a redacted mask", secretVal)
	}
	// seq/at presence and level filter.
	if top["seq"] == nil || top["at"] == nil {
		t.Fatalf("seq/at missing: %v", top)
	}
	code, body = do(t, r, "/api/telemetry/server-log?level=warn")
	if code != 200 {
		t.Fatalf("level filter = %d", code)
	}
	entries, _ = body["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("warn+ entries = %d, want 2", len(entries))
	}
	// Text filter over attrs.
	code, body = do(t, r, "/api/telemetry/server-log?q=KITCHEN")
	entries, _ = body["entries"].([]any)
	if len(entries) != 1 || entries[0].(map[string]any)["message"] != "careful now" {
		t.Fatalf("q entries = %v", entries)
	}
	// Paging: limit 1 twice via before.
	_, page1 := do(t, r, "/api/telemetry/server-log?limit=1")
	next1, _ := page1["next"].(float64)
	if next1 == 0 {
		t.Fatalf("page1 next = %v, want a seq", page1["next"])
	}
	_, page2 := do(t, r, "/api/telemetry/server-log?limit=1&before="+jsonNumber(next1))
	entries2, _ := page2["entries"].([]any)
	if len(entries2) != 1 || entries2[0].(map[string]any)["level"] != "WARN" {
		t.Fatalf("page2 = %v", entries2)
	}
}

func TestDiagnosticsRoute(t *testing.T) {
	r := surfacesRouter(t)
	code, body := do(t, r, "/api/telemetry/diagnostics?limit=2")
	if code != 200 {
		t.Fatalf("diagnostics = %d %v", code, body)
	}
	entries, _ := body["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2 (limit)", len(entries))
	}
	top := entries[0].(map[string]any)
	if top["kind"] != "provider.error" {
		t.Fatalf("newest = %v, want provider.error", top)
	}
	data, _ := top["data"].(map[string]any)
	if data["status"] != float64(200) {
		t.Fatalf("data must ride as raw JSON: %v", top["data"])
	}
	if body["next"] == nil {
		t.Fatalf("full page next = nil, want a timestamp")
	}
	// Kinds only on the first page.
	kinds, _ := body["kinds"].([]any)
	if len(kinds) != 4 {
		t.Fatalf("kinds = %v, want 4 kinds on first page", kinds)
	}
	next := body["next"].(string)
	code, body = do(t, r, "/api/telemetry/diagnostics?limit=2&before="+url.QueryEscape(next))
	if code != 200 {
		t.Fatalf("page2 = %d %v", code, body)
	}
	if kinds2, _ := body["kinds"].([]any); len(kinds2) != 0 {
		t.Fatalf("kinds on later page = %v, want []", kinds2)
	}
	entries, _ = body["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("page2 entries = %d, want 2", len(entries))
	}
	// Kind prefix filter.
	code, body = do(t, r, "/api/telemetry/diagnostics?kind=provider.")
	entries, _ = body["entries"].([]any)
	if len(entries) != 3 {
		t.Fatalf("provider. entries = %d, want 3", len(entries))
	}
}

func TestSystemRoute(t *testing.T) {
	r := surfacesRouter(t)
	code, body := do(t, r, "/api/telemetry/system")
	if code != 200 {
		t.Fatalf("system = %d %v", code, body)
	}
	if body["version"] != "1.2.3-test" || body["goVersion"] == "" || body["os"] == "" || body["arch"] == "" {
		t.Fatalf("identity: %v %v %v", body["version"], body["goVersion"], body["os"])
	}
	if body["pid"] == nil || body["goroutines"] == nil || body["heapAlloc"] == nil {
		t.Fatalf("runtime fields missing: %v", body)
	}
	if body["storageTotal"] != float64(15) {
		t.Fatalf("storageTotal = %v, want 15 (10 db + 5 conv)", body["storageTotal"])
	}
	storage, _ := body["storage"].([]any)
	if len(storage) != 2 {
		t.Fatalf("storage = %v, want database+conversations", storage)
	}
	found := map[string]bool{}
	for _, s := range storage {
		found[s.(map[string]any)["name"].(string)] = true
	}
	if !found["database"] || !found["conversations"] {
		t.Fatalf("storage parts = %v", storage)
	}
	if body["measuredAt"] == nil || body["startedAt"] == nil {
		t.Fatalf("times missing: %v %v", body["startedAt"], body["measuredAt"])
	}
}

func TestSurfaceBadParams(t *testing.T) {
	r := surfacesRouter(t)
	for _, path := range []string{
		"/api/telemetry/server-log?level=trace",
		"/api/telemetry/server-log?before=-1",
		"/api/telemetry/server-log?before=abc",
		"/api/telemetry/server-log?limit=0",
		"/api/telemetry/server-log?limit=x",
		"/api/telemetry/diagnostics?before=not-a-time",
		"/api/telemetry/diagnostics?limit=-1",
		"/api/telemetry/diagnostics?limit=1.5",
	} {
		code, body := do(t, r, path)
		if code != 400 {
			t.Errorf("%s = %d %v, want 400", path, code, body)
		}
	}
}
