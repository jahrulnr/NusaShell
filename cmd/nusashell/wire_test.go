package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	appprofile "github.com/jahrulnr/nusashell/application/profile"
	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	wsconversation "github.com/jahrulnr/nusashell/infrastructure/delivery/websocket/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/redact"
	repolog "github.com/jahrulnr/nusashell/infrastructure/repository/log"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// testCredentials resolves bearer material the way the production seam
// does for these fixtures — the stored api key or oauth access token,
// never a refresh.
type testCredentials struct{}

func (testCredentials) CredentialFor(_ context.Context, p *aggregate.Provider, _ string) (appprovider.Bearer, error) {
	c := p.Credential()
	if c.Kind() == enum.CredentialAPIKey {
		return appprovider.Bearer{Token: c.APIKey()}, nil
	}
	if t, ok := c.OAuth(); ok {
		return appprovider.Bearer{Token: t.AccessToken, AccountID: t.Account.ID}, nil
	}
	return appprovider.Bearer{}, nil
}

// composeTest is compose for tests: it fails the test on error and
// closes the workload supervisor — and with it the instance slice —
// on cleanup.
func composeTest(t *testing.T, cfg config.Config, secrets *reposecret.Store, configPath, workspaceRoot string, credentials appprovider.CredentialResolver) *engine {
	t.Helper()
	eng, err := compose(cfg, secrets, configPath, workspaceRoot, credentials)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(eng.workloads.Close)
	return eng
}

// The local driver's fallback root is the delivery's workspace root —
// never the process cwd, which a "" value would silently resolve to
// inside CheckRoot.
func TestLocalEnvironmentBindsDeliveryWorkspaceRoot(t *testing.T) {
	bundle := localEnvironment("/srv/root", nil, nil, nil, nil)
	if got := bundle.FallbackRoot(); got != "/srv/root" {
		t.Fatalf("FallbackRoot = %q, want /srv/root", got)
	}
	if bundle.Workspace() != nil {
		t.Fatal("Workspace store should pass through untouched")
	}
}

func TestComposeRejectsEmptyWorkspaceRoot(t *testing.T) {
	if _, err := compose(config.Config{}, nil, "", "", testCredentials{}); err == nil {
		t.Fatal("compose with an empty workspace root must fail")
	}
}

