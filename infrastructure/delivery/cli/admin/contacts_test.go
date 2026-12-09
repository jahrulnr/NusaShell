package admin

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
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
