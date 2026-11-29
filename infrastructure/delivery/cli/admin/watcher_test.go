package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func runWatcher(t *testing.T, srv *httptest.Server, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	args = append(args, "--addr", strings.TrimPrefix(srv.URL, "http://"))
	code := Watcher(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestWatcherCommands(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{"name":"site","check":"url","target":"https://x","every":"5m0s","fireOn":"fail","wake":"now","status":"new"}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runWatcher(t, srv, "add", "--name", "site", "--url", "https://x", "--wake", "now", "--note", "restart nginx once")
	if code != 0 || f.method != "POST" || f.path != "/api/boss/watchers" {
		t.Fatalf("add: %d %q %s %s", code, errOut, f.method, f.path)
	}
	want := `{"check":"url","name":"site","note":"restart nginx once","target":"https://x","wake":"now"}`
	if got, _ := json.Marshal(f.body); string(got) != want {
		t.Fatalf("add body = %s, want %s", got, want)
	}
	if !strings.Contains(out, "added watcher site") {
		t.Fatalf("add printed %q", out)
	}

	// An edit sends only what changed.
	if code, _, errOut := runWatcher(t, srv, "set", "site", "--every", "1h", "--fire-on", "match", "--pattern", "HTTP 5"); code != 0 {
		t.Fatalf("set: %d %q", code, errOut)
	}
	if got, _ := json.Marshal(f.body); f.method != "PATCH" || f.path != "/api/boss/watchers/site" || string(got) != `{"every":"1h","fireOn":"match","pattern":"HTTP 5"}` {
		t.Fatalf("set: %s %s %s", f.method, f.path, got)
	}

	if code, _, _ := runWatcher(t, srv, "disable", "site"); code != 0 || f.method != "PATCH" || f.body["enabled"] != false {
		t.Fatalf("disable: %d %s %v", code, f.method, f.body)
	}
	if code, _, _ := runWatcher(t, srv, "run", "site"); code != 0 || f.method != "POST" || f.path != "/api/boss/watchers/site/run" {
		t.Fatalf("run: %d %s %s", code, f.method, f.path)
	}
	if code, out, _ := runWatcher(t, srv, "remove", "site"); code != 0 || f.method != "DELETE" || !strings.Contains(out, "removed watcher site") {
		t.Fatalf("remove: %d %s %q", code, f.method, out)
	}
}

func TestWatcherTCPFlag(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{"name":"database","check":"tcp","target":"127.0.0.1:5432","every":"5m0s","fireOn":"fail","wake":"heartbeat","status":"new"}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, _, errOut := runWatcher(t, srv, "add", "--name", "database", "--tcp", "127.0.0.1:5432")
	if code != 0 || f.method != http.MethodPost {
		t.Fatalf("add TCP: %d %q %s %s", code, errOut, f.method, f.path)
	}
	if got, _ := json.Marshal(f.body); string(got) != `{"check":"tcp","name":"database","target":"127.0.0.1:5432"}` {
		t.Fatalf("add TCP body = %s", got)
	}
	if code, _, errOut := runWatcher(t, srv, "set", "database", "--tcp", "[::1]:5432"); code != 0 || f.method != http.MethodPatch {
		t.Fatalf("set TCP: %d %q %s %s", code, errOut, f.method, f.path)
	}
	if got, _ := json.Marshal(f.body); string(got) != `{"check":"tcp","target":"[::1]:5432"}` {
		t.Fatalf("set TCP body = %s", got)
	}
}

func TestWatcherUsageMistakesFailBeforeDialing(t *testing.T) {
	for _, args := range [][]string{
		{"add", "--name", "x"},
		{"add", "--name", "x", "--command", "true"},
		{"add", "--name", "x", "--command", "true", "--url", "https://x"},
		{"add", "--name", "x", "--tcp", "127.0.0.1:80", "--url", "https://x"},
		{"add", "--name", "x", "--tcp", ""},
		{"set", "x", "--tcp", "127.0.0.1:80", "--url", "https://x"},
		{"set", "x"},
		{"run"},
		{"frobnicate"},
	} {
		var out, errb bytes.Buffer
		if code := Watcher(append(args, "--addr", "127.0.0.1:1"), &out, &errb); code != 2 {
			t.Fatalf("%v: code %d, want 2 (%s)", args, code, errb.String())
		}
	}
}