func TestExistingLearnedRootIsSweptInObserveWithoutBeingCreated(t *testing.T) {
	storage := t.TempDir()
	if got, err := learnedSkillRoot("observe", storage); err != nil || got != filepath.Join(storage, "skills") {
		t.Fatalf("missing root = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(storage, "skills")); !os.IsNotExist(err) {
		t.Fatalf("observe created the learned root: %v", err)
	}
	skillDir := filepath.Join(storage, "skills", "demo")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(skillDir, ".skill-orphan")
	if err := os.WriteFile(orphan, []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := learnedSkillRoot("observe", storage); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("observe left the orphan temp: %v", err)
	}
}

func TestComposeInstallsAndRegistersSkills(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.NewConfig()
	cfg.Storage.Dir = t.TempDir()
	cfg.Skills.Improvement = "off"
	eng := composeTest(t, cfg, nil, "", t.TempDir(), testCredentials{})
	t.Cleanup(func() { eng.conversations.Shutdown(t.Context()); eng.logger.Close() })
	if eng.boardRepo == nil || eng.boardFiles == nil {
		t.Fatal("compose did not wire the board repository and file store")
	}
	schemas, err := eng.conversations.ToolSchemas(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	permissions := map[string]enum.ToolPermission{}
	for _, schema := range schemas {
		permissions[schema.Name()] = schema.Permission()
	}
	if permissions["skills"] != enum.ToolPermissionGeneral || permissions["read_skill"] != enum.ToolPermissionAgent {
		t.Fatalf("skills not registered: %v", permissions)
	}
	if permissions["update_plan"] != enum.ToolPermissionAgent {
		t.Fatalf("update_plan not registered agent-callable: %v", permissions)
	}
	if permissions["project_context"] != enum.ToolPermissionSystem {
		t.Fatalf("project_context not registered system-only: %v", permissions)
	}
	for _, name := range []string{"skill-creator", "nusashell", "coding-workflow", "playrole", "ai-provider-integration", "mcp-creator", "computer-use", "hatch-pet", "morning-brief", "quick-capture", "weekly-review", "ui-design", "server-ops", "data-analysis", "office-files", "office-writing"} {
		if _, err := os.Stat(filepath.Join(cfg.Storage.Dir, "builtin-skills", name, "SKILL.md")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(cfg.Storage.Dir, "skills")); !os.IsNotExist(err) {
		t.Fatalf("off created the learned skill root: %v", err)
	}
	off := eng.skillSurface("/srv/root")
	if off.Hook == nil || off.Page.Catalog == nil || off.Page.Ownership == nil || off.Page.Proposals == nil || off.Page.Decisions == nil || off.Page.Deletions == nil || off.Page.Writer == nil || off.Page.Budget == nil {
		t.Fatalf("off surface = %+v, want the always-mounted admin page and finished-turn gate", off)
	}
	const mediaGeneration = "media-generation"
	entry, _, err := off.Page.Catalog.Read(t.Context(), "", mediaGeneration)
	if err != nil || entry.Source != "builtin" {
		t.Fatalf("read %s = %+v, %v; want a builtin skill", mediaGeneration, entry, err)
	}
	for _, reference := range []string{"photography", "commercial-visuals", "photo-editing", "illustration-and-diagrams", "video", "music", "nusashell-tools"} {
		path := "references/" + reference + ".md"
		if text, err := off.Page.Resources.ReadResource(t.Context(), "", mediaGeneration, path); err != nil || strings.TrimSpace(text) == "" {
			t.Fatalf("read %s/%s = %q, %v; want a nonempty reference", mediaGeneration, path, text, err)
		}
	}
	launcher := "python3"
	if runtime.GOOS == "windows" {
		launcher += ".exe"
	}
	if _, err := os.Stat(filepath.Join(cfg.Storage.Dir, "runtimes", "bin", launcher)); err != nil {
		t.Fatal(err)
	}
}

// An explicit catalog_max_bytes of 0 is the owner's "no budget": the
// normalizer must not rewrite it to the absent-leaf default, and the zero
// must reach both the engine and the admin surface unchanged.
func TestExplicitZeroBudgetReachesTheSurface(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg, err := config.Validate([]byte(`{"skills":{"catalog_max_bytes":0}}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Skills.CatalogBudget() != 0 {
		t.Fatalf("explicit zero normalized to %d, want 0 (no budget)", cfg.Skills.CatalogBudget())
	}
	cfg.Storage.Dir = t.TempDir()
	configPath := writeConfigForTest(t, cfg)
	eng := composeTest(t, cfg, nil, configPath, t.TempDir(), testCredentials{})
	t.Cleanup(func() { eng.conversations.Shutdown(t.Context()); eng.logger.Close() })
	surface := eng.skillSurface("/srv/root")
	if surface.Page.Budget == nil {
		t.Fatal("admin page has no live budget reader")
	}
	if got := surface.Page.Budget(); got != 0 {
		t.Fatalf("admin page budget = %d, want fail-closed 0", got)
	}
}

func writeConfigForTest(t *testing.T, cfg config.Config) string {
	t.Helper()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The owner profile lives beside the config file, and every harness thread
// reads it through a system-only record.
func TestComposeWiresTheOwnerProfileBesideTheConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.NewConfig()
	cfg.Storage.Dir = t.TempDir()
	cfg.Skills.Improvement = "off"
	confDir := t.TempDir()
	eng := composeTest(t, cfg, nil, filepath.Join(confDir, "config.json"), t.TempDir(), testCredentials{})
	t.Cleanup(func() { eng.conversations.Shutdown(t.Context()); eng.logger.Close() })
	schemas, err := eng.conversations.ToolSchemas(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, schema := range schemas {
		if schema.Name() == "owner" {
			found = schema.Permission() == enum.ToolPermissionSystem
		}
	}
	if !found {
		t.Fatal("the owner record is not registered system-only")
	}
	soul := "Be brief."
	v, err := eng.profile.Update(t.Context(), appprofile.Edit{Soul: &soul})
	if err != nil || v.Dir != confDir {
		t.Fatalf("update = %+v, %v; want the config folder", v, err)
	}
	if raw, err := os.ReadFile(filepath.Join(confDir, "soul.md")); err != nil || string(raw) != "Be brief.\n" {
		t.Fatalf("soul.md = %q, %v", raw, err)
	}
}

func TestRedactWithoutBodiesProviderRequest(t *testing.T) {
	dir := t.TempDir()
	l, err := repolog.New(dir, repolog.Options{Redact: redact.WithoutBodies})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	secret := "sk-live-123456789012345678901234567890"
	payload := json.RawMessage([]byte(`{"model":"m","messages":[{"role":"user","content":"` + secret + `"}]}`))
	if err := l.Append(t.Context(), "provider.request", payload); err != nil {
		t.Fatal(err)
	}
	l.Close()

	raw, err := os.ReadFile(filepath.Join(dir, "active.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if strings.Contains(s, secret) {
		t.Fatal("request payload leaked into log")
	}
	if !strings.Contains(s, `"omitted":true`) {
		t.Fatalf("expected omitted marker, got %s", s)
	}
}

func TestRedactWithoutBodiesProviderResponseKeepsMeta(t *testing.T) {
	dir := t.TempDir()
	l, err := repolog.New(dir, repolog.Options{Redact: redact.WithoutBodies})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	if err := l.Append(t.Context(), "provider.response", map[string]any{
		"status": 200, "request_id": "req-1", "body": json.RawMessage(`{"choices":[]}`),
	}); err != nil {
		t.Fatal(err)
	}
	l.Close()

	raw, _ := os.ReadFile(filepath.Join(dir, "active.jsonl"))
	s := string(raw)
	if !strings.Contains(s, `"request_id":"req-1"`) || strings.Contains(s, `"choices"`) {
		t.Fatalf("response meta should survive without body: %s", s)
	}
}

func TestRedactWithoutBodiesOmitsConversationAndStream(t *testing.T) {
	dir := t.TempDir()
	l, err := repolog.New(dir, repolog.Options{Redact: redact.WithoutBodies})
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct {
		kind  string
		value any
	}{
		{"provider.request", json.RawMessage(`{"messages":[{"content":"conversation-marker"}]}`)},
		{"provider.response", map[string]any{"request_id": "req-1", "body": json.RawMessage(`{"content":"conversation-marker"}`)}},
		{"provider.error", map[string]any{"status": 400, "body": json.RawMessage(`{"content":"conversation-marker"}`)}},
		{"provider.stream", []any{map[string]any{"content": "conversation-marker"}}},
	} {
		if err := l.Append(t.Context(), entry.kind, entry.value); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "active.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "conversation-marker") {
		t.Fatalf("conversation content reached log: %s", raw)
	}
	if !strings.Contains(string(raw), `"request_id":"req-1"`) || !strings.Contains(string(raw), `"chunks":1`) {
		t.Fatalf("diagnostic metadata missing: %s", raw)
	}
}

// announceWrites hangs every store's notice on the hub: a persona save
// and a settings write each reach an open socket as resource.changed.
func TestAnnounceWritesBroadcastsStoreNotices(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.NewConfig()
	cfg.Storage.Dir = t.TempDir()
	cfg.Skills.Improvement = "off"
	configPath := writeConfigForTest(t, cfg)
	eng := composeTest(t, cfg, nil, configPath, t.TempDir(), testCredentials{})
	t.Cleanup(func() { eng.conversations.Shutdown(t.Context()); eng.logger.Close() })

	hub := wsconversation.NewHub(t.Context(), eng.conversations)
	t.Cleanup(hub.Shutdown)
	eng.announceWrites(hub)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		hub.Attach(ws)
	}))
	t.Cleanup(srv.Close)
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	// Attach registers the socket on the handler goroutine just after the
	// 101 lands; give it a beat so the writes below cannot outrun it.
	time.Sleep(100 * time.Millisecond)

	p, err := aggregate.NewPersona("persona_test", "Test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.personaRepo.Save(t.Context(), p, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.settings.Set("log.max_files", "5"); err != nil {
		t.Fatal(err)
	}

	type frame struct {
		Type    string                        `json:"type"`
		Payload wsconversation.ResourceChange `json:"payload"`
	}
	read := func() frame {
		t.Helper()
		_ = ws.SetReadDeadline(time.Now().Add(15 * time.Second))
		_, raw, err := ws.ReadMessage()
		if err != nil {
			t.Fatalf("read frame: %v", err)
		}
		var f frame
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatalf("frame not JSON: %v", err)
		}
		return f
	}
	for _, want := range []string{"persona", "setting"} {
		f := read()
		if f.Type != "resource.changed" || f.Payload.Kind != want {
			t.Fatalf("frame = %+v, want resource.changed kind %s", f, want)
		}
	}
}
