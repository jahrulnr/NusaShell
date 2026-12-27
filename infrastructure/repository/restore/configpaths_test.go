package reporestore

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/config"
)

func TestConfigPaths(t *testing.T) {
	home, _ := os.UserHomeDir()
	doc := []byte(`{
		"storage": {"dir": "/data/target"},
		"server": {"port": 1, "auth": "on"},
		"boss": {"workspace": "~/boss-ws"},
		"chats": {"workspace": "/srv/chats"},
		"automation": {"workspace": "~/automation-ws"},
		"browser": {"dir": "~/browser-prof"}
	}`)
	got := ConfigPaths(doc)
	want := []string{
		filepath.Join(home, "automation-ws"),
		filepath.Join(home, "boss-ws"),
		filepath.Join(home, "browser-prof"),
		"/srv/chats",
	}
	if len(got) != len(want) {
		t.Fatalf("paths = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("paths[%d] = %q want %q (all: %v)", i, got[i], want[i], got)
		}
	}
	for _, p := range got {
		if strings.Contains(p, "target") {
			t.Fatalf("storage.dir leaked into %v", got)
		}
	}
}

func TestConfigPathsUnsetAndEmpty(t *testing.T) {
	// Nothing named: defaults must not appear as paths.
	if got := ConfigPaths([]byte(`{}`)); len(got) != 0 {
		t.Fatalf("empty doc paths = %v", got)
	}
	// Empty browser.dir resolves under storage.dir at runtime — skipped.
	if got := ConfigPaths([]byte(`{"browser":{"dir":""}}`)); len(got) != 0 {
		t.Fatalf("empty browser.dir paths = %v", got)
	}
	// Bad JSON: no paths, no panic.
	if got := ConfigPaths([]byte(`{bad`)); got != nil {
		t.Fatalf("bad json paths = %v", got)
	}
}

// TestConfigPathFieldsClassified fails when a new path-like string field
// appears in the config tree without a restore classification — the
// preview's missing-path list is only as complete as this list.
func TestConfigPathFieldsClassified(t *testing.T) {
	// json path → "include" (reported when missing on the target) or
	// "exclude" (machine-local or derived, never reported).
	classified := map[string]string{
		"storage.dir":          "exclude", // the target keeps its own storage.dir
		"browser.dir":          "include",
		"automation.workspace": "include",
		"boss.workspace":       "include",
		"chats.workspace":      "include",
	}
	const configPkg = "github.com/jahrulnr/nusashell/infrastructure/config"
	var walk func(t reflect.Type, prefix string)
	walk = func(rt reflect.Type, prefix string) {
		for f := range rt.Fields() {
			f := f
			if f.PkgPath != "" {
				continue // unexported
			}
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "-" {
				continue
			}
			if name == "" {
				name = f.Name
			}
			path := prefix + name
			ft := f.Type
			for ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct && ft.PkgPath() == configPkg {
				walk(ft, path+".")
				continue
			}
			if ft.Kind() != reflect.String || !pathLike(f.Name, name) {
				continue
			}
			// server.* is excluded wholesale — the target keeps its own.
			if strings.HasPrefix(path, "server.") {
				continue
			}
			if _, ok := classified[path]; !ok {
				t.Errorf("config field %s (%s) looks like a path but is not classified for restore", path, f.Name)
			}
		}
	}
	walk(reflect.TypeFor[config.Config](), "")
}

func pathLike(goName, jsonName string) bool {
	for _, n := range []string{goName, strings.ReplaceAll(jsonName, "_", "")} {
		l := strings.ToLower(n)
		if strings.HasSuffix(l, "dir") || strings.HasSuffix(l, "path") || strings.HasSuffix(l, "workspace") {
			return true
		}
	}
	return false
}
