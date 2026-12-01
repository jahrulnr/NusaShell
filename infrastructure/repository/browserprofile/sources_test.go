package repobrowserprofile

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	_ "modernc.org/sqlite"
)

func writeFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCopyChromiumProfile(t *testing.T) {
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "Local State"), `{"os_crypt":{"encrypted_key":"k"},"profile":{"last_used":"Profile 1","last_active_profiles":["Profile 1"],
		"info_cache":{"Default":{"name":"Personal"},"Profile 1":{"name":"Work","user_name":"a@b.c"}},"profiles_order":["Default","Profile 1"]}}`)
	writeFile(t, filepath.Join(src, "Profile 1", "Cookies"), "cookie-db")
	writeFile(t, filepath.Join(src, "Profile 1", "Preferences"), `{"x":1}`)
	writeFile(t, filepath.Join(src, "Profile 1", "Cache", "data_0"), "cache")
	writeFile(t, filepath.Join(src, "Profile 1", "Sessions", "Session_1"), "tabs")
	writeFile(t, filepath.Join(src, "Profile 1", "Service Worker", "CacheStorage", "x"), "sw")
	writeFile(t, filepath.Join(src, "Profile 1", "Service Worker", "Database", "y"), "keep")
	writeFile(t, filepath.Join(src, "Profile 1", "SingletonLock"), "lock")

	root := t.TempDir()
	r := New(root)
	copied, err := r.CloneChromium(context.Background(), src, "Profile 1", "copy")
	if err != nil {
		t.Fatal(err)
	}
	dst := r.folder("copy")
	for _, kept := range []string{"Default/Cookies", "Default/Preferences", "Default/Service Worker/Database/y"} {
		if _, err := os.Stat(filepath.Join(dst, kept)); err != nil {
			t.Errorf("%s not copied: %v", kept, err)
		}
	}
	for _, left := range []string{"Default/Cache", "Default/Sessions", "Default/Service Worker/CacheStorage", "Default/SingletonLock"} {
		if _, err := os.Stat(filepath.Join(dst, left)); err == nil {
			t.Errorf("%s was copied; it must be skipped", left)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dst, "Local State"))
	if err != nil {
		t.Fatal(err)
	}
	var ls struct {
		OSCrypt struct {
			Key string `json:"encrypted_key"`
		} `json:"os_crypt"`
		Profile struct {
			LastUsed   string   `json:"last_used"`
			LastActive []string `json:"last_active_profiles"`
			InfoCache  map[string]struct {
				Name string `json:"name"`
			} `json:"info_cache"`
		} `json:"profile"`
	}
	if err := json.Unmarshal(raw, &ls); err != nil {
		t.Fatal(err)
	}
	if ls.Profile.LastUsed != "Default" || len(ls.Profile.LastActive) != 1 || ls.Profile.LastActive[0] != "Default" {
		t.Fatalf("last used/active = %q %v", ls.Profile.LastUsed, ls.Profile.LastActive)
	}
	if len(ls.Profile.InfoCache) != 1 || ls.Profile.InfoCache["Default"].Name != "Work" {
		t.Fatalf("info_cache = %+v, want only Default carrying the source entry", ls.Profile.InfoCache)
	}
	if ls.OSCrypt.Key != "k" {
		t.Fatal("os_crypt was not kept")
	}
	if copied <= int64(len("cookie-db")) {
		t.Fatalf("copied bytes = %d", copied)
	}
}

