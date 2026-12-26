package admin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func runContacts(t *testing.T, srv *httptest.Server, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	args = append(args, "--addr", strings.TrimPrefix(srv.URL, "http://"))
	code := Contacts(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestContactsCommands(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{"id":"contact_1"}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runContacts(t, srv, "add", "--name", "Bos", "--policy", "trusted",
		"--id", "whatsapp:6281234567890@s.whatsapp.net", "--id", "telegram:42")
	if code != 0 || f.method != "POST" || f.path != "/api/contacts" || !strings.Contains(out, `"contact_1"`) {
		t.Fatalf("add: %d %q %q %s %s", code, out, errOut, f.method, f.path)
	}
	want := `{"brief":"","identities":[{"channel":"whatsapp","externalId":"6281234567890@s.whatsapp.net"},{"channel":"telegram","externalId":"42"}],"model":{},"name":"Bos","notes":"","policy":"trusted"}`
	if got, _ := json.Marshal(f.body); string(got) != want {
		t.Fatalf("add body = %s", got)
	}
	// set sends only the flags given; --id replaces the identities.
	if code, _, _ = runContacts(t, srv, "set", "contact_1", "--notes", "formal Indonesian"); code != 0 || f.method != "PATCH" ||
		f.path != "/api/contacts/contact_1" || len(f.body) != 1 || f.body["notes"] != "formal Indonesian" {
		t.Fatalf("set = %d %s %s %v", code, f.method, f.path, f.body)
	}
	// --brief and --model patch as given; an empty --model clears it.
	if code, _, _ = runContacts(t, srv, "set", "contact_1", "--brief", "formal Indonesian", "--model", "agent:claude"); code != 0 ||
		f.body["brief"] != "formal Indonesian" || len(f.body) != 2 {
		t.Fatalf("set brief/model = %d %v", code, f.body)
	}
	if got, _ := json.Marshal(f.body["model"]); string(got) != `{"agent":"claude"}` {
		t.Fatalf("set model body = %s", got)
	}
	if code, _, _ = runContacts(t, srv, "set", "contact_1", "--model", "or/auto", "--brief", ""); code != 0 {
		t.Fatalf("set provider model = %d", code)
	}
	if got, _ := json.Marshal(f.body["model"]); string(got) != `{"model":"auto","provider":"or"}` {
		t.Fatalf("provider model body = %s", got)
	}
	if code, _, _ = runContacts(t, srv, "set", "contact_1", "--model", ""); code != 0 {
		t.Fatalf("clear model = %d", code)
	}
	if got, _ := json.Marshal(f.body["model"]); string(got) != `{}` {
		t.Fatalf("cleared model body = %s", got)
	}
	if code, _, _ = runContacts(t, srv, "merge", "contact_1", "contact_2"); code != 0 || f.path != "/api/contacts/contact_1/merge" || f.body["from"] != "contact_2" {
		t.Fatalf("merge = %d %s %v", code, f.path, f.body)
	}
	if code, _, _ = runContacts(t, srv, "group-set", "--channel", "whatsapp", "--chat", "120363@g.us", "--ceiling", "trusted", "--member-default", "refuse"); code != 0 ||
		f.method != "PUT" || f.path != "/api/contact-groups" || f.body["chatId"] != "120363@g.us" || f.body["memberDefault"] != "refuse" {
		t.Fatalf("group-set = %d %s %v", code, f.path, f.body)
	}
	if code, _, _ = runContacts(t, srv, "rule", "telegram", "ask"); code != 0 || f.method != "PUT" || f.path != "/api/contact-rules/telegram" || f.body["unknownSender"] != "ask" {
		t.Fatalf("rule set = %d %s %v", code, f.path, f.body)
	}
	if code, _, _ = runContacts(t, srv, "dismiss", "--channel", "whatsapp", "--id", "1@lid"); code != 0 || f.method != "DELETE" ||
		f.path != "/api/contact-requests" || !strings.Contains(f.query, "externalId=1%40lid") {
		t.Fatalf("dismiss = %d %s %s", code, f.path, f.query)
	}
	// group-set carries brief and model too.
	if code, _, _ = runContacts(t, srv, "group-set", "--channel", "whatsapp", "--chat", "120363@g.us", "--ceiling", "trusted", "--member-default", "refuse", "--brief", "concise", "--model", "agent:claude"); code != 0 ||
		f.body["brief"] != "concise" {
		t.Fatalf("group-set brief/model = %d %v", code, f.body)
	}
	if got, _ := json.Marshal(f.body["model"]); string(got) != `{"agent":"claude"}` {
		t.Fatalf("group model body = %s", got)
	}
	for _, bad := range [][]string{{"add", "--name", "x"}, {"set", "contact_1"}, {"add", "--name", "x", "--policy", "guest", "--id", "nochannel"},
		{"set", "contact_1", "--model", "agent:"}, {"set", "contact_1", "--model", "oronly"},
		{"merge", "contact_1"}, {"group-remove", "--channel", "whatsapp"}, {"bogus"}} {
		if code, _, _ := runContacts(t, srv, bad...); code != 2 {
			t.Fatalf("%v must be a usage error, got %d", bad, code)
		}
	}
}

// pagedContacts answers GET /api/contacts with a real page envelope over
// total synthetic contacts and records every query it saw.
type pagedContacts struct {
	total   int
	queries []string
}

func (p *pagedContacts) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/auth/status" {
		w.Write([]byte(`{"required":false}`))
		return
	}
	p.queries = append(p.queries, r.URL.RawQuery)
	q := r.URL.Query()
	offset, _ := strconv.Atoi(q.Get("offset"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	end := min(offset+limit, p.total)
	items := make([]map[string]string, 0, end-offset)
	for i := offset; i < end; i++ {
		items = append(items, map[string]string{"id": fmt.Sprintf("contact_%d", i), "name": fmt.Sprintf("Contact %03d", i)})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"items": items,
		"page":  map[string]any{"offset": offset, "limit": limit, "total": p.total, "hasMore": end < p.total},
	})
}

// S7: `contacts list` prints the server's page and names the --all escape
// on stderr; --all merges every page at limit=200; --q and --limit reach
// the request.
func TestContactsListPaging(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	f := &pagedContacts{total: 120}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runContacts(t, srv, "list")
	if code != 0 {
		t.Fatalf("list = %d %s", code, errOut)
	}
	var page struct {
		Items []json.RawMessage `json:"items"`
		Page  struct {
			Total   int  `json:"total"`
			HasMore bool `json:"hasMore"`
		} `json:"page"`
	}
	if err := json.Unmarshal([]byte(out), &page); err != nil {
		t.Fatalf("list stdout not JSON: %v\n%s", err, out)
	}
	if len(page.Items) != 50 || page.Page.Total != 120 || !page.Page.HasMore {
		t.Fatalf("list page = %d of %d hasMore=%v", len(page.Items), page.Page.Total, page.Page.HasMore)
	}
	if want := "showing 50 of 120 contacts; pass --all for every page\n"; errOut != want {
		t.Fatalf("stderr = %q, want %q", errOut, want)
	}
	if len(f.queries) != 1 || !strings.Contains(f.queries[0], "limit=50") || !strings.Contains(f.queries[0], "offset=0") {
		t.Fatalf("list queries = %v", f.queries)
	}

	f = &pagedContacts{total: 250}
	srv2 := httptest.NewServer(f)
	defer srv2.Close()
	code, out, errOut = runContacts(t, srv2, "list", "--all")
	if code != 0 {
		t.Fatalf("list --all = %d %s", code, errOut)
	}
	var all struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		t.Fatalf("--all stdout not JSON: %v", err)
	}
	if len(all.Items) != 250 {
		t.Fatalf("--all items = %d, want 250", len(all.Items))
	}
	if len(f.queries) != 2 {
		t.Fatalf("--all requests = %v", f.queries)
	}
	for _, query := range f.queries {
		if !strings.Contains(query, "limit=200") {
			t.Fatalf("--all page size = %q", query)
		}
	}
	if errOut != "" {
		t.Fatalf("--all stderr = %q, want empty", errOut)
	}

	f = &pagedContacts{total: 120}
	srv3 := httptest.NewServer(f)
	defer srv3.Close()
	if code, _, _ = runContacts(t, srv3, "list", "--q", "growth", "--limit", "10"); code != 0 {
		t.Fatalf("list --q --limit = %d", code)
	}
	if len(f.queries) != 1 || !strings.Contains(f.queries[0], "q=growth") || !strings.Contains(f.queries[0], "limit=10") {
		t.Fatalf("filtered queries = %v", f.queries)
	}
}

