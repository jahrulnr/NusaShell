package admin

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// runPluginAccount drives `plugin account …` against the fake server; the
// account commands take --addr themselves, so it is appended like the
// other server-backed commands.
func runPluginAccount(t *testing.T, srv *httptest.Server, stdin *bytes.Buffer, args ...string) (int, string, string) {
	t.Helper()
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	var out, errb bytes.Buffer
	full := append([]string{"account"}, args...)
	full = append(full, "--addr", strings.TrimPrefix(srv.URL, "http://"))
	code := Plugin(full, stdin, &out, &errb)
	return code, out.String(), errb.String()
}

const accountCallsBase = "/api/plugins/email@nusashell-recommended/accounts"

func TestPluginAccountListPrintsRowsAndPaging(t *testing.T) {
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		return 200, `{"data":[
			{"id":"work","state":"ready","runtimeName":"email_work","config":[{"key":"address","value":"me@gmail.com"}]},
			{"id":"personal","state":"needs_password","config":[{"key":"address","value":"me@outlook.com"}]}],
			"nextOffset":25}`
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, _ := runPluginAccount(t, srv, &bytes.Buffer{}, "list", "--query", "me", "--limit", "10", "--offset", "5")
	if code != 0 {
		t.Fatalf("list = %d", code)
	}
	if !strings.Contains(out, "work\tready\tme@gmail.com") || !strings.Contains(out, "personal\tneeds_password\tme@outlook.com") {
		t.Fatalf("list output = %q", out)
	}
	if !strings.Contains(out, "more accounts at --offset 25") {
		t.Fatalf("paging hint missing: %q", out)
	}
	calls := f.recorded()
	if len(calls) != 1 || calls[0] != "GET "+accountCallsBase {
		t.Fatalf("calls = %v", calls)
	}
	if q := f.recordedQueries()[0]; q != "limit=10&offset=5&q=me" {
		t.Fatalf("query = %q", q)
	}
}

func TestPluginAccountListEmptyAndJSON(t *testing.T) {
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		return 200, `{"data":[]}`
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, _ := runPluginAccount(t, srv, &bytes.Buffer{}, "list")
	if code != 0 || !strings.Contains(out, "no accounts") {
		t.Fatalf("empty list = %d %q", code, out)
	}

	f2 := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		return 200, `{"data":[{"id":"work","state":"ready","config":[]}]}`
	}}
	srv2 := httptest.NewServer(f2)
	defer srv2.Close()
	code, out, _ = runPluginAccount(t, srv2, &bytes.Buffer{}, "list", "--json")
	if code != 0 || !strings.Contains(out, `"id":"work"`) {
		t.Fatalf("json list = %d %q", code, out)
	}
}

func TestPluginAccountAddReadsPasswordOnlyWithFlag(t *testing.T) {
	var body map[string]any
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		return 201, `{"id":"work","state":"ready","config":[{"key":"address","value":"me@gmail.com"}]}`
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	// Without --password-stdin the piped stdin is never touched and the
	// body carries no password.
	stdin := bytes.NewBufferString("hunter2\n")
	code, out, _ := runPluginAccount(t, srv, stdin, "add", "work", "address=me@gmail.com", "imap_server=imap.gmail.com")
	if code != 0 {
		t.Fatalf("add = %d", code)
	}
	if stdin.Len() != len("hunter2\n") {
		t.Fatalf("stdin consumed without --password-stdin: %d bytes left", stdin.Len())
	}
	if !strings.Contains(out, "work") || !strings.Contains(out, "ready") {
		t.Fatalf("add output = %q", out)
	}
	body = f.bodyFor("POST " + accountCallsBase)
	if body == nil {
		t.Fatalf("calls = %v", f.recorded())
	}
	if _, ok := body["password"]; ok {
		t.Fatalf("password sent without --password-stdin: %v", body)
	}
	set, _ := body["set"].(map[string]any)
	if set["address"] != "me@gmail.com" || body["id"] != "work" {
		t.Fatalf("body = %v", body)
	}
}

func TestPluginAccountAddPasswordStdinStripsCRLF(t *testing.T) {
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		return 201, `{"id":"work","state":"ready","config":[{"key":"address","value":"me@gmail.com"}]}`
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	stdin := bytes.NewBufferString("s3cret\r\n")
	code, out, errb := runPluginAccount(t, srv, stdin,
		"add", "work", "address=me@gmail.com", "imap_server=imap.gmail.com", "--password-stdin")
	if code != 0 {
		t.Fatalf("add = %d %s", code, errb)
	}
	body := f.bodyFor("POST " + accountCallsBase)
	if body == nil || body["password"] != "s3cret" {
		t.Fatalf("password body = %v", body)
	}
	if strings.Contains(out+errb, "s3cret") {
		t.Fatalf("password echoed: out=%q err=%q", out, errb)
	}
}

func TestPluginAccountRejectsPasswordArgumentAndBadUsage(t *testing.T) {
	f := &fakeAgentServer{}
	srv := httptest.NewServer(f)
	defer srv.Close()

	for name, args := range map[string][]string{
		"password key":   {"add", "work", "password=x", "address=me@gmail.com"},
		"not keyvalue":   {"add", "work", "address"},
		"remove no yes":  {"remove", "work"},
		"password on ls": {"list", "--password-stdin"},
		"edit no args":   {"edit"},
		"negative limit": {"list", "--limit", "-1"},
	} {
		code, _, _ := runPluginAccount(t, srv, bytes.NewBufferString("pw\n"), args...)
		if code != 2 {
			t.Fatalf("%s = %d, want 2", name, code)
		}
	}
	if calls := f.recorded(); len(calls) != 0 {
		t.Fatalf("usage errors hit the server: %v", calls)
	}
}

