package admin

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	appauth "github.com/jahrulnr/nusashell/application/auth"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	repoauth "github.com/jahrulnr/nusashell/infrastructure/repository/auth"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/infrastructure/service/password"
	"github.com/jahrulnr/nusashell/migration"
)

// fakeServer answers like a server that asks no login, records what the
// CLI sent, and replies with reply (or a problem when status is set).
type fakeServer struct {
	mu     sync.Mutex
	method string
	path   string
	query  string
	body   map[string]any
	status int
	reply  string
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/auth/status" {
		w.Write([]byte(`{"required":false}`))
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.method, f.path, f.query, f.body = r.Method, r.URL.Path, r.URL.RawQuery, nil
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &f.body)
	if f.status != 0 {
		w.WriteHeader(f.status)
		w.Write([]byte(`{"title":"Bad Request","detail":"WhatsApp is not connected"}`))
		return
	}
	w.Write([]byte(f.reply))
}

func runChannel(t *testing.T, srv *httptest.Server, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	args = append(args, "--addr", strings.TrimPrefix(srv.URL, "http://"))
	code := Channel(args, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func TestChannelCommands(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	f := &fakeServer{reply: `{"ok":true}`}
	srv := httptest.NewServer(f)
	defer srv.Close()

	code, out, errOut := runChannel(t, srv, "", "whatsapp", "set", "--group-policy", "all",
		"--send-pacing", "0", "--enabled=false", "--retention-days", "30")
	if code != 0 || f.method != "PUT" || f.path != "/api/channels/whatsapp/settings" || !strings.Contains(out, `"ok": true`) {
		t.Fatalf("set: %d %q %q %s %s", code, out, errOut, f.method, f.path)
	}
	want := map[string]any{"enabled": false, "groupPolicy": "all", "retentionDays": float64(30), "sendPacing": float64(0)}
	if got, _ := json.Marshal(f.body); string(got) != string(must(json.Marshal(want))) {
		t.Fatalf("set body = %s", got)
	}
	if code, _, _ = runChannel(t, srv, "123:tok\n", "telegram", "set", "--token-stdin"); code != 0 || f.body["token"] != "123:tok" {
		t.Fatalf("telegram set body = %v", f.body)
	}
	// Who may talk is set on contacts now, not on a channel.
	for _, gone := range []string{"--allow-add", "--owner", "--groups"} {
		if code, _, _ = runChannel(t, srv, "", "whatsapp", "set", gone, "1"); code != 2 {
			t.Fatalf("%s must be an unknown flag", gone)
		}
	}
	if code, _, _ = runChannel(t, srv, "", "whatsapp", "set"); code != 2 {
		t.Fatal("set without flags must be a usage error")
	}
	if code, _, _ = runChannel(t, srv, "", "telegram", "set", "--queue-cap", "3"); code != 2 {
		t.Fatal("a WhatsApp-only flag on Telegram must be a usage error")
	}

	// A file goes as data with a type from its name; flags may follow text.
	dir := t.TempDir()
	pic := filepath.Join(dir, "shot.png")
	os.WriteFile(pic, []byte("\x89PNG\r\n\x1a\nxx"), 0o600)
	if code, _, errOut = runChannel(t, srv, "", "whatsapp", "send", "--to", "6281", "--file", pic, "--caption", "look"); code != 0 {
		t.Fatalf("send file: %s", errOut)
	}
	if f.path != "/api/channels/whatsapp/send" || f.body["type"] != "image" || f.body["mime"] != "image/png" ||
		f.body["name"] != "shot.png" || f.body["caption"] != "look" || f.body["path"] != nil ||
		f.body["data"] != base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nxx")) {
		t.Fatalf("send file body = %v", f.body)
	}
	if code, _, _ = runChannel(t, srv, `{"target":"g@g.us","type":"poll","text":"Q","options":["a","b"]}`, "whatsapp", "send"); code != 0 ||
		f.body["type"] != "poll" {
		t.Fatalf("stdin send body = %v", f.body)
	}
	// Telegram starts a message too: the same route, its own body — no file,
	// and a forum topic when the chat has one.
	if code, _, errOut = runChannel(t, srv, "", "telegram", "send", "--to", "42", "--text", "hi", "--thread", "7"); code != 0 {
		t.Fatalf("telegram send: %s", errOut)
	}
	if f.path != "/api/channels/telegram/send" || f.body["target"] != "42" || f.body["text"] != "hi" ||
		f.body["type"] != "text" || f.body["thread"] != "7" {
		t.Fatalf("telegram send body = %v", f.body)
	}
	if code, _, _ = runChannel(t, srv, "", "telegram", "send", "--to", "42"); code != 2 {
		t.Fatal("telegram send --to without text must be a usage error")
	}
	if code, _, _ = runChannel(t, srv, "", "whatsapp", "send", "--to", "6281"); code != 2 {
		t.Fatal("send --to without content must be a usage error")
	}

	if code, _, _ = runChannel(t, srv, "", "whatsapp", "search", "rapat besok", "-n", "5", "--chat", "1@s.whatsapp.net", "--kind", "image", "--raw"); code != 0 ||
		f.path != "/api/channels/whatsapp/messages" || f.query != "chat=1%40s.whatsapp.net&kind=image&limit=5&q=rapat+besok&raw=1" {
		t.Fatalf("search query = %s %s", f.path, f.query)
	}
	// The server owns kind validation: a bad value still goes out as typed.
	if code, _, _ = runChannel(t, srv, "", "whatsapp", "search", "x", "--kind", "bogus"); code != 0 ||
		f.query != "kind=bogus&limit=50&q=x" {
		t.Fatalf("kind passthrough = %s", f.query)
	}
	if code, _, _ = runChannel(t, srv, "", "whatsapp", "search", "two", "words"); code != 2 {
		t.Fatal("search text must be one argument")
	}
	if code, _, _ = runChannel(t, srv, "", "whatsapp", "user", "62@s.whatsapp.net"); code != 0 || f.query != "id=62%40s.whatsapp.net" {
		t.Fatalf("user query = %s", f.query)
	}

	// The server's detail reaches the owner.
	f.status = 400
	if code, _, errOut = runChannel(t, srv, "", "whatsapp", "groups"); code != 1 || !strings.Contains(errOut, "WhatsApp is not connected") {
		t.Fatalf("problem: %d %q", code, errOut)
	}
}

func TestChannelWhatsAppMediaDownload(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	body := []byte("archived media bytes")
	badHash := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/status" {
			w.Write([]byte(`{"required":false}`))
			return
		}
		if r.URL.Path != "/api/channels/whatsapp/media" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("chat") != "6281@s.whatsapp.net" || r.URL.Query().Get("id") != "M1" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Content-Disposition", `attachment; filename="photo.jpg"`)
		sum := sha256.Sum256(body)
		if badHash {
			w.Header().Set("X-Content-Sha256", fmt.Sprintf("%x", sha256.Sum256([]byte("other"))))
		} else {
			w.Header().Set("X-Content-Sha256", fmt.Sprintf("%x", sum))
		}
		w.Write(body)
	}))
	defer srv.Close()

	dir := t.TempDir()
	outPath := filepath.Join(dir, "photo.jpg")
	code, out, errOut := runChannel(t, srv, "", "whatsapp", "media", "--chat", "6281@s.whatsapp.net", "--id", "M1", "--out", outPath)
	if code != 0 {
		t.Fatalf("media: %d %q", code, errOut)
	}
	var result struct {
		Path      string `json:"path"`
		MediaType string `json:"mediaType"`
		Size      int    `json:"size"`
		SHA256    string `json:"sha256"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	wantSum := fmt.Sprintf("%x", sha256.Sum256(body))
	if result.Path != outPath || result.MediaType != "image/jpeg" || result.Size != len(body) || result.SHA256 != wantSum {
		t.Fatalf("result = %+v", result)
	}
	if got, err := os.ReadFile(outPath); err != nil || string(got) != string(body) {
		t.Fatalf("written = %q err %v", got, err)
	}

	code, _, errOut = runChannel(t, srv, "", "whatsapp", "media", "--chat", "6281@s.whatsapp.net", "--id", "M1", "--out", outPath)
	if code != 1 || !strings.Contains(errOut, "already exists") {
		t.Fatalf("overwrite: %d %q", code, errOut)
	}

	badHash = true
	badPath := filepath.Join(dir, "bad.jpg")
	code, _, errOut = runChannel(t, srv, "", "whatsapp", "media", "--chat", "6281@s.whatsapp.net", "--id", "M1", "--out", badPath)
	if code != 1 || !strings.Contains(errOut, "sha256") {
		t.Fatalf("sha mismatch: %d %q", code, errOut)
	}
	if _, err := os.Stat(badPath); !os.IsNotExist(err) {
		t.Fatalf("mismatched file remains: %v", err)
	}

	badHash = false
	defaultDir := t.TempDir()
	t.Chdir(defaultDir)
	code, out, errOut = runChannel(t, srv, "", "whatsapp", "media", "--chat", "6281@s.whatsapp.net", "--id", "M1")
	if code != 0 {
		t.Fatalf("default output: %d %q", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("default output JSON %q: %v", out, err)
	}
	if result.Path != filepath.Join(defaultDir, "photo.jpg") {
		t.Fatalf("default path = %q", result.Path)
	}
	if got, err := os.ReadFile(filepath.Join(defaultDir, "photo.jpg")); err != nil || string(got) != string(body) {
		t.Fatalf("default written = %q err %v", got, err)
	}
}

func TestChannelWhatsAppGroupAndPicture(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	body := []byte("avatar bytes")
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/status" {
			w.Write([]byte(`{"required":false}`))
			return
		}
		if r.URL.Path == "/api/channels/whatsapp/group" {
			w.Write([]byte(`{"jid":"120363@g.us","name":"Family","topic":"dinner","participants":4,"owner":"6281@s.whatsapp.net"}`))
			return
		}
		if r.URL.Path != "/api/channels/whatsapp/picture" {
			http.NotFound(w, r)
			return
		}
		gotQuery = r.URL.RawQuery
		user := strings.SplitN(r.URL.Query().Get("chat"), "@", 2)[0]
		name := "avatar-" + user + ".png"
		if r.URL.Query().Get("full") == "1" {
			name = "avatar-" + user + "-full.png"
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		w.Header().Set("X-Content-Sha256", fmt.Sprintf("%x", sha256.Sum256(body)))
		w.Write(body)
	}))
	defer srv.Close()

	code, out, errOut := runChannel(t, srv, "", "whatsapp", "group", "120363@g.us")
	if code != 0 || !strings.Contains(out, `"name": "Family"`) {
		t.Fatalf("group: %d %q %q", code, out, errOut)
	}

	dir := t.TempDir()
	outPath := filepath.Join(dir, "me.png")
	code, out, errOut = runChannel(t, srv, "", "whatsapp", "picture", "--chat", "6281@s.whatsapp.net", "--out", outPath)
	if code != 0 {
		t.Fatalf("picture: %d %q", code, errOut)
	}
	if gotQuery != "chat=6281%40s.whatsapp.net" {
		t.Fatalf("picture query = %s", gotQuery)
	}
	var result struct {
		Path      string `json:"path"`
		MediaType string `json:"mediaType"`
		Size      int    `json:"size"`
		SHA256    string `json:"sha256"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	if result.Path != outPath || result.MediaType != "image/png" || result.Size != len(body) ||
		result.SHA256 != fmt.Sprintf("%x", sha256.Sum256(body)) {
		t.Fatalf("result = %+v", result)
	}
	if got, err := os.ReadFile(outPath); err != nil || string(got) != string(body) {
		t.Fatalf("written = %q err %v", got, err)
	}

	// --full maps to full=1; without --out the response filename lands in
	// the working directory and an existing file is never overwritten.
	cwd := t.TempDir()
	t.Chdir(cwd)
	if code, _, errOut = runChannel(t, srv, "", "whatsapp", "picture", "--chat", "g@g.us", "--full"); code != 0 {
		t.Fatalf("picture full: %d %q", code, errOut)
	}
	if gotQuery != "chat=g%40g.us&full=1" {
		t.Fatalf("full query = %s", gotQuery)
	}
	if code, out, errOut = runChannel(t, srv, "", "whatsapp", "picture", "--chat", "6281@s.whatsapp.net"); code != 0 {
		t.Fatalf("picture cwd: %d %q", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil || result.Path != filepath.Join(cwd, "avatar-6281.png") {
		t.Fatalf("cwd result = %+v err %v", result, err)
	}
	if code, _, errOut = runChannel(t, srv, "", "whatsapp", "picture", "--chat", "6281@s.whatsapp.net"); code != 1 || !strings.Contains(errOut, "already exists") {
		t.Fatalf("overwrite: %d %q", code, errOut)
	}
}

func TestChannelGroupPictureUsage(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	for _, args := range [][]string{
		{"telegram", "group", "120363@g.us"},
		{"telegram", "picture", "--chat", "1"},
		{"whatsapp", "picture"},                     // no --chat
		{"whatsapp", "picture", "--chat", "1", "x"}, // stray positional
		{"whatsapp", "group"},                       // no JID
		{"whatsapp", "group", "a", "b"},             // two JIDs
	} {
		var out, errb bytes.Buffer
		if code := Channel(args, strings.NewReader(""), &out, &errb); code != 2 {
			t.Fatalf("%v: %d %q", args, code, errb.String())
		}
	}
}

func TestChannelWhatsAppMediaUsage(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	var out, errb bytes.Buffer
	for _, args := range [][]string{
		{"telegram", "media", "--chat", "1", "--id", "M"},
		{"whatsapp", "media", "--chat", "1"},
	} {
		out.Reset()
		errb.Reset()
		if code := Channel(args, strings.NewReader(""), &out, &errb); code != 2 {
			t.Fatalf("%v: %d %q", args, code, errb.String())
		}
	}
}

func TestChannelWithoutServer(t *testing.T) {
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	var out, errb bytes.Buffer
	if code := Channel([]string{"list", "--addr", "127.0.0.1:1"}, strings.NewReader(""), &out, &errb); code != 1 ||
		!strings.Contains(errb.String(), "start it with `nusashell serve`") {
		t.Fatalf("%d %q", code, errb.String())
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// When the server asks for a login, the command opens a short session in
// the application database, sends its cookie and CSRF token, and ends it.
func TestChannelOpensAndEndsItsSession(t *testing.T) {
	dir := storageTempDir(t)
	cfgPath := filepath.Join(dir, "config.json")
	os.WriteFile(cfgPath, []byte(`{"storage":{"dir":"`+filepath.ToSlash(filepath.Join(dir, "data"))+`"}}`), 0o600)
	t.Setenv("CONFIG_PATH", cfgPath)
	var cookie, csrf, origin string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/status" {
			w.Write([]byte(`{"required":true}`))
			return
		}
		if c, err := r.Cookie("nusashell_session"); err == nil {
			cookie = c.Value
		}
		csrf, origin = r.Header.Get("X-CSRF-Token"), r.Header.Get("Origin")
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	if code, _, errOut := runChannel(t, srv, "", "whatsapp", "set", "--enabled"); code != 0 {
		t.Fatal(errOut)
	}
	if cookie == "" || csrf == "" || origin != srv.URL {
		t.Fatalf("cookie %q csrf %q origin %q", cookie, csrf, origin)
	}
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(dir, "data", "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	auth, _ := appauth.New(repoauth.New(db), password.Bcrypt{}, enum.AuthModeOn, false)
	if _, err := auth.Authenticate(ctx, cookie); err == nil {
		t.Fatal("the command's session outlived it")
	}
}
