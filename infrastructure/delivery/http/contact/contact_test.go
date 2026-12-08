package contact

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appcontact "github.com/jahrulnr/nusashell/application/contact"
	repocontact "github.com/jahrulnr/nusashell/infrastructure/repository/contact"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func router(t *testing.T) *gin.Engine {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	repo := repocontact.New(db)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), appcontact.New(repo, repo, nil))
	return r
}

func do(t *testing.T, r *gin.Engine, method, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestContactRoutes(t *testing.T) {
	r := router(t)
	code, ana := do(t, r, http.MethodPost, "/api/contacts",
		`{"name":"Ana","policy":"trusted","identities":[{"channel":"whatsapp","externalId":"6281234567890@s.whatsapp.net"}]}`)
	if code != 201 || ana["id"] == "" {
		t.Fatalf("create = %d %v", code, ana)
	}
	id := ana["id"].(string)
	code, tg := do(t, r, http.MethodPost, "/api/contacts", `{"name":"ana","policy":"guest","identities":[{"channel":"telegram","externalId":"42"}]}`)
	if code != 201 {
		t.Fatalf("second create = %d %v", code, tg)
	}
	if code, body := do(t, r, http.MethodPost, "/api/contacts",
		`{"name":"Taken","policy":"guest","identities":[{"channel":"telegram","externalId":"42"}]}`); code != 409 {
		t.Fatalf("a held identity = %d %v, want 409", code, body)
	}
	if code, body := do(t, r, http.MethodGet, "/api/contact-suggestions", ""); code != 200 || len(body["items"].([]any)) != 1 {
		t.Fatalf("suggestions = %d %v", code, body)
	}
	code, merged := do(t, r, http.MethodPost, "/api/contacts/"+id+"/merge", `{"from":"`+tg["id"].(string)+`"}`)
	if code != 200 || len(merged["identities"].([]any)) != 2 || merged["policy"] != "trusted" {
		t.Fatalf("merge = %d %v", code, merged)
	}
	if code, body := do(t, r, http.MethodPatch, "/api/contacts/"+id, `{"notes":"my manager","policy":"owner"}`); code != 200 || body["notes"] != "my manager" {
		t.Fatalf("patch = %d %v", code, body)
	}
	if code, _ := do(t, r, http.MethodDelete, "/api/contacts/"+id, ""); code != 409 {
		t.Fatalf("deleting the owner = %d, want 409", code)
	}
	if code, body := do(t, r, http.MethodPatch, "/api/contacts/"+id, `{"policy":"boss"}`); code != 400 {
		t.Fatalf("unknown policy = %d %v", code, body)
	}

	group := url.Values{"channel": {"whatsapp"}, "chatId": {"120363@g.us"}}.Encode()
	if code, body := do(t, r, http.MethodPut, "/api/contact-groups", `{"channel":"whatsapp","chatId":"120363@g.us","name":"Team","ceiling":"trusted","memberDefault":"guest"}`); code != 200 || body["name"] != "Team" {
		t.Fatalf("save group = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodPut, "/api/contact-groups", `{"channel":"whatsapp","chatId":"1@g.us","ceiling":"blocked","memberDefault":"guest"}`); code != 400 {
		t.Fatalf("blocked ceiling = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodGet, "/api/contact-groups", ""); code != 200 || len(body["items"].([]any)) != 1 {
		t.Fatalf("groups = %d %v", code, body)
	}
	if code, _ := do(t, r, http.MethodDelete, "/api/contact-groups?"+group, ""); code != 204 {
		t.Fatalf("delete group = %d", code)
	}

	if code, body := do(t, r, http.MethodGet, "/api/contact-rules/telegram", ""); code != 200 || body["unknownSender"] != "refuse" {
		t.Fatalf("default rule = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodPut, "/api/contact-rules/telegram", `{"unknownSender":"ask"}`); code != 200 || body["unknownSender"] != "ask" {
		t.Fatalf("set rule = %d %v", code, body)
	}
	if code, _ := do(t, r, http.MethodPut, "/api/contact-rules/telegram", `{"unknownSender":"maybe"}`); code != 400 {
		t.Fatalf("bad rule = %d", code)
	}
	if code, body := do(t, r, http.MethodGet, "/api/contact-requests", ""); code != 200 || body["items"] == nil {
		t.Fatalf("requests = %d %v", code, body)
	}
}

func TestAccessPolicyRoutes(t *testing.T) {
	r := router(t)
	code, list := do(t, r, http.MethodGet, "/api/access-policies", "")
	if code != 200 {
		t.Fatalf("list = %d %v", code, list)
	}
	items := list["items"].([]any)
	if len(items) != 4 {
		t.Fatalf("built-ins = %v", items)
	}
	first := items[0].(map[string]any)
	if first["id"] != "owner" || first["builtIn"] != true {
		t.Fatalf("first policy = %v", first)
	}

	code, saved := do(t, r, http.MethodPut, "/api/access-policies/team",
		`{"tools":["exec","read_workspace"],"mcpServers":["docs"],"folders":["/work"],"projects":["p1"],"runtimes":["harness","agent"],"memoryScope":"none","turnsPerDay":5}`)
	if code != 200 || saved["id"] != "team" || saved["builtIn"] != false {
		t.Fatalf("save = %d %v", code, saved)
	}
	rules := saved["rules"].(map[string]any)
	if rules["turnsPerDay"].(float64) != 5 || rules["memoryScope"] != "none" {
		t.Fatalf("rules = %v", rules)
	}
	_, list = do(t, r, http.MethodGet, "/api/access-policies", "")
	items = list["items"].([]any)
	if len(items) != 5 || items[4].(map[string]any)["id"] != "team" {
		t.Fatalf("list after save = %v", items)
	}
	// PUT replaces the stored rules.
	code, saved = do(t, r, http.MethodPut, "/api/access-policies/team", `{"tools":["exec"],"memoryScope":"none"}`)
	if code != 200 || len(saved["rules"].(map[string]any)["tools"].([]any)) != 1 {
		t.Fatalf("replace = %d %v", code, saved)
	}

	if code, body := do(t, r, http.MethodPut, "/api/access-policies/owner", `{"tools":["exec"],"memoryScope":"none"}`); code != 400 {
		t.Fatalf("built-in update = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodPut, "/api/access-policies/Bad_Id", `{}`); code != 400 {
		t.Fatalf("malformed id = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodPut, "/api/access-policies/bad", `{"folders":["relative/path"]}`); code != 400 {
		t.Fatalf("bad rules = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodPut, "/api/access-policies/neg", `{"turnsPerDay":-2}`); code != 400 {
		t.Fatalf("negative quota = %d %v", code, body)
	}
}

func TestContactAccessOverrideRoutes(t *testing.T) {
	r := router(t)
	if code, body := do(t, r, http.MethodPut, "/api/access-policies/team", `{"tools":["exec"],"memoryScope":"none"}`); code != 200 {
		t.Fatalf("policy = %d %v", code, body)
	}
	code, c := do(t, r, http.MethodPost, "/api/contacts",
		`{"name":"B","policy":"team","accessOverride":{"tools":["read_workspace"],"turnsPerDay":3}}`)
	if code != 201 {
		t.Fatalf("create = %d %v", code, c)
	}
	id := c["id"].(string)
	override := c["accessOverride"].(map[string]any)
	if override["turnsPerDay"].(float64) != 3 || len(override["tools"].([]any)) != 1 {
		t.Fatalf("create override = %v", override)
	}

	// A present override replaces the whole object; an absent one keeps it.
	code, c = do(t, r, http.MethodPatch, "/api/contacts/"+id, `{"accessOverride":{"folders":["/work"]}}`)
	if code != 200 {
		t.Fatalf("patch = %d %v", code, c)
	}
	override = c["accessOverride"].(map[string]any)
	if _, kept := override["tools"]; kept || len(override["folders"].([]any)) != 1 {
		t.Fatalf("patch override = %v", override)
	}
	code, c = do(t, r, http.MethodPatch, "/api/contacts/"+id, `{"notes":"hi"}`)
	if code != 200 {
		t.Fatalf("patch notes = %d %v", code, c)
	}
	if len(c["accessOverride"].(map[string]any)) != 1 {
		t.Fatalf("notes patch dropped override = %v", c["accessOverride"])
	}

	// {} clears the override entirely.
	code, c = do(t, r, http.MethodPatch, "/api/contacts/"+id, `{"accessOverride":{}}`)
	if code != 200 || len(c["accessOverride"].(map[string]any)) != 0 {
		t.Fatalf("clear = %d %v", code, c)
	}
	code, got := do(t, r, http.MethodGet, "/api/contacts/"+id, "")
	if code != 200 || len(got["accessOverride"].(map[string]any)) != 0 {
		t.Fatalf("get = %d %v", code, got)
	}

	// Owner memory scope on a non-owner policy is refused, at create and patch.
	if code, body := do(t, r, http.MethodPost, "/api/contacts",
		`{"name":"X","policy":"trusted","accessOverride":{"memoryScope":"owner"}}`); code != 400 {
		t.Fatalf("create owner memory = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodPatch, "/api/contacts/"+id,
		`{"policy":"trusted","accessOverride":{"memoryScope":"owner"}}`); code != 400 {
		t.Fatalf("patch owner memory = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodPost, "/api/contacts", `{"name":"Y","policy":"ghost-policy"}`); code != 400 {
		t.Fatalf("unknown policy = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodPatch, "/api/contacts/"+id, `{"policy":"ghost-policy"}`); code != 400 {
		t.Fatalf("patch unknown policy = %d %v", code, body)
	}
}