func TestPluginAccountEditAndRemoveRoutes(t *testing.T) {
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		switch {
		case method == "PATCH":
			return 200, `{"id":"work","state":"ready","config":[{"key":"address","value":"me@gmail.com"}]}`
		case method == "DELETE":
			return 204, ""
		}
		return 200, `{}`
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, _ := runPluginAccount(t, srv, &bytes.Buffer{}, "edit", "work", "username=me", "--json")
	if code != 0 {
		t.Fatalf("edit = %d", code)
	}
	if !strings.Contains(out, `"id":"work"`) {
		t.Fatalf("edit json = %q", out)
	}
	body := f.bodyFor("PATCH " + accountCallsBase + "/work")
	set, _ := body["set"].(map[string]any)
	if set["username"] != "me" {
		t.Fatalf("edit body = %v", body)
	}
	if _, ok := body["id"]; ok {
		t.Fatalf("edit sent an id: %v", body)
	}

	code, out, _ = runPluginAccount(t, srv, &bytes.Buffer{}, "remove", "work", "--yes")
	if code != 0 || !strings.Contains(out, "removed work") {
		t.Fatalf("remove = %d %q", code, out)
	}
	want := []string{"PATCH " + accountCallsBase + "/work", "DELETE " + accountCallsBase + "/work"}
	if got := f.recorded(); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("calls = %v", got)
	}
}

func TestPluginAccountHelpPrintsToStdout(t *testing.T) {
	for _, args := range [][]string{
		{"account", "--help"},
		{"account", "-h"},
		{"account", "help"},
		{"account", "list", "--help"},
		{"account", "add", "--help"},
	} {
		var out, errb bytes.Buffer
		code := Plugin(args, &bytes.Buffer{}, &out, &errb)
		if code != 0 {
			t.Fatalf("%v = %d", args, code)
		}
		if !strings.Contains(out.String(), "plugin account") || errb.Len() != 0 {
			t.Fatalf("%v: out=%q err=%q", args, out.String(), errb.String())
		}
	}
}

func TestPluginAccountBadAliasFailsBeforePasswordAndDial(t *testing.T) {
	f := &fakeAgentServer{}
	srv := httptest.NewServer(f)
	defer srv.Close()

	// The alias is rejected before --password-stdin reads and before any
	// request — stdin stays untouched and the server sees nothing.
	stdin := bytes.NewBufferString("pw\n")
	code, _, errb := runPluginAccount(t, srv, stdin, "add", "Bad Alias", "address=me@gmail.com", "--password-stdin")
	if code != 2 {
		t.Fatalf("bad alias add = %d", code)
	}
	if stdin.Len() != len("pw\n") {
		t.Fatalf("stdin consumed for a rejected alias: %d left", stdin.Len())
	}
	if calls := f.recorded(); len(calls) != 0 {
		t.Fatalf("bad alias hit the server: %v", calls)
	}
	if !strings.Contains(errb, "account id") {
		t.Fatalf("stderr = %q", errb)
	}
	code, _, _ = runPluginAccount(t, srv, &bytes.Buffer{}, "remove", "UPPER", "--yes")
	if code != 2 {
		t.Fatalf("bad alias remove = %d", code)
	}
}

func TestPluginAccountServerErrorIsExit1(t *testing.T) {
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		return 422, `{"detail":"the settings could not be checked"}`
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	stdin := bytes.NewBufferString("pw\n")
	code, _, errb := runPluginAccount(t, srv, stdin,
		"add", "work", "address=me@gmail.com", "imap_server=imap.gmail.com", "--password-stdin")
	if code != 1 {
		t.Fatalf("server error = %d", code)
	}
	if !strings.Contains(errb, "could not be checked") {
		t.Fatalf("stderr = %q", errb)
	}
}

func TestPluginAccountBodyJSONShape(t *testing.T) {
	// The wire body is exactly {id?, set, password?} — password travels on
	// its own field, never inside set.
	f := &fakeAgentServer{respond: func(method, path string, call int) (int, string) {
		return 201, `{"id":"work","state":"needs_password","config":[]}`
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()

	stdin := bytes.NewBufferString("pw\r\n")
	code, _, _ := runPluginAccount(t, srv, stdin,
		"add", "work", "address=me@gmail.com", "imap_server=imap.gmail.com", "allow_write=true", "--password-stdin")
	if code != 0 {
		t.Fatalf("add = %d", code)
	}
	raw, _ := json.Marshal(f.bodyFor("POST " + accountCallsBase))
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["id"] != "work" || decoded["password"] != "pw" {
		t.Fatalf("body = %s", raw)
	}
	set := decoded["set"].(map[string]any)
	if set["allow_write"] != "true" || set["address"] != "me@gmail.com" {
		t.Fatalf("set = %v", set)
	}
	if _, ok := set["password"]; ok {
		t.Fatalf("password leaked into set: %s", raw)
	}
}
