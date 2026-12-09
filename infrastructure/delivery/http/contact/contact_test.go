package contact

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appcontact "github.com/jahrulnr/nusashell/application/contact"
	appguard "github.com/jahrulnr/nusashell/application/guard"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repocontact "github.com/jahrulnr/nusashell/infrastructure/repository/contact"
	repoguard "github.com/jahrulnr/nusashell/infrastructure/repository/guard"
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

	if code, body := do(t, r, http.MethodGet, "/api/contact-rules/telegram", ""); code != 200 || body["unknownSender"] != "refuse" || body["intake"] != "queue" {
		t.Fatalf("default rule = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodPut, "/api/contact-rules/telegram", `{"unknownSender":"ask"}`); code != 200 || body["unknownSender"] != "ask" || body["intake"] != "queue" {
		t.Fatalf("set rule = %d %v", code, body)
	}
	if code, _ := do(t, r, http.MethodPut, "/api/contact-rules/telegram", `{"unknownSender":"maybe"}`); code != 400 {
		t.Fatalf("bad rule = %d", code)
	}
	// The mid-turn rule (ADR-0015 §7) rides the same resource: maybe one
	// field, maybe both, and never neither.
	if code, body := do(t, r, http.MethodPut, "/api/contact-rules/telegram", `{"intake":"steer"}`); code != 200 || body["intake"] != "steer" || body["unknownSender"] != "ask" {
		t.Fatalf("intake only = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodGet, "/api/contact-rules/telegram", ""); code != 200 || body["intake"] != "steer" || body["unknownSender"] != "ask" {
		t.Fatalf("stored intake = %d %v", code, body)
	}
	// Setting only the stranger rule keeps the stored intake.
	if code, body := do(t, r, http.MethodPut, "/api/contact-rules/telegram", `{"unknownSender":"guest"}`); code != 200 || body["intake"] != "steer" || body["unknownSender"] != "guest" {
		t.Fatalf("rule only = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodPut, "/api/contact-rules/whatsapp", `{"unknownSender":"ask","intake":"steer"}`); code != 200 || body["intake"] != "steer" || body["unknownSender"] != "ask" {
		t.Fatalf("both fields = %d %v", code, body)
	}
	// A fresh channel's row starts at queue.
	if code, body := do(t, r, http.MethodGet, "/api/contact-rules/whatsapp", ""); code != 200 || body["intake"] != "steer" {
		t.Fatalf("whatsapp rules = %d %v", code, body)
	}
	for _, bad := range []string{`{}`, `{"intake":"fast"}`, `{"unknownSender":"refuse","intake":""}`} {
		if code, _ := do(t, r, http.MethodPut, "/api/contact-rules/telegram", bad); code != 400 {
			t.Fatalf("%s = %d, want 400", bad, code)
		}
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

func TestContactBriefAndModelRoutes(t *testing.T) {
	r := router(t)
	code, c := do(t, r, http.MethodPost, "/api/contacts",
		`{"name":"Ana","policy":"trusted","brief":"formal Indonesian","model":{"provider":"or","model":"auto"}}`)
	if code != 201 || c["brief"] != "formal Indonesian" {
		t.Fatalf("create = %d %v", code, c)
	}
	id := c["id"].(string)
	model := c["model"].(map[string]any)
	if model["provider"] != "or" || model["model"] != "auto" {
		t.Fatalf("create model = %v", model)
	}
	// A patch with a malformed model or an over-long brief is a 400 and
	// changes nothing.
	if code, _ := do(t, r, http.MethodPatch, "/api/contacts/"+id, `{"model":{"agent":"a","provider":"p","model":"m"}}`); code != 400 {
		t.Fatalf("bad model = %d", code)
	}
	long := strings.Repeat("x", 2001)
	if code, _ := do(t, r, http.MethodPatch, "/api/contacts/"+id, `{"brief":"`+long+`"}`); code != 400 {
		t.Fatalf("long brief = %d", code)
	}
	// {} clears the model back to the Chat channels default.
	code, c = do(t, r, http.MethodPatch, "/api/contacts/"+id, `{"model":{}}`)
	if code != 200 || len(c["model"].(map[string]any)) != 0 {
		t.Fatalf("clear model = %d %v", code, c)
	}
	// Group brief and model ride the group routes.
	code, g := do(t, r, http.MethodPut, "/api/contact-groups",
		`{"channel":"telegram","chatId":"-1","name":"Team","ceiling":"trusted","memberDefault":"refuse","brief":"concise","model":{"agent":"claude"}}`)
	if code != 200 || g["brief"] != "concise" || g["model"].(map[string]any)["agent"] != "claude" {
		t.Fatalf("group = %d %v", code, g)
	}
	if code, _ := do(t, r, http.MethodPut, "/api/contact-groups",
		`{"channel":"telegram","chatId":"-2","ceiling":"trusted","memberDefault":"refuse","model":{"provider":"or"}}`); code != 400 {
		t.Fatalf("bad group model = %d", code)
	}
}

// guardProviders serves one OpenRouter provider whose catalog holds the
// decision model the guard slot names.
type guardProviders struct {
	drepo.Provider
}

func (guardProviders) Load(context.Context, string) (*aggregate.Provider, error) {
	p, err := aggregate.NewProvider("or", "", "https://openrouter.ai/api/v1", enum.StyleResponses)
	if err != nil {
		return nil, err
	}
	m, _ := entity.NewModel("fast")
	m.SetModelType(enum.ModelTypeDecision)
	p.SetModels([]entity.Model{m})
	return &p, nil
}

// guardDecide answers every guard question with choice (deny by default).
type guardDecide struct{ choice string }

func (g guardDecide) Choose(context.Context, *aggregate.Provider, entity.Model, valueobject.ChoiceQuestion) (valueobject.ChoiceAnswer, error) {
	if g.choice == "" {
		return valueobject.ChoiceAnswer{Choice: "deny"}, nil
	}
	// An allow needs the confidence bar to clear (ADR-0015 §4).
	conf := 0.9
	return valueobject.ChoiceAnswer{Choice: g.choice, Confidence: &conf}, nil
}

func TestGuardDecisionsRoute(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	repo := repocontact.New(db)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), appcontact.New(repo, repo, nil))
	guard := appguard.New(repoguard.New(db), guardProviders{}, guardDecide{}, nil, func() (string, string) { return "or", "fast" }, nil)
	RegisterGuard(r.Group("/api"), guard)

	d := guard.Check(t.Context(), valueobject.GuardQuery{
		Checkpoint: enum.GuardInput, ConversationID: "c_1", Channel: "telegram",
		ContactID: "contact_1", ContactName: "Ana", Policy: "trusted", Subject: "hello",
	})
	if d.ID == "" {
		t.Fatal("check minted no decision id")
	}
	code, body := do(t, r, http.MethodGet, "/api/guard-decisions?contact=contact_1", "")
	if code != 200 {
		t.Fatalf("list = %d %v", code, body)
	}
	decisions, _ := body["decisions"].([]any)
	if len(decisions) != 1 {
		t.Fatalf("decisions = %v", body)
	}
	row := decisions[0].(map[string]any)
	if row["id"] != d.ID || row["decision"] != "deny" || row["contactId"] != "contact_1" || row["model"] != "or/fast" {
		t.Fatalf("row = %v", row)
	}
	if code, _ := do(t, r, http.MethodGet, "/api/guard-decisions?contact=nobody", ""); code != 200 {
		t.Fatalf("empty filter = %d", code)
	}
	if code, body := do(t, r, http.MethodGet, "/api/guard-decisions?before=not-a-time", ""); code != 400 {
		t.Fatalf("bad before = %d %v", code, body)
	}
	for _, bad := range []string{"limit=0", "limit=-1", "limit=many"} {
		if code, _ := do(t, r, http.MethodGet, "/api/guard-decisions?"+bad, ""); code != 400 {
			t.Fatalf("%s = %d, want 400", bad, code)
		}
	}
}

// The listing reads the page's shared range and filters by checkpoint and
// verdict; an unknown value of any of them is a 400.
func TestGuardDecisionsFilters(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	gin.SetMode(gin.TestMode)
	r := gin.New()
	repo := repoguard.New(db)
	guard := appguard.New(repo, guardProviders{}, guardDecide{}, nil, func() (string, string) { return "or", "fast" }, nil)
	RegisterGuard(r.Group("/api"), guard)

	// One fresh deny at each checkpoint, one fresh allow, and one row from
	// outside the page's default window.
	for i, checkpoint := range []enum.GuardCheckpoint{enum.GuardInput, enum.GuardTool, enum.GuardReply} {
		d := guard.Check(t.Context(), valueobject.GuardQuery{
			Checkpoint: checkpoint, ConversationID: "c_1", Channel: "telegram",
			ContactID: "contact_1", ContactName: "Ana", Policy: "trusted", Subject: fmt.Sprintf("deny %d", i),
		})
		if d.Verdict != enum.GuardDeny {
			t.Fatalf("deny check %s = %+v", checkpoint, d)
		}
	}
	allow := appguard.New(repo, guardProviders{}, guardDecide{choice: "allow"}, nil, func() (string, string) { return "or", "fast" }, nil)
	if d := allow.Check(t.Context(), valueobject.GuardQuery{
		Checkpoint: enum.GuardReply, ConversationID: "c_2", Channel: "telegram",
		ContactID: "contact_1", ContactName: "Ana", Policy: "trusted", Subject: "fine",
	}); d.Verdict != enum.GuardAllow {
		t.Fatalf("allow check = %+v", d)
	}
	// 20 days back: outside the default 7d window, inside 30d.
	old := time.Now().Add(-20 * 24 * time.Hour)
	if err := repo.Record(t.Context(), valueobject.GuardRecord{
		ID: "guard_old", At: old, ConversationID: "c_old", Channel: "telegram",
		ContactID: "contact_1", ContactName: "Ana", Checkpoint: enum.GuardInput,
		Verdict: enum.GuardDeny, Reason: "an old deny", Model: "or/fast",
	}); err != nil {
		t.Fatal(err)
	}

	list := func(query string) []any {
		t.Helper()
		code, body := do(t, r, http.MethodGet, "/api/guard-decisions?"+query, "")
		if code != 200 {
			t.Fatalf("%s = %d %v", query, code, body)
		}
		rows, _ := body["decisions"].([]any)
		return rows
	}
	ids := func(rows []any) []string {
		out := make([]string, 0, len(rows))
		for _, row := range rows {
			out = append(out, row.(map[string]any)["id"].(string))
		}
		return out
	}

	// The default range is the page's 7d; the 30-day-old row is outside it.
	if got := ids(list("")); slices.Contains(got, "guard_old") || len(got) != 4 {
		t.Fatalf("default range ids = %v", got)
	}
	if got := ids(list("range=30d")); !slices.Contains(got, "guard_old") || len(got) != 5 {
		t.Fatalf("30d range ids = %v", got)
	}
	if got := ids(list("range=24h")); slices.Contains(got, "guard_old") || len(got) != 4 {
		t.Fatalf("24h range ids = %v", got)
	}
	// checkpoint narrows: the one tool check.
	tool := list("checkpoint=tool")
	if len(tool) != 1 || tool[0].(map[string]any)["checkpoint"] != "tool" {
		t.Fatalf("checkpoint filter = %v", tool)
	}
	// verdict narrows: deny is everything but the one allow.
	deny := list("verdict=deny")
	if len(deny) != 3 {
		t.Fatalf("verdict deny = %d rows", len(deny))
	}
	for _, row := range deny {
		if row.(map[string]any)["decision"] != "deny" {
			t.Fatalf("verdict filter row = %v", row)
		}
	}
	if got := list("verdict=allow"); len(got) != 1 {
		t.Fatalf("verdict allow = %v", got)
	}
	// Filters combine.
	if got := list("checkpoint=reply&verdict=allow"); len(got) != 1 {
		t.Fatalf("combined filters = %v", got)
	}
	if got := list("checkpoint=input&verdict=allow"); len(got) != 0 {
		t.Fatalf("combined filters = %v", got)
	}
	for _, bad := range []string{"checkpoint=tool-typo", "verdict=maybe", "range=1y"} {
		if code, body := do(t, r, http.MethodGet, "/api/guard-decisions?"+bad, ""); code != 400 {
			t.Fatalf("%s = %d %v, want 400", bad, code, body)
		}
	}
}
