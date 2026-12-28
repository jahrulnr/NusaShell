package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repobrowserprofile "github.com/jahrulnr/nusashell/infrastructure/repository/browserprofile"
)

// integrationExec returns the Chrome these tests drive, skipping when none is
// installed.
func integrationExec(t *testing.T) string {
	t.Helper()
	p, _, err := resolveExec("", "browser.exec", "")
	if err != nil {
		t.Skip("no Chrome or Chromium on this host")
	}
	return p
}

// echoServer answers /echo with the request headers it cares about, /cookie
// with a persistent cookie, and every other path with a page.
func echoServer(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"xNusa":  r.Header.Get("X-Nusa"),
			"xMulti": r.Header.Get("X-Multi"),
			"xAgent": r.Header.Get("X-Agent"),
			"cookie": r.Header.Get("Cookie"),
		})
	})
	mux.HandleFunc("/cookie", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "abc", Path: "/", MaxAge: 3600})
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<title>Echo</title>"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func headerOp(kind, name, value string, response bool) valueobject.BrowserHeaderOp {
	return valueobject.BrowserHeaderOp{Op: kind, Name: name, Value: value, Response: response}
}

// TestProfileIdentityAndHeaderRules drives a real Chrome through a profile
// that sets a locale, a time zone, and header rules on both stages, then
// checks what the server and the page saw.
func TestProfileIdentityAndHeaderRules(t *testing.T) {
	exec := integrationExec(t)
	srv := echoServer(t)
	repo := repobrowserprofile.New(t.TempDir())
	if err := repo.Put("work", valueobject.BrowserProfileSettings{
		Exec: exec, Locale: "id-ID", Timezone: "Asia/Jakarta",
		Headers: []valueobject.BrowserHeaderRule{
			{BrowserHeaderOp: headerOp("set", "X-Nusa", "one", false)},
			{BrowserHeaderOp: headerOp("add", "X-Multi", "b", false), Pattern: srv.URL + "/**"},
			{BrowserHeaderOp: headerOp("set", "Access-Control-Allow-Origin", "*", true)},
			{BrowserHeaderOp: headerOp("set", "X-Resp", "yes", true)},
		},
	}); err != nil {
		t.Fatal(err)
	}
	m := New(Options{ProfileDir: t.TempDir(), Settings: repo})
	defer m.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	s, err := m.SwitchProfile(ctx, "c1", "work")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srv.URL + "/", Wait: true}); err != nil {
		t.Fatal(err)
	}
	raw, err := s.Eval(ctx, `(async () => {
		const r = await fetch('/echo', {headers: {'X-Multi': 'a'}});
		return {server: await r.json(), resp: r.headers.get('X-Resp')};
	})()`)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Server map[string]string `json:"server"`
		Resp   string            `json:"resp"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	if got.Server["xNusa"] != "one" {
		t.Errorf("server saw X-Nusa = %q, want one", got.Server["xNusa"])
	}
	if got.Server["xMulti"] != "a, b" {
		t.Errorf("server saw X-Multi = %q, want \"a, b\"", got.Server["xMulti"])
	}
	if got.Resp != "yes" {
		t.Errorf("page saw X-Resp = %q, want yes (response rule)", got.Resp)
	}

	raw, err = s.Eval(ctx, `({ua: navigator.userAgent, lang: navigator.language, tz: Intl.DateTimeFormat().resolvedOptions().timeZone})`)
	if err != nil {
		t.Fatal(err)
	}
	var id struct{ UA, Lang, TZ string }
	if err := json.Unmarshal(raw, &id); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	if strings.Contains(id.UA, "HeadlessChrome") || id.UA == "" {
		t.Errorf("navigator.userAgent = %q, want the browser's UA without HeadlessChrome", id.UA)
	}
	if id.Lang != "id-ID" || id.TZ != "Asia/Jakarta" {
		t.Errorf("language %q, time zone %q; want id-ID and Asia/Jakarta", id.Lang, id.TZ)
	}

	// A mobile device names its own user agent; switching back restores the
	// profile's identity, not the browser's raw one.
	if err := s.UpdateDevice(ctx, func(d dservice.BrowserDevice) (dservice.BrowserDevice, error) {
		d.UserAgent, d.Mobile = "NusaTest-Mobile/1.0", true
		return d, nil
	}); err != nil {
		t.Fatal(err)
	}
	if raw, _ := s.Eval(ctx, "navigator.userAgent"); string(raw) != `"NusaTest-Mobile/1.0"` {
		t.Errorf("mobile UA = %s", raw)
	}
	if err := s.UpdateDevice(ctx, func(d dservice.BrowserDevice) (dservice.BrowserDevice, error) {
		d.UserAgent, d.Mobile = "", false
		return d, nil
	}); err != nil {
		t.Fatal(err)
	}
	if raw, _ := s.Eval(ctx, "navigator.userAgent"); string(raw) != `"`+id.UA+`"` {
		t.Errorf("desktop UA after switching back = %s, want %q", raw, id.UA)
	}

	// A route's header ops reach the server.
	if _, err := s.AddRoute(dservice.BrowserRouteRule{Pattern: srv.URL + "/echo", Action: "continue",
		HeaderOps: []valueobject.BrowserHeaderOp{headerOp("set", "X-Agent", "1", false)}}); err != nil {
		t.Fatal(err)
	}
	raw, err = s.Eval(ctx, `fetch('/echo').then(r => r.json())`)
	if err != nil {
		t.Fatal(err)
	}
	var routed map[string]string
	if err := json.Unmarshal(raw, &routed); err != nil {
		t.Fatal(err)
	}
	if routed["xAgent"] != "1" {
		t.Errorf("server saw X-Agent = %q, want 1 from the route", routed["xAgent"])
	}
}

// seedProfile makes a profile holding one persistent cookie: a navigation to
// /cookie, then a graceful restart so Chrome writes its cookie database.
func seedProfile(t *testing.T, m *Manager, srvURL, name string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	s, err := m.SwitchProfile(ctx, "seed-"+name, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srvURL + "/cookie", Wait: true}); err != nil {
		t.Fatal(err)
	}
	m.RestartProfile(name)
}

// TestImportCarriesCookies copies a Chrome profile and sets a Firefox
// profile's cookies into a second manager's profile root, then checks the
// server receives the cookies from both.
func TestImportCarriesCookies(t *testing.T) {
	exec := integrationExec(t)
	srv := echoServer(t)
	srcRoot, dstRoot := t.TempDir(), t.TempDir()
	src := New(Options{ProfileDir: srcRoot, Settings: repobrowserprofile.New(srcRoot)})
	seedProfile(t, src, srv.URL, "seed")
	src.Shutdown()

	dstRepo := repobrowserprofile.New(dstRoot)
	dst := New(Options{ProfileDir: dstRoot, Settings: dstRepo})
	defer dst.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	defer cancel()

	res, err := dst.Import(ctx, dservice.BrowserImportRequest{Name: "copy", Kind: "chromium",
		UserDataDir: filepath.Join(srcRoot, "seed"), Profile: "Default", Exec: exec})
	if err != nil {
		t.Fatal(err)
	}
	if res.CopiedBytes == 0 || res.Profile.Name != "copy" || res.Profile.Settings.Source == nil || res.Profile.Settings.Source.Kind != "chromium" {
		t.Fatalf("chromium import result = %+v", res)
	}
	assertCookie(t, ctx, dst, "copy", srv.URL, "sid=abc")

	ff := t.TempDir()
	writeMozCookies(t, ff, valueobject.BrowserCookie{Name: "ffsid", Value: "xyz", Host: "127.0.0.1", Path: "/",
		Expiry: time.Now().Add(time.Hour).Unix()})
	res, err = dst.Import(ctx, dservice.BrowserImportRequest{Name: "ff", Kind: "firefox", UserDataDir: ff})
	if err != nil {
		t.Fatal(err)
	}
	if res.Cookies != 1 || res.Skipped != 0 || len(res.Warnings) == 0 {
		t.Fatalf("firefox import result = %+v", res)
	}
	assertCookie(t, ctx, dst, "ff", srv.URL, "ffsid=xyz")

	// The imported profiles are listed with their import records, and the
	// import never reads back its own root.
	listed := map[string]bool{}
	for _, p := range dst.Profiles() {
		listed[p.Name] = p.Settings.Source != nil
	}
	if !listed["copy"] || !listed["ff"] {
		t.Fatalf("profiles = %v, want copy and ff with sources", listed)
	}
	for _, src := range dst.ImportSources() {
		if strings.HasPrefix(src.UserDataDir, dstRoot) {
			t.Fatalf("import sources include the profile root: %+v", src)
		}
	}
	if _, err := dst.Import(ctx, dservice.BrowserImportRequest{Name: "copy", Kind: "firefox", UserDataDir: ff}); err == nil {
		t.Fatal("importing over an existing profile without replace must fail")
	}
}

// assertCookie opens the profile in a tab and checks the server saw want.
func assertCookie(t *testing.T, ctx context.Context, m *Manager, profile, srvURL, want string) {
	t.Helper()
	s, err := m.SwitchProfile(ctx, "tab-"+profile, profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Navigate(ctx, dservice.BrowserLoad{URL: srvURL + "/", Wait: true}); err != nil {
		t.Fatal(err)
	}
	raw, err := s.Eval(ctx, `fetch('/echo').then(r => r.json())`)
	if err != nil {
		t.Fatal(err)
	}
	var echoed map[string]string
	if err := json.Unmarshal(raw, &echoed); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(echoed["cookie"], want) {
		t.Fatalf("profile %s: server saw Cookie %q, want %q", profile, echoed["cookie"], want)
	}
}

// A hand-edited settings file that no longer validates is refused at open,
// before any browser starts.
func TestOpenRefusesInvalidStoredSettings(t *testing.T) {
	repo := repobrowserprofile.New(t.TempDir())
	if err := repo.Put("bad", valueobject.BrowserProfileSettings{Args: []string{"--remote-debugging-port=9222"}}); err != nil {
		t.Fatal(err)
	}
	m := New(Options{ProfileDir: t.TempDir(), Settings: repo})
	defer m.Shutdown()
	_, err := m.SwitchProfile(context.Background(), "c1", "bad")
	if err == nil || !strings.Contains(err.Error(), "owned by NusaShell") {
		t.Fatalf("open with a reserved switch: err = %v", err)
	}
}

// A profile that shows a window needs a display on Linux; without one the
// open fails at once rather than hanging in the launch.
func TestWindowProfileNeedsADisplay(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the display check is Linux-only")
	}
	exec := integrationExec(t)
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	repo := repobrowserprofile.New(t.TempDir())
	if err := repo.Put("win", valueobject.BrowserProfileSettings{Exec: exec, Window: true}); err != nil {
		t.Fatal(err)
	}
	m := New(Options{ProfileDir: t.TempDir(), Settings: repo})
	defer m.Shutdown()
	_, err := m.SwitchProfile(context.Background(), "c1", "win")
	if err == nil || !strings.Contains(err.Error(), "no display") {
		t.Fatalf("window profile without a display: err = %v", err)
	}
}
