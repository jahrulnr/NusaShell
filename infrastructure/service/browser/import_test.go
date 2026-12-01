package browser

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	_ "modernc.org/sqlite"
)

// writeMozCookies writes a Firefox cookies.sqlite holding rows, for the
// end-to-end import test.
func writeMozCookies(t *testing.T, dir string, rows ...valueobject.BrowserCookie) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "cookies.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE moz_cookies (id INTEGER PRIMARY KEY, name TEXT, value TEXT, host TEXT, path TEXT, expiry INTEGER,
		isSecure INTEGER, isHttpOnly INTEGER, sameSite INTEGER, originAttributes TEXT)`); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if _, err := db.Exec(`INSERT INTO moz_cookies (name, value, host, path, expiry, isSecure, isHttpOnly, sameSite, originAttributes) VALUES (?,?,?,?,?,?,?,?,?)`,
			r.Name, r.Value, r.Host, r.Path, r.Expiry, b2i(r.Secure), b2i(r.HTTPOnly), r.SameSite, r.OriginAttributes); err != nil {
			t.Fatal(err)
		}
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// TestFirefoxCookieMapping maps Firefox rows to CDP cookies: a domain cookie,
// a host-only secure cookie with a millisecond expiry, and the three rows that
// do not come across.
func TestFirefoxCookieMapping(t *testing.T) {
	now := time.Now()
	future := now.Add(24 * time.Hour).Unix()
	rows := []valueobject.BrowserCookie{
		{Name: "dom", Value: "1", Host: ".example.test", Path: "/", Expiry: future, HTTPOnly: true, SameSite: 1},
		{Name: "hostsec", Value: "2", Host: "app.example.test", Path: "/app", Expiry: future * 1000, Secure: true, SameSite: 2},
		{Name: "old", Value: "3", Host: "example.test", Path: "/", Expiry: 1000},
		{Name: "container", Value: "4", Host: "example.test", Path: "/", Expiry: future, OriginAttributes: "^userContextId=2"},
		{Name: "", Value: "5", Host: "example.test", Path: "/", Expiry: future},
	}
	var kept []string
	for _, r := range rows {
		c, ok := firefoxCookieParam(r, now)
		if !ok {
			continue
		}
		kept = append(kept, c.Name)
		switch c.Name {
		case "dom":
			if c.Domain != ".example.test" || c.URL != "" || c.SameSite != "Lax" || !c.HTTPOnly || float64(c.Expires) != float64(future) {
				t.Errorf("domain cookie = %+v", c)
			}
		case "hostsec":
			if c.Domain != "" || c.URL != "https://app.example.test/app" || c.SameSite != "Strict" || !c.Secure || float64(c.Expires) != float64(future) {
				t.Errorf("host-only secure cookie = %+v (ms expiry must be read as seconds)", c)
			}
		}
	}
	if strings.Join(kept, ",") != "dom,hostsec" {
		t.Fatalf("kept cookies = %v, want dom and hostsec only (expired, container, nameless skipped)", kept)
	}
}

func TestFirefoxSameSiteNoneNeedsSecure(t *testing.T) {
	c, ok := firefoxCookieParam(valueobject.BrowserCookie{Name: "a", Host: "x.test", Path: "/", SameSite: 0}, time.Now())
	if !ok || c.SameSite != "" || c.URL != "http://x.test/" {
		t.Fatalf("plain cookie = %+v, want SameSite unset and an http URL", c)
	}
	c, _ = firefoxCookieParam(valueobject.BrowserCookie{Name: "a", Host: "x.test", Path: "/", Secure: true, SameSite: 0}, time.Now())
	if c.SameSite != "None" {
		t.Fatalf("secure sameSite=0 → %q, want None", c.SameSite)
	}
}

// TestImportRefusesWithoutStore: a manager with no profile store cannot
// import or delete, and lists only the default profile.
func TestImportRefusesWithoutStore(t *testing.T) {
	m := New(Options{ProfileDir: t.TempDir()})
	defer m.Shutdown()
	if got := m.Profiles(); len(got) != 1 || got[0].Name != DefaultProfile {
		t.Fatalf("profiles without a store = %+v", got)
	}
	if _, err := m.Import(context.Background(), dservice.BrowserImportRequest{Name: "copy", Kind: "firefox", UserDataDir: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "not stored") {
		t.Fatalf("import without a store: err = %v", err)
	}
	if err := m.DeleteProfile("copy"); err == nil || !strings.Contains(err.Error(), "not stored") {
		t.Fatalf("delete without a store: err = %v", err)
	}
}