// --answer and --off-channels send enabled and offChannels, and only when
// they are given; a bad --answer never reaches the server.
func TestContactsAnswerFlags(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{"id":"contact_1"}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"set", "contact_1", "--answer", "off"}, `{"enabled":false}`},
		{[]string{"set", "contact_1", "--answer", "on", "--off-channels", "telegram, whatsapp"}, `{"enabled":true,"offChannels":["telegram","whatsapp"]}`},
		{[]string{"set", "contact_1", "--off-channels", ""}, `{"offChannels":[]}`},
		{[]string{"set", "contact_1", "--notes", "n"}, `{"notes":"n"}`},
		{[]string{"add", "--name", "Ana", "--policy", "trusted", "--answer", "off", "--off-channels", "telegram"},
			`{"brief":"","enabled":false,"identities":[],"model":{},"name":"Ana","notes":"","offChannels":["telegram"],"policy":"trusted"}`},
	} {
		f.body = nil
		code, _, errOut := runContacts(t, srv, tc.args...)
		if got, _ := json.Marshal(f.body); code != 0 || string(got) != tc.want {
			t.Fatalf("%v = %d %s, body %s, want %s", tc.args, code, errOut, got, tc.want)
		}
	}

	f.method, f.path = "", ""
	for _, op := range [][]string{{"set", "contact_1"}, {"add", "--name", "x", "--policy", "guest"}} {
		for _, value := range []string{"maybe", ""} {
			if code, _, _ := runContacts(t, srv, append(op, "--answer", value)...); code != 2 || f.method != "" || f.path != "" {
				t.Fatalf("%v --answer %q = %d, request %q %q", op, value, code, f.method, f.path)
			}
		}
	}
}