// A copy that fails clears what it wrote and keeps the settings file.
func TestCloneFailureClearsButKeepsSettings(t *testing.T) {
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "Local State"), `{"profile":{}}`)
	writeFile(t, filepath.Join(src, "Default", "Cookies"), "x")
	root := t.TempDir()
	r := New(root)
	if err := r.Put("copy", valueobject.BrowserProfileSettings{Locale: "id-ID"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.CloneChromium(ctx, src, "Default", "copy"); err == nil {
		t.Fatal("a cancelled copy must fail")
	}
	if _, err := os.Stat(filepath.Join(r.folder("copy"), "Default")); err == nil {
		t.Fatal("the failed copy left its Default folder behind")
	}
	if s, ok, _ := r.Get("copy"); !ok || s.Locale != "id-ID" {
		t.Fatalf("settings after failed copy = %+v ok=%v", s, ok)
	}
}

func TestParseProfilesINI(t *testing.T) {
	ini := `[Install4F96D1932A9F858E]
Default=Profiles/abc.default-release

[Profile1]
Name=work
IsRelative=1
Path=Profiles/xyz.work

[Profile0]
Name=default-release
IsRelative=1
Path=Profiles/abc.default-release

[General]
StartWithLastProfile=1
`
	got := parseProfilesINI(ini)
	if len(got) != 2 || got[0].name != "work" || !got[0].relative || got[0].path != "Profiles/xyz.work" || got[1].name != "default-release" {
		t.Fatalf("profiles = %+v", got)
	}
}

func TestInRootRefusesOwnFolders(t *testing.T) {
	root := t.TempDir()
	r := New(root)
	for p, want := range map[string]bool{
		root:                               true,
		filepath.Join(root, "work"):        true,
		filepath.Dir(root):                 false,
		filepath.Join(root, "..", "other"): false,
		t.TempDir():                        false,
	} {
		if got := r.inRoot(p); got != want {
			t.Errorf("inRoot(%s) = %v, want %v", p, got, want)
		}
	}
}

func TestCheckSourceReasons(t *testing.T) {
	root := t.TempDir()
	r := New(root)
	ff := t.TempDir()
	writeFile(t, filepath.Join(ff, "cookies.sqlite"), "")
	chromium := t.TempDir()
	writeFile(t, filepath.Join(chromium, "Local State"), "{}")
	writeFile(t, filepath.Join(chromium, "Default", "Cookies"), "")
	cases := []struct {
		name, kind, dir, profile, want string
	}{
		{"firefox ok", "firefox", ff, "", ""},
		{"firefox without cookies", "firefox", t.TempDir(), "", "cookies.sqlite"},
		{"chromium ok", "chromium", chromium, "", ""},
		{"chromium without Local State", "chromium", t.TempDir(), "", "Local State"},
		{"chromium missing profile", "chromium", chromium, "Profile 9", "Profile 9"},
		{"chromium traversal", "chromium", chromium, "../x", "folder name"},
		{"unknown kind", "safari", chromium, "", "kind must be"},
		{"relative dir", "firefox", "rel/dir", "", "absolute"},
		{"inside root", "firefox", filepath.Join(root, "work"), "", "own profile folder"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := r.CheckSource(tc.kind, tc.dir, tc.profile)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("want ok, got %v", err)
				}
				return
			}
			ae := apperror.As(err)
			if err == nil || ae.StatusCode() != 400 || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want a 400 mentioning %q", err, tc.want)
			}
		})
	}
}

// The Firefox read copies the database and returns its rows as stored.
func TestFirefoxCookiesReadsRows(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "cookies.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE moz_cookies (id INTEGER PRIMARY KEY, name TEXT, value TEXT, host TEXT, path TEXT, expiry INTEGER,
		isSecure INTEGER, isHttpOnly INTEGER, sameSite INTEGER, originAttributes TEXT)`); err != nil {
		t.Fatal(err)
	}
	exp := time.Now().Add(time.Hour).Unix()
	if _, err := db.Exec(`INSERT INTO moz_cookies (name, value, host, path, expiry, isSecure, isHttpOnly, sameSite, originAttributes) VALUES ('sid','abc','.x.test','/',?,1,1,2,'')`, exp); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO moz_cookies (name, value, host, path, expiry, isSecure, isHttpOnly, sameSite, originAttributes) VALUES ('c','d','x.test','/',?,0,0,0,'^userContextId=3')`, exp); err != nil {
		t.Fatal(err)
	}
	db.Close()
	rows, err := New(t.TempDir()).FirefoxCookies(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	got := rows[0]
	if got.Name != "sid" || got.Host != ".x.test" || got.Expiry != exp || !got.Secure || !got.HTTPOnly || got.SameSite != 2 || got.OriginAttributes != "" {
		t.Fatalf("row 0 = %+v", got)
	}
	if rows[1].OriginAttributes != "^userContextId=3" {
		t.Fatalf("row 1 = %+v", rows[1])
	}
}
