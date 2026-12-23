package setting

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appauth "github.com/jahrulnr/nusashell/application/auth"
	appsetting "github.com/jahrulnr/nusashell/application/setting"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	repoauth "github.com/jahrulnr/nusashell/infrastructure/repository/auth"
	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/infrastructure/service/password"
	"github.com/jahrulnr/nusashell/migration"
)

// fakes satisfy the consumer-defined interfaces, not the app.
type fakeReader struct{ raw []byte }

func (f *fakeReader) Show() ([]byte, error) { return f.raw, nil }

type fakeWriter struct{ got map[string]string }

func (f *fakeWriter) SetMany(values map[string]string) ([]byte, error) {
	f.got = values
	return []byte(`{}`), nil
}

func router(d Deps) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), d)
	return r
}

func do(r *gin.Engine, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestNilReadsLeavesReadRouteUnregistered(t *testing.T) {
	r := router(Deps{Writes: &fakeWriter{}})
	if rec := do(r, "GET", "/api/settings"); rec.Code != 404 {
		t.Fatalf("GET /api/settings: want 404, got %d", rec.Code)
	}
}

func TestNilWritesLeavesWriteRouteUnregistered(t *testing.T) {
	// The path exists for GET; PATCH still stays unregistered.
	r := router(Deps{Reads: &fakeReader{raw: []byte(`{}`)}})
	if rec := do(r, "PATCH", "/api/settings"); rec.Code != 404 {
		t.Fatalf("PATCH /api/settings: want 404, got %d", rec.Code)
	}
}

func TestGetSettings(t *testing.T) {
	raw := []byte(`{"conversation":{"mailbox_cap":64,"secret_thing":"x"},"service":{"connect_timeout":"15s"},"agents":{"idle_timeout":"20m0s"},"notifications":{"desktop":"off"},"storage":{"dir":"/root/x"},"server":{"bind":"127.0.0.1"},
		"models":{"utility":{"agent":"","provider":"or","model":"m"},"chat":{"agent":"claude"}}}`)
	r := router(Deps{Reads: &fakeReader{raw: raw}})
	rec := do(r, "GET", "/api/settings")
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var doc map[string]map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	// Roles keep their nesting; only whitelisted leaves cross.
	if got := string(doc["models"]["utility"]); got != `{"agent":"","model":"m","provider":"or"}` {
		t.Fatalf("models.utility = %s", got)
	}
	if got := string(doc["models"]["chat"]); got != `{"agent":"claude"}` {
		t.Fatalf("models.chat = %s", got)
	}
	if string(doc["conversation"]["mailbox_cap"]) != "64" {
		t.Fatalf("whitelisted leaf missing: %s", rec.Body.String())
	}
	if string(doc["agents"]["idle_timeout"]) != `"20m0s"` {
		t.Fatalf("agents.idle_timeout missing: %s", rec.Body.String())
	}
	if string(doc["service"]["connect_timeout"]) != `"15s"` {
		t.Fatalf("service.connect_timeout missing: %s", rec.Body.String())
	}
	if string(doc["notifications"]["desktop"]) != `"off"` {
		t.Fatalf("notifications.desktop missing: %s", rec.Body.String())
	}
	if string(doc["server"]["bind"]) != `"127.0.0.1"` {
		t.Fatalf("server.bind missing: %s", rec.Body.String())
	}
	if _, ok := doc["storage"]; ok {
		t.Fatalf("unlisted section crossed: %s", rec.Body.String())
	}
}

// A PATCH sets every named leaf in one write and refuses any key outside
// the whitelist without writing.
func TestPatchSettings(t *testing.T) {
	w := &fakeWriter{}
	r := router(Deps{Writes: w})
	patch := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("PATCH", "/api/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, req)
		return rec
	}
	if rec := patch(`{"values":{"models.utility.provider":"or","models.utility.model":"m","models.threads.effort":"max","server.bind":"192.168.18.81","service.connect_timeout":"15s"}}`); rec.Code != 200 ||
		w.got["models.utility.provider"] != `"or"` || w.got["models.utility.model"] != `"m"` || w.got["models.threads.effort"] != `"max"` || w.got["server.bind"] != `"192.168.18.81"` {
		t.Fatalf("patch: %d %v", rec.Code, w.got)
	}
	if w.got["service.connect_timeout"] != `"15s"` {
		t.Fatalf("connect timeout = %v, want quoted duration", w.got["service.connect_timeout"])
	}
	w.got = nil
	for _, body := range []string{
		`{"values":{"models.utility.provider":"or","storage.dir":"/x"}}`,
		`{"values":{"models.utility.effort":"high"}}`,
		`{"values":{"server.port":null}}`,
		`{"values":{}}`,
	} {
		if rec := patch(body); rec.Code != 400 || w.got != nil {
			t.Fatalf("%s: want 400 and no write, got %d %v", body, rec.Code, w.got)
		}
	}
}

// The media bridge's leaves ride the same settings document the Models page
// uses: the vision role and the send switch behind read_media. The switch is a
// boolean leaf (a JSON boolean, not a string), and the role's agent/effort
// keys stay unwritable — the vision role is a provider and a model.
func TestMediaLeavesRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	app := appsetting.New(repoconfig.NewLocal(), path)
	r := router(Deps{Reads: app, Writes: app})

	get := func() map[string]any {
		t.Helper()
		rec := do(r, "GET", "/api/settings")
		if rec.Code != 200 {
			t.Fatalf("GET /api/settings = %d: %s", rec.Code, rec.Body.String())
		}
		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	patch := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("PATCH", "/api/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, req)
		return rec
	}

	// Readable before anything is set: the defaults the page shows.
	doc := get()
	media, _ := doc["media"].(map[string]any)
	if media["reading_consent"] != false {
		t.Fatalf("GET media.reading_consent = %v, want the off default", media["reading_consent"])
	}
	vision, _ := doc["models"].(map[string]any)["vision"].(map[string]any)
	if vision["provider"] != "" || vision["model"] != "" {
		t.Fatalf("GET models.vision = %v, want the empty role", vision)
	}

	// Writable in one atomic PATCH, with the boolean as a JSON literal.
	rec := patch(`{"values":{"models.vision.provider":"openrouter","models.vision.model":"google/gemini-2.5-flash","media.reading_consent":true}}`)
	if rec.Code != 200 {
		t.Fatalf("PATCH = %d: %s", rec.Code, rec.Body.String())
	}
	doc = get()
	vision, _ = doc["models"].(map[string]any)["vision"].(map[string]any)
	media, _ = doc["media"].(map[string]any)
	if vision["provider"] != "openrouter" || vision["model"] != "google/gemini-2.5-flash" || media["reading_consent"] != true {
		t.Fatalf("doc after PATCH: models.vision = %v, media = %v", vision, media)
	}

	// The offline STT leaves ride the same document: readable with their
	// defaults, writable as strings.
	if media["stt_offline_model"] != "ggml-small" || media["stt_offline_language"] != "auto" {
		t.Fatalf("GET media.stt_offline_* = %v / %v, want the catalog defaults", media["stt_offline_model"], media["stt_offline_language"])
	}
	if rec := patch(`{"values":{"media.stt_offline_model":"ggml-tiny","media.stt_offline_language":"id"}}`); rec.Code != 200 {
		t.Fatalf("PATCH stt_offline_* = %d: %s", rec.Code, rec.Body.String())
	}
	doc = get()
	media, _ = doc["media"].(map[string]any)
	if media["stt_offline_model"] != "ggml-tiny" || media["stt_offline_language"] != "id" {
		t.Fatalf("doc after stt PATCH: media = %v", media)
	}

	// A string where the leaf is a boolean is refused, and nothing is written.
	if rec := patch(`{"values":{"media.reading_consent":"true"}}`); rec.Code != 400 {
		t.Fatalf("string for a boolean leaf: want 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if doc = get(); doc["media"].(map[string]any)["reading_consent"] != true {
		t.Fatalf("a refused write changed the switch: %v", doc["media"])
	}

	// The role is a provider and a model: its agent and effort keys stay out.
	for _, body := range []string{
		`{"values":{"models.vision.agent":"claude"}}`,
		`{"values":{"models.vision.effort":"high"}}`,
	} {
		if rec := patch(body); rec.Code != 400 {
			t.Fatalf("%s: want 400, got %d", body, rec.Code)
		}
	}
}

// models.music is the music generation role's provider/model pair:
// readable in the defaults doc and writable through the leaf patch,
// with the same agent/effort/fusion refusals as the other media roles.
func TestMusicRoleLeaves(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	app := appsetting.New(repoconfig.NewLocal(), path)
	r := router(Deps{Reads: app, Writes: app})

	get := func() map[string]any {
		t.Helper()
		rec := do(r, "GET", "/api/settings")
		if rec.Code != 200 {
			t.Fatalf("GET /api/settings = %d: %s", rec.Code, rec.Body.String())
		}
		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	patch := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("PATCH", "/api/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, req)
		return rec
	}

	// Readable before anything is set: the empty role the page shows.
	doc := get()
	music, _ := doc["models"].(map[string]any)["music"].(map[string]any)
	if music["provider"] != "" || music["model"] != "" {
		t.Fatalf("GET models.music = %v, want the empty role", music)
	}

	// Writable in one atomic PATCH.
	rec := patch(`{"values":{"models.music.provider":"openrouter","models.music.model":"google/lyria-3-pro-preview"}}`)
	if rec.Code != 200 {
		t.Fatalf("PATCH = %d: %s", rec.Code, rec.Body.String())
	}
	doc = get()
	music, _ = doc["models"].(map[string]any)["music"].(map[string]any)
	if music["provider"] != "openrouter" || music["model"] != "google/lyria-3-pro-preview" {
		t.Fatalf("doc after PATCH: models.music = %v", music)
	}

	// Only the provider/model leaves exist for this role.
	for _, body := range []string{
		`{"values":{"models.music.agent":"claude"}}`,
		`{"values":{"models.music.effort":"high"}}`,
		`{"values":{"models.music.fusion":"pair"}}`,
	} {
		if rec := patch(body); rec.Code != 400 {
			t.Fatalf("%s: want 400, got %d", body, rec.Code)
		}
	}
}

// models.worker is the ephemeral worker role: provider, model, and effort
// are writable leaves like the other roles', while agent and fusion stay
// out of the projection and out of the whitelist — a worker runs on a
// provider runtime only.
func TestWorkerRoleLeaves(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	app := appsetting.New(repoconfig.NewLocal(), path)
	r := router(Deps{Reads: app, Writes: app})

	get := func() map[string]any {
		t.Helper()
		rec := do(r, "GET", "/api/settings")
		if rec.Code != 200 {
			t.Fatalf("GET /api/settings = %d: %s", rec.Code, rec.Body.String())
		}
		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	patch := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("PATCH", "/api/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, req)
		return rec
	}

	// Readable before anything is set: the empty role the page shows, with
	// no agent or fusion keys — those are not projected leaves.
	doc := get()
	worker, _ := doc["models"].(map[string]any)["worker"].(map[string]any)
	if worker["provider"] != "" || worker["model"] != "" {
		t.Fatalf("GET models.worker = %v, want the empty role", worker)
	}
	if _, ok := worker["agent"]; ok {
		t.Fatalf("GET models.worker.agent crossed the boundary: %v", worker)
	}
	if _, ok := worker["fusion"]; ok {
		t.Fatalf("GET models.worker.fusion crossed the boundary: %v", worker)
	}

	// Writable in one atomic PATCH, effort included.
	rec := patch(`{"values":{"models.worker.provider":"openrouter","models.worker.model":"google/gemini-2.5-flash","models.worker.effort":"low"}}`)
	if rec.Code != 200 {
		t.Fatalf("PATCH = %d: %s", rec.Code, rec.Body.String())
	}
	doc = get()
	worker, _ = doc["models"].(map[string]any)["worker"].(map[string]any)
	if worker["provider"] != "openrouter" || worker["model"] != "google/gemini-2.5-flash" || worker["effort"] != "low" {
		t.Fatalf("doc after PATCH: models.worker = %v", worker)
	}

	// Agent and fusion are not writable leaves for this role.
	for _, body := range []string{
		`{"values":{"models.worker.agent":"claude"}}`,
		`{"values":{"models.worker.fusion":"pair"}}`,
	} {
		if rec := patch(body); rec.Code != 400 {
			t.Fatalf("%s: want 400, got %d", body, rec.Code)
		}
	}
}

// skills.review.model and skills.builder.model are the skill pass's model
// picks (#368): provider, model, and an agent leaf that exists only so the
// page can clear an agent the CLI set — no agent can serve these jobs, so
// agent+provider together still fails validation. skills.review.cadence is
// the pass's tool-call count, 0 or more.
func TestSkillRoleLeaves(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	app := appsetting.New(repoconfig.NewLocal(), path)
	r := router(Deps{Reads: app, Writes: app})

	get := func() map[string]any {
		t.Helper()
		rec := do(r, "GET", "/api/settings")
		if rec.Code != 200 {
			t.Fatalf("GET /api/settings = %d: %s", rec.Code, rec.Body.String())
		}
		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	patch := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("PATCH", "/api/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, req)
		return rec
	}
	skillModel := func(doc map[string]any, section, role string) map[string]any {
		t.Helper()
		return doc["skills"].(map[string]any)[section].(map[string]any)["model"].(map[string]any)
	}

	// Readable before anything is set: both sections project with their
	// empty leaves and the default cadence, and no fusion or effort keys.
	doc := get()
	for _, section := range []string{"review", "builder"} {
		model := skillModel(doc, section, "model")
		if model["agent"] != "" || model["provider"] != "" || model["model"] != "" {
			t.Fatalf("GET skills.%s.model = %v, want the empty role", section, model)
		}
		if _, ok := model["fusion"]; ok {
			t.Fatalf("GET skills.%s.model.fusion crossed the boundary: %v", section, model)
		}
		if _, ok := model["effort"]; ok {
			t.Fatalf("GET skills.%s.model.effort crossed the boundary: %v", section, model)
		}
	}
	if got := doc["skills"].(map[string]any)["review"].(map[string]any)["cadence"]; got != float64(15) {
		t.Fatalf("GET skills.review.cadence = %v, want the default 15", got)
	}

	// Writable in one atomic PATCH for both roles at once.
	rec := patch(`{"values":{"skills.review.model.provider":"openrouter","skills.review.model.model":"qwen/qwen3-coder","skills.builder.model.provider":"openrouter","skills.builder.model.model":"deepseek/deepseek-v3.2"}}`)
	if rec.Code != 200 {
		t.Fatalf("PATCH = %d: %s", rec.Code, rec.Body.String())
	}
	doc = get()
	if m := skillModel(doc, "review", "model"); m["provider"] != "openrouter" || m["model"] != "qwen/qwen3-coder" {
		t.Fatalf("doc after PATCH: skills.review.model = %v", m)
	}
	if m := skillModel(doc, "builder", "model"); m["provider"] != "openrouter" || m["model"] != "deepseek/deepseek-v3.2" {
		t.Fatalf("doc after PATCH: skills.builder.model = %v", m)
	}

	// The agent leaf is writable so the page can clear a CLI-set agent —
	// and an agent alone is a valid (if unusable) stored role. It lands in
	// the same atomic write that clears the provider pair, the way the
	// page's pick does.
	if rec := patch(`{"values":{"skills.review.model.agent":"claude","skills.review.model.provider":"","skills.review.model.model":""}}`); rec.Code != 200 {
		t.Fatalf("PATCH agent = %d: %s", rec.Code, rec.Body.String())
	}
	if m := skillModel(get(), "review", "model"); m["agent"] != "claude" || m["provider"] != "" || m["model"] != "" {
		t.Fatalf("doc after agent PATCH: skills.review.model = %v", m)
	}
	// Clearing it writes the empty string back.
	if rec := patch(`{"values":{"skills.review.model.agent":""}}`); rec.Code != 200 {
		t.Fatalf("PATCH clear = %d: %s", rec.Code, rec.Body.String())
	}
	if m := skillModel(get(), "review", "model"); m["agent"] != "" || m["provider"] != "" || m["model"] != "" {
		t.Fatalf("doc after clear PATCH: skills.review.model = %v", m)
	}
	// The builder role clears the same way.
	if rec := patch(`{"values":{"skills.builder.model.provider":"","skills.builder.model.model":""}}`); rec.Code != 200 {
		t.Fatalf("PATCH builder clear = %d: %s", rec.Code, rec.Body.String())
	}
	if m := skillModel(get(), "builder", "model"); m["provider"] != "" || m["model"] != "" {
		t.Fatalf("doc after builder clear PATCH: skills.builder.model = %v", m)
	}

	// The cadence takes a positive count and an explicit 0 (off); a
	// negative is refused naming the leaf and writes nothing.
	for _, v := range []string{"30", "0"} {
		if rec := patch(`{"values":{"skills.review.cadence":` + v + `}}`); rec.Code != 200 {
			t.Fatalf("PATCH cadence %s = %d: %s", v, rec.Code, rec.Body.String())
		}
	}
	if got := get()["skills"].(map[string]any)["review"].(map[string]any)["cadence"]; got != float64(0) {
		t.Fatalf("GET skills.review.cadence = %v, want the stored 0", got)
	}
	rec = patch(`{"values":{"skills.review.cadence":-1}}`)
	if rec.Code != 400 {
		t.Fatalf("PATCH cadence -1 = %d: %s", rec.Code, rec.Body.String())
	}
	if detail := problemDetail(t, rec); !strings.Contains(detail, "skills.review.cadence") {
		t.Fatalf("detail = %q, want the leaf named", detail)
	}
	if got := get()["skills"].(map[string]any)["review"].(map[string]any)["cadence"]; got != float64(0) {
		t.Fatalf("a refused cadence rewrote the file: %v", got)
	}
}

// A wrong-typed leaf must say which leaf and which type in the wire's detail:
// the public message travels, the cause does not.
func TestPatchNamesTheLeafAndItsType(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	writes := appsetting.New(repoconfig.NewLocal(), path)
	r := router(Deps{Reads: &fakeReader{raw: []byte(`{}`)}, Writes: writes})

	rec := doBody(t, r, "PATCH", "/api/settings", `{"values":{"media.reading_consent":"true"}}`)
	if rec.Code != 400 {
		t.Fatalf("wrong type = %d: %s", rec.Code, rec.Body.String())
	}
	detail := problemDetail(t, rec)
	if !strings.Contains(detail, "media.reading_consent") || !strings.Contains(detail, "boolean") {
		t.Fatalf("detail = %q, want the leaf and its expected type", detail)
	}

	// A refusal that never had a cause keeps its wording.
	rec = doBody(t, r, "PATCH", "/api/settings", `{"values":{"conversation.not_a_key":1}}`)
	if rec.Code != 400 {
		t.Fatalf("unknown leaf = %d", rec.Code)
	}
	if detail := problemDetail(t, rec); detail != "conversation.not_a_key is not a writable settings leaf" {
		t.Fatalf("unknown leaf detail = %q", detail)
	}
}

// storedPreviewTTL reads the prompt-cache token the config file holds — the
// write path pretty-prints, so the file is decoded rather than grepped.
func storedPreviewTTL(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Conversation struct {
			PromptCacheTTL string `json:"prompt_cache_ttl"`
		} `json:"conversation"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("config file is not JSON: %v\n%s", err, raw)
	}
	return doc.Conversation.PromptCacheTTL
}

// doBody sends a JSON body with the content type the handler requires.
func doBody(t *testing.T, r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

// problemDetail reads the problem+json detail of a refusal.
func problemDetail(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return body.Detail
}

// conversation.prompt_cache_ttl is a writable leaf: the owner can turn the
// option on and read it back, and a token outside the contract's vocabulary is
// refused with the vocabulary sentence — not with "not a writable leaf", which
// would hide the real reason behind the whitelist.
func TestPromptCacheTTLLeafIsWritableAndValidated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	app := appsetting.New(repoconfig.NewLocal(), path)
	r := router(Deps{Reads: app, Writes: app})

	// Accepting: 200, the value lands in the answers' projection, and a later
	// GET reads the stored setting.
	rec := doBody(t, r, "PATCH", "/api/settings", `{"values":{"conversation.prompt_cache_ttl":"1h"}}`)
	if rec.Code != 200 {
		t.Fatalf("PATCH 1h = %d: %s", rec.Code, rec.Body.String())
	}
	var doc map[string]map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if got := string(doc["conversation"]["prompt_cache_ttl"]); got != `"1h"` {
		t.Fatalf("PATCH projection = %s, want the stored token", got)
	}
	rec = do(r, "GET", "/api/settings")
	if rec.Code != 200 {
		t.Fatalf("GET = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if got := string(doc["conversation"]["prompt_cache_ttl"]); got != `"1h"` {
		t.Fatalf("GET exposes %s, want the stored token so the field can show it", got)
	}
	// It is on disk, not only in the projection.
	if got := storedPreviewTTL(t, path); got != "1h" {
		t.Fatalf("config file holds %q, want the stored token", got)
	}

	// Refusing: the vocabulary sentence, never the whitelist sentence.
	rec = doBody(t, r, "PATCH", "/api/settings", `{"values":{"conversation.prompt_cache_ttl":"30m"}}`)
	if rec.Code != 400 {
		t.Fatalf("PATCH 30m = %d: %s", rec.Code, rec.Body.String())
	}
	detail := problemDetail(t, rec)
	if !strings.Contains(detail, `"30m" is not a value — the admitted tokens are "", "5m", "1h"`) {
		t.Fatalf("detail = %q, want the vocabulary sentence", detail)
	}
	if strings.Contains(detail, "not a writable settings leaf") {
		t.Fatalf("detail = %q — the leaf is writable; the refusal is the vocabulary", detail)
	}
	// The refused value never reached the file.
	if got := storedPreviewTTL(t, path); got != "1h" {
		t.Fatalf("a refused token rewrote the file: %q", got)
	}
}

// skills.improvement is a writable leaf: the owner can save one mode and read
// it back, and a value outside the contract's vocabulary is refused with the
// key named — never as an unwritable leaf. The running mode is intentionally
// absent: the document value is what the API projects, and a restart applies it.
func TestSkillsImprovementLeafIsWritableAndValidated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	app := appsetting.New(repoconfig.NewLocal(), path)
	r := router(Deps{Reads: app, Writes: app})

	rec := doBody(t, r, "PATCH", "/api/settings", `{"values":{"skills.improvement":"observe"}}`)
	if rec.Code != 200 {
		t.Fatalf("PATCH observe = %d: %s", rec.Code, rec.Body.String())
	}
	var doc map[string]map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if got := string(doc["skills"]["improvement"]); got != `"observe"` {
		t.Fatalf("PATCH projection = %s, want the stored mode", got)
	}
	rec = do(r, "GET", "/api/settings")
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if got := string(doc["skills"]["improvement"]); got != `"observe"` {
		t.Fatalf("GET exposes %s, want the stored mode", got)
	}

	rec = doBody(t, r, "PATCH", "/api/settings", `{"values":{"skills.improvement":"live"}}`)
	if rec.Code != 400 {
		t.Fatalf("PATCH invalid mode = %d: %s", rec.Code, rec.Body.String())
	}
	detail := problemDetail(t, rec)
	if !strings.Contains(detail, "skills.improvement") || !strings.Contains(detail, "observe") || !strings.Contains(detail, "suggest") {
		t.Fatalf("detail = %q, want the key and the admitted vocabulary", detail)
	}
	if strings.Contains(detail, "not a writable settings leaf") {
		t.Fatalf("detail = %q — the leaf is writable; the refusal is the vocabulary", detail)
	}
	rec = do(r, "GET", "/api/settings")
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if got := string(doc["skills"]["improvement"]); got != `"observe"` {
		t.Fatalf("the refused mode rewrote the setting: %s", got)
	}
}

// The auto-continue default is an ordinary boolean leaf: readable with the
// rest of the conversation settings and writable as a JSON boolean, with a
// string refused like every other typed leaf.
func TestAutoContinueLeafRoundTrips(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	app := appsetting.New(repoconfig.NewLocal(), path)
	r := router(Deps{Reads: app, Writes: app})

	rec := do(r, "GET", "/api/settings")
	if rec.Code != 200 {
		t.Fatalf("GET = %d: %s", rec.Code, rec.Body.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	conv, _ := doc["conversation"].(map[string]any)
	if conv["auto_continue"] != false {
		t.Fatalf("GET conversation.auto_continue = %v, want the off default", conv["auto_continue"])
	}

	rec = doBody(t, r, "PATCH", "/api/settings", `{"values":{"conversation.auto_continue":true}}`)
	if rec.Code != 200 {
		t.Fatalf("PATCH = %d: %s", rec.Code, rec.Body.String())
	}
	rec = do(r, "GET", "/api/settings")
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if conv, _ = doc["conversation"].(map[string]any); conv["auto_continue"] != true {
		t.Fatalf("auto_continue after PATCH = %v", conv["auto_continue"])
	}

	rec = doBody(t, r, "PATCH", "/api/settings", `{"values":{"conversation.auto_continue":"yes"}}`)
	if rec.Code != 400 {
		t.Fatalf("string for a boolean leaf = %d, want 400", rec.Code)
	}
}

// The chat workspace root is an ordinary path leaf, beside the resident
// assistant's: readable with its default, writable, and refused when the
// value is not an absolute path.
func TestChatsWorkspaceLeafRoundTrips(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	app := appsetting.New(repoconfig.NewLocal(), path)
	r := router(Deps{Reads: app, Writes: app})

	chats := func() map[string]any {
		t.Helper()
		rec := do(r, "GET", "/api/settings")
		if rec.Code != 200 {
			t.Fatalf("GET = %d: %s", rec.Code, rec.Body.String())
		}
		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		section, _ := doc["chats"].(map[string]any)
		return section
	}
	if got := chats()["workspace"]; got != "~/nusashell/chats" {
		t.Fatalf("GET chats.workspace = %v, want the default root", got)
	}
	if rec := doBody(t, r, "PATCH", "/api/settings", `{"values":{"chats.workspace":"/srv/nusashell/chats"}}`); rec.Code != 200 {
		t.Fatalf("PATCH = %d: %s", rec.Code, rec.Body.String())
	}
	if got := chats()["workspace"]; got != "/srv/nusashell/chats" {
		t.Fatalf("chats.workspace after PATCH = %v", got)
	}
	if rec := doBody(t, r, "PATCH", "/api/settings", `{"values":{"chats.workspace":"relative/chats"}}`); rec.Code != 400 {
		t.Fatalf("relative chats.workspace = %d, want 400", rec.Code)
	}
	if got := chats()["workspace"]; got != "/srv/nusashell/chats" {
		t.Fatalf("a refused write changed the root: %v", got)
	}
}

// models.threads.fusion is the threads role's third binding leaf: readable
// and writable like the runtime leaves, exclusive with them — a PATCH that
// leaves a runtime leaf set beside it fails validation and writes nothing,
// and the other roles' fusion leaves stay outside the whitelist.
func TestThreadsFusionLeaf(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	app := appsetting.New(repoconfig.NewLocal(), path)
	r := router(Deps{Reads: app, Writes: app})

	threads := func() map[string]any {
		t.Helper()
		rec := do(r, "GET", "/api/settings")
		if rec.Code != 200 {
			t.Fatalf("GET /api/settings = %d: %s", rec.Code, rec.Body.String())
		}
		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		section, _ := doc["models"].(map[string]any)["threads"].(map[string]any)
		return section
	}

	// The empty leaf is readable before anything is set.
	if got := threads()["fusion"]; got != "" {
		t.Fatalf("GET models.threads.fusion = %v, want the empty default", got)
	}

	// A runtime pick and a fusion cannot share the role: setting the fusion
	// atomically clears the runtime leaves in the same write.
	rec := doBody(t, r, "PATCH", "/api/settings",
		`{"values":{"models.threads.provider":"or","models.threads.model":"m","models.threads.effort":"high"}}`)
	if rec.Code != 200 {
		t.Fatalf("PATCH runtime = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doBody(t, r, "PATCH", "/api/settings",
		`{"values":{"models.threads.fusion":"pair","models.threads.agent":"","models.threads.provider":"","models.threads.model":"","models.threads.effort":""}}`)
	if rec.Code != 200 {
		t.Fatalf("PATCH fusion = %d: %s", rec.Code, rec.Body.String())
	}
	section := threads()
	if section["fusion"] != "pair" || section["provider"] != "" || section["model"] != "" || section["agent"] != "" {
		t.Fatalf("after PATCH: models.threads = %v", section)
	}

	// Fusion beside a live runtime leaf is refused by validation — the
	// detail names the conflicting key and nothing is written.
	rec = doBody(t, r, "PATCH", "/api/settings",
		`{"values":{"models.threads.fusion":"pair","models.threads.provider":"or"}}`)
	if rec.Code != 400 {
		t.Fatalf("fusion + provider = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if detail := problemDetail(t, rec); !strings.Contains(detail, "models.threads.provider") {
		t.Fatalf("detail = %q, want the conflicting leaf named", detail)
	}
	if got := threads()["provider"]; got != "" {
		t.Fatalf("a refused write changed the role: %v", threads())
	}

	// Fusion is a threads-only leaf: the chat and utility roles refuse it
	// before any write.
	for _, body := range []string{
		`{"values":{"models.chat.fusion":"pair"}}`,
		`{"values":{"models.utility.fusion":"pair"}}`,
	} {
		if rec := doBody(t, r, "PATCH", "/api/settings", body); rec.Code != 400 {
			t.Fatalf("%s: want 400, got %d", body, rec.Code)
		}
	}
}

// The notification leaves — the desktop and sidekick switches plus one
// leaf per event category — are readable and writable through the same
// settings document; a category the file never names stays absent, which
// the server reads as on.
func TestNotificationLeavesRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	app := appsetting.New(repoconfig.NewLocal(), path)
	r := router(Deps{Reads: app, Writes: app})

	notifications := func() map[string]any {
		t.Helper()
		rec := do(r, "GET", "/api/settings")
		if rec.Code != 200 {
			t.Fatalf("GET /api/settings = %d: %s", rec.Code, rec.Body.String())
		}
		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		section, _ := doc["notifications"].(map[string]any)
		return section
	}

	// Defaults: desktop on, the role rule off, no event leaf materialised.
	section := notifications()
	if section["desktop"] != "on" || section["sidekick"] != "off" {
		t.Fatalf("GET notifications = %v, want desktop on / sidekick off", section)
	}
	if events, _ := section["events"].(map[string]any); len(events) != 0 {
		t.Fatalf("events must stay absent until set: %v", events)
	}

	// Writable: one category off and the role switch on, in one PATCH.
	rec := doBody(t, r, "PATCH", "/api/settings",
		`{"values":{"notifications.events.approval":"off","notifications.sidekick":"on"}}`)
	if rec.Code != 200 {
		t.Fatalf("PATCH = %d: %s", rec.Code, rec.Body.String())
	}
	section = notifications()
	events, _ := section["events"].(map[string]any)
	if events["approval"] != "off" || section["sidekick"] != "on" {
		t.Fatalf("after PATCH: %v", section)
	}

	// A category outside the closed set is not a writable leaf.
	rec = doBody(t, r, "PATCH", "/api/settings", `{"values":{"notifications.events.reply-ready":"off"}}`)
	if rec.Code != 400 {
		t.Fatalf("unknown category = %d, want 400", rec.Code)
	}
	// A known category with a bad value fails validation, naming the key.
	rec = doBody(t, r, "PATCH", "/api/settings", `{"values":{"notifications.events.update":"maybe"}}`)
	if rec.Code != 400 || !strings.Contains(problemDetail(t, rec), `"update"`) {
		t.Fatalf("bad value = %d %s", rec.Code, rec.Body.String())
	}
	if events = notifications()["events"].(map[string]any); events["approval"] != "off" || len(events) != 1 {
		t.Fatalf("refused writes changed the file: %v", events)
	}
}

// A server.* write whose candidate would require a login is refused
// with the coded conflict while no owner password exists — the wire
// carries owner_password_required so the page can answer with the
// password dialog — and the same write passes once a password stands.
// Writes that need no login never consult the password at all.
func TestPatchServerWriteOwnerPasswordGuard(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := repoauth.New(db)
	app := appsetting.New(repoconfig.NewLocal(), cfgPath)
	app.UseServerGuard(func(srv config.ServerConfig) error {
		return appauth.CheckServerWrite(repo, srv)
	})
	r := router(Deps{Reads: app, Writes: app})

	// A loopback candidate needs no login: the write lands.
	rec := doBody(t, r, "PATCH", "/api/settings", `{"values":{"server.port":10995}}`)
	if rec.Code != 200 {
		t.Fatalf("loopback write = %d: %s", rec.Code, rec.Body.String())
	}
	// An exposed candidate with no owner password is the coded refusal.
	rec = doBody(t, r, "PATCH", "/api/settings", `{"values":{"server.bind":"0.0.0.0"}}`)
	if rec.Code != 409 {
		t.Fatalf("exposed write = %d: %s", rec.Code, rec.Body.String())
	}
	var problem struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatal(err)
	}
	if problem.Code != "owner_password_required" {
		t.Fatalf("code = %q, want owner_password_required", problem.Code)
	}
	if !strings.Contains(problem.Detail, "owner password") {
		t.Fatalf("detail = %q, want the reason", problem.Detail)
	}
	// The refused value never reached the file.
	rec = do(r, "GET", "/api/settings")
	var doc map[string]map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if got := string(doc["server"]["bind"]); got != `"127.0.0.1"` {
		t.Fatalf("bind after refusal = %s, want the stored value", got)
	}
	// With an owner password set the same write passes.
	auth, err := appauth.New(repo, password.Bcrypt{Cost: 4}, enum.AuthModeOn, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.SetPassword(ctx, "owner-chosen"); err != nil {
		t.Fatal(err)
	}
	rec = doBody(t, r, "PATCH", "/api/settings", `{"values":{"server.bind":"0.0.0.0"}}`)
	if rec.Code != 200 {
		t.Fatalf("exposed write with a password = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if got := string(doc["server"]["bind"]); got != `"0.0.0.0"` {
		t.Fatalf("bind after the password = %s, want the written value", got)
	}
}

// The computer-use leaves ride the same settings document: the master
// switch, the pace (normalized to natural|fast on write), and the
// overlay flag.
func TestComputerLeavesRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	app := appsetting.New(repoconfig.NewLocal(), path)
	r := router(Deps{Reads: app, Writes: app})

	get := func() map[string]any {
		t.Helper()
		rec := do(r, "GET", "/api/settings")
		if rec.Code != 200 {
			t.Fatalf("GET /api/settings = %d: %s", rec.Code, rec.Body.String())
		}
		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	patch := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("PATCH", "/api/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, req)
		return rec
	}

	doc := get()
	computer, _ := doc["computer"].(map[string]any)
	if computer["enabled"] != false || computer["pace"] != "natural" || computer["overlay"] != true {
		t.Fatalf("GET computer = %v, want the defaults", computer)
	}
	if rec := patch(`{"values":{"computer.enabled":true,"computer.pace":"fast","computer.overlay":false}}`); rec.Code != 200 {
		t.Fatalf("PATCH computer = %d: %s", rec.Code, rec.Body.String())
	}
	doc = get()
	computer, _ = doc["computer"].(map[string]any)
	if computer["enabled"] != true || computer["pace"] != "fast" || computer["overlay"] != false {
		t.Fatalf("doc after PATCH: computer = %v", computer)
	}
	// An unknown pace normalizes back to natural on write.
	if rec := patch(`{"values":{"computer.pace":"zzz"}}`); rec.Code != 200 {
		t.Fatalf("PATCH pace zzz = %d: %s", rec.Code, rec.Body.String())
	}
	doc = get()
	computer, _ = doc["computer"].(map[string]any)
	if computer["pace"] != "natural" {
		t.Fatalf("pace after zzz = %v, want natural", computer["pace"])
	}
}

// The boss.watch_* leaves are the Watching section's source switches:
// readable with their on defaults and writable like the other boss leaves,
// with the config's on/off vocabulary enforced on write.
func TestBossWatchLeavesRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	app := appsetting.New(repoconfig.NewLocal(), path)
	r := router(Deps{Reads: app, Writes: app})

	boss := func() map[string]any {
		t.Helper()
		rec := do(r, "GET", "/api/settings")
		if rec.Code != 200 {
			t.Fatalf("GET = %d: %s", rec.Code, rec.Body.String())
		}
		var doc map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		section, _ := doc["boss"].(map[string]any)
		return section
	}
	if got := boss()["watch_exit"]; got != "on" {
		t.Fatalf("GET boss.watch_exit = %v, want the on default", got)
	}
	if got := boss()["watch_turns"]; got != "on" {
		t.Fatalf("GET boss.watch_turns = %v, want the on default", got)
	}
	if got := boss()["watch_disk"]; got != "on" {
		t.Fatalf("GET boss.watch_disk = %v, want the on default", got)
	}
	if got := boss()["watch_crashes"]; got != "on" {
		t.Fatalf("GET boss.watch_crashes = %v, want the on default", got)
	}
	if rec := doBody(t, r, "PATCH", "/api/settings", `{"values":{"boss.watch_exit":"off","boss.watch_turns":"off","boss.watch_disk":"off","boss.watch_crashes":"off"}}`); rec.Code != 200 {
		t.Fatalf("PATCH = %d: %s", rec.Code, rec.Body.String())
	}
	if got := boss()["watch_exit"]; got != "off" {
		t.Fatalf("boss.watch_exit after PATCH = %v", got)
	}
	if got := boss()["watch_turns"]; got != "off" {
		t.Fatalf("boss.watch_turns after PATCH = %v", got)
	}
	if got := boss()["watch_disk"]; got != "off" {
		t.Fatalf("boss.watch_disk after PATCH = %v", got)
	}
	if got := boss()["watch_crashes"]; got != "off" {
		t.Fatalf("boss.watch_crashes after PATCH = %v", got)
	}
	if rec := doBody(t, r, "PATCH", "/api/settings", `{"values":{"boss.watch_turns":"maybe"}}`); rec.Code != 400 {
		t.Fatalf("PATCH watch_turns=maybe = %d, want 400", rec.Code)
	}
	if got := boss()["watch_turns"]; got != "off" {
		t.Fatalf("a refused write changed watch_turns: %v", got)
	}
}
