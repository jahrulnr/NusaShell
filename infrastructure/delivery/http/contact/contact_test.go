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
	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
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

	if code, body := do(t, r, http.MethodGet, "/api/contact-rules/telegram", ""); code != 200 || body["unknownSender"] != "refuse" || body["intake"] != "queue" || body["replies"] != "final" {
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
	// The replies rule (ADR-0015 §9) rides the same resource: one field
	// alone, and the stored rules beside it stay put.
	if code, body := do(t, r, http.MethodPut, "/api/contact-rules/telegram", `{"replies":"progress"}`); code != 200 || body["replies"] != "progress" || body["intake"] != "steer" || body["unknownSender"] != "guest" {
		t.Fatalf("replies only = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodGet, "/api/contact-rules/telegram", ""); code != 200 || body["replies"] != "progress" || body["intake"] != "steer" || body["unknownSender"] != "guest" {
		t.Fatalf("stored replies = %d %v", code, body)
	}
	for _, bad := range []string{`{}`, `{"intake":"fast"}`, `{"unknownSender":"refuse","intake":""}`, `{"replies":"fast"}`, `{"replies":""}`} {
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

func (g guardDecide) Choose(_ context.Context, _ *aggregate.Provider, _ string, _ entity.Model, _ valueobject.ChoiceQuestion) (valueobject.ChoiceAnswer, error) {
	if g.choice == "" {
		return valueobject.ChoiceAnswer{Choice: "deny"}, nil
	}
	// Confidence is audit data, never a bar (ADR-0015 §4).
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
	guard := appguard.New(repoguard.New(db), guardProviders{}, guardDecide{}, nil, testCredentials{}, nil, func() (string, string) { return "or", "fast" }, nil)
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
	guard := appguard.New(repo, guardProviders{}, guardDecide{}, nil, testCredentials{}, nil, func() (string, string) { return "or", "fast" }, nil)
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
	allow := appguard.New(repo, guardProviders{}, guardDecide{choice: "allow"}, nil, testCredentials{}, nil, func() (string, string) { return "or", "fast" }, nil)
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

// A configuration-change row rides the same listing as id/at/kind/change —
// never the decision fields it does not have — and the contact filter
// covers it through the reused contact_id column.
func TestGuardDecisionsChangeRows(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	gin.SetMode(gin.TestMode)
	r := gin.New()
	repo := repoguard.New(db)
	guard := appguard.New(repo, guardProviders{}, guardDecide{}, nil, testCredentials{}, nil, func() (string, string) { return "", "" }, nil)
	RegisterGuard(r.Group("/api"), guard)

	chg, ok := valueobject.NewGuardChange("guard_chg", time.Now(), enum.GuardScopeContact, "contact_1",
		valueobject.AllGuardCheckpoints, valueobject.GuardCheckpoints{}, true)
	if !ok {
		t.Fatal("fixture change reported no row")
	}
	if err := repo.Record(t.Context(), chg); err != nil {
		t.Fatal(err)
	}
	if err := repo.Record(t.Context(), valueobject.GuardRecord{
		ID: "guard_dec", At: time.Now().Add(-time.Second), ContactID: "contact_1", ContactName: "Ana",
		Checkpoint: enum.GuardInput, Verdict: enum.GuardDeny, Kind: enum.GuardAuditDecision,
	}); err != nil {
		t.Fatal(err)
	}
	code, body := do(t, r, http.MethodGet, "/api/guard-decisions", "")
	if code != 200 {
		t.Fatalf("list = %d %v", code, body)
	}
	rows, _ := body["decisions"].([]any)
	if len(rows) != 2 {
		t.Fatalf("decisions = %v", body)
	}
	change := rows[0].(map[string]any)
	if change["id"] != "guard_chg" || change["kind"] != "change" {
		t.Fatalf("change row head = %v", change)
	}
	for _, absent := range []string{"checkpoint", "decision", "reason", "confidence", "latencyMs", "inputTokens", "outputTokens", "model", "contactName"} {
		if _, ok := change[absent]; ok {
			t.Fatalf("change row carried decision field %q: %v", absent, change)
		}
	}
	payload, _ := change["change"].(map[string]any)
	if payload["actor"] != "owner" || payload["scopeKind"] != "contact" || payload["scopeId"] != "contact_1" ||
		payload["guardAssigned"] != true {
		t.Fatalf("change payload = %v", payload)
	}
	before, _ := payload["before"].(map[string]any)
	if before["input"] != true || before["tool"] != true || before["reply"] != true {
		t.Fatalf("before = %v", before)
	}
	after, _ := payload["after"].(map[string]any)
	if after["input"] != false || after["tool"] != false || after["reply"] != false {
		t.Fatalf("after = %v", after)
	}
	dec := rows[1].(map[string]any)
	if dec["kind"] != "decision" || dec["decision"] != "deny" || dec["checkpoint"] != "input" {
		t.Fatalf("decision row = %v", dec)
	}
	// The contact filter sees the change; the checkpoint filter does not.
	if code, body := do(t, r, http.MethodGet, "/api/guard-decisions?contact=contact_1", ""); code != 200 {
		t.Fatalf("contact filter = %d", code)
	} else if rows, _ := body["decisions"].([]any); len(rows) != 2 {
		t.Fatalf("contact filter rows = %v", body)
	}
	if code, body := do(t, r, http.MethodGet, "/api/guard-decisions?checkpoint=input", ""); code != 200 {
		t.Fatalf("checkpoint filter = %d", code)
	} else if rows, _ := body["decisions"].([]any); len(rows) != 1 || rows[0].(map[string]any)["kind"] != "decision" {
		t.Fatalf("checkpoint filter rows = %v", body)
	}
}

// directorySources is the discovery the channel app would answer, without a
// live channel: a WhatsApp that lists people but not groups, and a Telegram
// that can list neither.
type directorySources struct{}

func (directorySources) Discover(context.Context) []appcontact.ChannelDiscovery {
	return []appcontact.ChannelDiscovery{
		{Channel: "telegram", Connected: false, Offered: false},
		{Channel: "whatsapp", Connected: true, Offered: true, Live: dservice.ChannelDirectory{
			People:      []dservice.DirectoryPerson{{ExternalID: "6281234567890@s.whatsapp.net", Name: "Budi"}},
			GroupsError: "WhatsApp is not connected",
		}},
	}
}

func (directorySources) ServingModels(context.Context) ([]valueobject.ServingModel, error) {
	return []valueobject.ServingModel{{Provider: "or", Model: "auto"}}, nil
}

// The directory endpoint answers the contract's page shape: a seeded
// record, a discovered person with no record, a joined-but-not-added group,
// and the coverage row that says WhatsApp cannot list groups right now. The
// entry endpoint answers one entry with its duplicates resolved.
func TestDirectoryRoute(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	repo := repocontact.New(db)
	app := appcontact.New(repo, repo, nil)
	app.UseDirectory(directorySources{})
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), app)

	if code, body := do(t, r, http.MethodPost, "/api/contacts",
		`{"name":"Ana","policy":"trusted","identities":[{"channel":"whatsapp","externalId":"6281234567890@s.whatsapp.net"}]}`); code != 201 {
		t.Fatalf("seed contact = %d %v", code, body)
	}
	joined, err := aggregate.NewContactGroup("whatsapp", "120363@g.us", "Kopi Pagi", valueobject.ContactPolicyTrusted, enum.UnknownSenderGuest, time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveGroup(t.Context(), joined, nil); err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordRequest(t.Context(), valueobject.ContactRequest{Channel: "telegram", ExternalID: "77", Name: "Rina",
		FirstAt: time.Unix(200, 0), LastAt: time.Unix(200, 0)}); err != nil {
		t.Fatal(err)
	}

	// kind defaults to person; the page carries items, the cursor, the
	// matched count, unfiltered totals, and coverage.
	code, doc := do(t, r, http.MethodGet, "/api/contacts/directory", "")
	if code != 200 {
		t.Fatalf("directory = %d %v", code, doc)
	}
	people, _ := doc["items"].([]any)
	if doc["next"] != "" || doc["matched"].(float64) != 2 {
		t.Fatalf("page envelope %v", doc)
	}
	counts, _ := doc["counts"].(map[string]any)
	if counts["people"].(float64) != 2 || counts["groups"].(float64) != 1 {
		t.Fatalf("counts %v", counts)
	}
	coverage, _ := doc["coverage"].([]any)
	if len(coverage) != 2 {
		t.Fatalf("coverage rows %v", coverage)
	}
	if _, ok := doc["owner"]; !ok {
		t.Fatalf("owner key missing %v", doc)
	}
	if doc["owner"] != nil {
		t.Fatalf("owner = %v, want null without an owner contact", doc["owner"])
	}
	if len(people) != 2 {
		t.Fatalf("people page %v", people)
	}
	// The discovered person folds into the record that holds his identity;
	// recorded sorts before discovered.
	ana := people[0].(map[string]any)
	if ana["status"] != "trusted" || ana["kind"] != "person" || ana["recorded"] != true || ana["enabled"] != true ||
		ana["name"] != "Ana" || ana["nameSource"] != "contact" {
		t.Fatalf("recorded person %v", ana)
	}
	rina := people[1].(map[string]any)
	if rina["status"] != "off" || rina["statusReason"] != "stranger_rule" || rina["recorded"] != false ||
		rina["nameSource"] != "request" || rina["kind"] != "person" {
		t.Fatalf("discovered person %v", rina)
	}

	// The group page answers the one kind asked for.
	code, gpage := do(t, r, http.MethodGet, "/api/contacts/directory?kind=group", "")
	if code != 200 {
		t.Fatalf("group page = %d %v", code, gpage)
	}
	if _, ok := gpage["owner"]; !ok || gpage["owner"] != nil {
		t.Fatalf("group page owner %v", gpage["owner"])
	}
	groups, _ := gpage["items"].([]any)
	if len(groups) != 1 {
		t.Fatalf("group items %v", groups)
	}
	// The group is recorded but the channel cannot confirm it is joined:
	// status stays its decision, health carries the doubt.
	kopi := groups[0].(map[string]any)
	if kopi["status"] != "guests_allowed" || kopi["ceiling"] != "trusted" || kopi["chatId"] != "120363@g.us" ||
		kopi["enabled"] != true || kopi["updatedAt"] == nil {
		t.Fatalf("group %v", kopi)
	}
	health, _ := kopi["health"].([]any)
	if len(health) != 1 || health[0] != "stale" {
		t.Fatalf("group health %v", health)
	}
	wa := coverage[1].(map[string]any)
	if wa["channel"] != "whatsapp" || wa["people"] != "address_book" || wa["groups"] != "seen_only" ||
		wa["connected"] != true || wa["error"] != "WhatsApp is not connected" || wa["strangerRule"] != "refuse" {
		t.Fatalf("whatsapp coverage %v", wa)
	}
	tg := coverage[0].(map[string]any)
	if tg["channel"] != "telegram" || tg["people"] != "seen_only" || tg["groups"] != "seen_only" || tg["connected"] != false {
		t.Fatalf("telegram coverage %v", tg)
	}

	// Paging: limit=1 walks the two people by cursor with no repeats.
	code, first := do(t, r, http.MethodGet, "/api/contacts/directory?limit=1", "")
	if code != 200 || first["next"] == "" {
		t.Fatalf("first page = %d %v", code, first)
	}
	code, second := do(t, r, http.MethodGet, "/api/contacts/directory?limit=1&cursor="+url.QueryEscape(first["next"].(string)), "")
	if code != 200 {
		t.Fatalf("second page = %d %v", code, second)
	}
	items1, _ := first["items"].([]any)
	items2, _ := second["items"].([]any)
	if len(items1) != 1 || len(items2) != 1 || items1[0].(map[string]any)["key"] == items2[0].(map[string]any)["key"] || second["next"] != "" {
		t.Fatalf("pages %v then %v", items1, items2)
	}

	// The entry endpoint answers one entry with duplicates resolved.
	contactID := ana["contactId"].(string)
	code, view := do(t, r, http.MethodGet, "/api/contacts/directory/entry?key=contact%3A"+contactID, "")
	if code != 200 {
		t.Fatalf("entry = %d %v", code, view)
	}
	entry, _ := view["entry"].(map[string]any)
	dups, _ := view["duplicates"].([]any)
	if entry["key"] != "contact:"+contactID || entry["name"] != "Ana" || dups == nil {
		t.Fatalf("entry view %v", view)
	}
	code, rview := do(t, r, http.MethodGet, "/api/contacts/directory/entry?key=person%3Atelegram%3A77", "")
	if code != 200 || rview["entry"].(map[string]any)["name"] != "Rina" {
		t.Fatalf("request entry = %d %v", code, rview)
	}

	// Malformed page requests are 400s; an absent key is a 404.
	for _, bad := range []string{
		"/api/contacts/directory?kind=bogus",
		"/api/contacts/directory?kind=group&filter=allowed",
		"/api/contacts/directory?filter=nonsense",
		"/api/contacts/directory?limit=many",
		"/api/contacts/directory?limit=201",
		"/api/contacts/directory?cursor=@@@",
		"/api/contacts/directory/entry",
	} {
		if code, body := do(t, r, http.MethodGet, bad, ""); code != 400 {
			t.Fatalf("%s = %d %v, want 400", bad, code, body)
		}
	}
	if code, _ := do(t, r, http.MethodGet, "/api/contacts/directory/entry?key=contact%3Anope", ""); code != 404 {
		t.Fatalf("absent entry = %d, want 404", code)
	}

	// A refused save of a stale record is the existing 409 problem document.
	code, conflict := do(t, r, http.MethodPatch, "/api/contacts/"+contactID,
		`{"name":"Renamed","expectUpdatedAt":"2000-01-01T00:00:00Z"}`)
	if code != 409 || conflict["code"] != "save_conflict" {
		t.Fatalf("stale contact save = %d %v", code, conflict)
	}
	// Off rides the same routes as any other field.
	off := fmt.Sprintf(`{"enabled":false,"expectUpdatedAt":%q}`, ana["updatedAt"].(string))
	if code, body := do(t, r, http.MethodPatch, "/api/contacts/"+contactID, off); code != 200 || body["enabled"] != false {
		t.Fatalf("turn off = %d %v", code, body)
	}
}

// S1/S4: GET /api/contacts pages — {items, page{offset,limit,total,
// hasMore}} — and refuses malformed paging parameters with 400.
func TestContactListPagingRoute(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	repo := repocontact.New(db)
	app := appcontact.New(repo, repo, nil)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), app)
	for i := range 120 {
		if _, err := app.Create(t.Context(), appcontact.CreateInput{
			Name: fmt.Sprintf("Contact %03d", i), Policy: "trusted",
		}); err != nil {
			t.Fatal(err)
		}
	}

	page := func(query string) map[string]any {
		t.Helper()
		code, body := do(t, r, http.MethodGet, "/api/contacts?"+query, "")
		if code != 200 {
			t.Fatalf("%s = %d %v", query, code, body)
		}
		return body
	}
	meta := func(body map[string]any) map[string]any { return body["page"].(map[string]any) }

	body := page("offset=50&limit=50")
	items := body["items"].([]any)
	p := meta(body)
	if len(items) != 50 || p["total"].(float64) != 120 || p["hasMore"] != true ||
		p["offset"].(float64) != 50 || p["limit"].(float64) != 50 {
		t.Fatalf("middle page = %d items %v", len(items), p)
	}
	if items[0].(map[string]any)["name"] != "Contact 050" || items[49].(map[string]any)["name"] != "Contact 099" {
		t.Fatalf("middle page names = %v … %v", items[0], items[49])
	}
	body = page("offset=100&limit=50")
	if len(body["items"].([]any)) != 20 || meta(body)["hasMore"] != false {
		t.Fatalf("last page = %v", meta(body))
	}
	body = page("offset=500&limit=50")
	if got := body["items"].([]any); got == nil || len(got) != 0 || meta(body)["hasMore"] != false {
		t.Fatalf("past end = %v %v", body["items"], meta(body))
	}
	// Defaults: offset 0, limit 50.
	body = page("")
	if len(body["items"].([]any)) != 50 || meta(body)["limit"].(float64) != 50 {
		t.Fatalf("default page = %v", meta(body))
	}
	for _, bad := range []string{"limit=0", "limit=201", "limit=x", "offset=-1"} {
		if code, _ := do(t, r, http.MethodGet, "/api/contacts?"+bad, ""); code != 400 {
			t.Fatalf("%s = %d, want 400", bad, code)
		}
	}
}

// offChannels on the wire: a patch replaces the list and answers it
// normalized, leaving it out keeps it, and an unknown name is a 400 that
// changes nothing. The owner takes both switches like anyone else.
func TestContactOffChannelsRoutes(t *testing.T) {
	r := router(t)
	list := func(body map[string]any) string {
		raw, _ := json.Marshal(body["offChannels"])
		return string(raw)
	}
	code, ana := do(t, r, http.MethodPost, "/api/contacts", `{"name":"Ana","policy":"owner","offChannels":["whatsapp"]}`)
	if code != 201 || list(ana) != `["whatsapp"]` {
		t.Fatalf("create = %d %v", code, ana)
	}
	if code, body := do(t, r, http.MethodPost, "/api/contacts", `{"name":"Budi","policy":"trusted"}`); code != 201 || list(body) != `[]` {
		t.Fatalf("create without a list = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodPost, "/api/contacts", `{"name":"Citra","policy":"trusted","offChannels":["signal"]}`); code != 400 {
		t.Fatalf("create with an unknown channel = %d %v", code, body)
	}
	path := "/api/contacts/" + ana["id"].(string)
	if code, body := do(t, r, http.MethodPatch, path, `{"offChannels":["Telegram","telegram"]}`); code != 200 || list(body) != `["telegram"]` {
		t.Fatalf("patch = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodPatch, path, `{"enabled":false}`); code != 200 || body["enabled"] != false || list(body) != `["telegram"]` {
		t.Fatalf("patch without the list = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodPatch, path, `{"name":"X","offChannels":["signal"]}`); code != 400 {
		t.Fatalf("unknown channel = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodGet, path, ""); code != 200 || body["name"] != "Ana" || list(body) != `["telegram"]` {
		t.Fatalf("after a refused patch = %d %v", code, body)
	}
	if code, body := do(t, r, http.MethodPatch, path, `{"enabled":true,"offChannels":[]}`); code != 200 || body["enabled"] != true || list(body) != `[]` {
		t.Fatalf("clear = %d %v", code, body)
	}
}
