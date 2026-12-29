package lifecyclehooks

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	apphooks "github.com/jahrulnr/nusashell/application/hooks"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repohook "github.com/jahrulnr/nusashell/infrastructure/repository/hook"
)

func router(t *testing.T) *gin.Engine {
	t.Helper()
	return routerWithPlugins(t, nil)
}

func routerWithPlugins(t *testing.T, plugins drepo.PluginHookSets) *gin.Engine {
	t.Helper()
	store := repohook.New(filepath.Join(t.TempDir()))
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	Register(engine.Group("/api"), apphooks.New(store, nil, plugins))
	return engine
}

// fixedPlugins is the plugin projection with one plugin whose hooks run.
type fixedPlugins struct {
	sets []drepo.PluginHookSet
}

func (f fixedPlugins) HookSets(context.Context) (valueobject.HookSet, error) {
	out := valueobject.HookSet{Events: map[enum.HookEvent][]valueobject.HookGroup{}}
	for _, p := range f.sets {
		out = out.With(p.Set)
	}
	return out, nil
}

func (f fixedPlugins) PluginHookSets(context.Context) ([]drepo.PluginHookSet, error) {
	return f.sets, nil
}

func call(t *testing.T, engine *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

func TestLifecycleHooksGetPutAndErrors(t *testing.T) {
	engine := router(t)
	w := call(t, engine, http.MethodGet, "/api/lifecycle-hooks", nil)
	if w.Code != 200 {
		t.Fatalf("GET = %d: %s", w.Code, w.Body)
	}
	var st apphooks.Status
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Exists || st.Text != "" || st.Hooks == nil || st.Ignored == nil {
		t.Fatalf("empty status: %+v", st)
	}
	// Invalid text: 400 hooks_invalid with problem beside detail.
	bad := map[string]string{"text": "{\n \"hooks\": {\n  \"Stop\": [ }\n}", "revision": st.Revision}
	w = call(t, engine, http.MethodPut, "/api/lifecycle-hooks", bad)
	if w.Code != 400 {
		t.Fatalf("invalid PUT = %d: %s", w.Code, w.Body)
	}
	var problem struct {
		Code    string         `json:"code"`
		Problem map[string]any `json:"problem"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil {
		t.Fatal(err)
	}
	if problem.Code != "hooks_invalid" || problem.Problem["message"] == nil || problem.Problem["line"] == nil {
		t.Fatalf("problem body: %s", w.Body)
	}
	// A valid save lands and answers the parsed file.
	text := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"keep-going.sh"}]}]}}`
	w = call(t, engine, http.MethodPut, "/api/lifecycle-hooks", map[string]string{"text": text, "revision": st.Revision})
	if w.Code != 200 {
		t.Fatalf("valid PUT = %d: %s", w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Exists || st.Text != text || len(st.Hooks) != 1 || st.Hooks[0].Event != "Stop" || st.Revision == "" {
		t.Fatalf("saved status: %+v", st)
	}
	// The stale revision answers 409 hooks_changed.
	w = call(t, engine, http.MethodPut, "/api/lifecycle-hooks", map[string]string{"text": text, "revision": ""})
	if w.Code != 409 {
		t.Fatalf("stale PUT = %d: %s", w.Code, w.Body)
	}
	var conflict struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &conflict)
	if conflict.Code != "hooks_changed" {
		t.Fatalf("stale code = %q", conflict.Code)
	}
}

// TestLifecycleHooksStatusListsThePluginsWhoseHooksRun pins ADR-0023 §9: the
// status carries `plugins`, always an array, with the plugins whose hooks
// run now in the same rows the owner's hooks use.
func TestLifecycleHooksStatusListsThePluginsWhoseHooksRun(t *testing.T) {
	engine := router(t)
	w := call(t, engine, http.MethodGet, "/api/lifecycle-hooks", nil)
	if w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"plugins":[]`)) {
		t.Fatalf("status without plugins = %d: %s", w.Code, w.Body)
	}
	plugins := fixedPlugins{sets: []drepo.PluginHookSet{{
		ID: "hooky@direct", Name: "hooky",
		Set: valueobject.HookSet{Events: map[enum.HookEvent][]valueobject.HookGroup{
			enum.HookEventPreToolUse: {{Matcher: "exec", Commands: []valueobject.HookCommand{{Command: "check.sh", Source: "hooky@direct"}}}},
		}},
	}}}
	engine = routerWithPlugins(t, plugins)
	w = call(t, engine, http.MethodGet, "/api/lifecycle-hooks", nil)
	if w.Code != 200 {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	var st apphooks.Status
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Plugins) != 1 || st.Plugins[0].ID != "hooky@direct" || st.Plugins[0].Name != "hooky" {
		t.Fatalf("plugins = %+v", st.Plugins)
	}
	if len(st.Plugins[0].Hooks) != 1 || st.Plugins[0].Hooks[0].Event != "PreToolUse" || st.Plugins[0].Hooks[0].Command != "check.sh" || st.Plugins[0].Hooks[0].Matcher != "exec" {
		t.Fatalf("plugin hooks = %+v", st.Plugins[0].Hooks)
	}
	if len(st.Hooks) != 0 {
		t.Fatalf("a plugin row landed in the owner's hooks: %+v", st.Hooks)
	}
}
