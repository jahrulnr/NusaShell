package repobrowserprofile

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func TestSettingsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	r := New(dir)
	if _, ok, err := r.Get("work"); err != nil || ok {
		t.Fatalf("missing file: ok=%v err=%v, want ok=false and no error", ok, err)
	}
	when := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	in := valueobject.BrowserProfileSettings{
		Window: true, Locale: "id-ID", Timezone: "Asia/Jakarta", Args: []string{"--mute-audio"},
		Headers: []valueobject.BrowserHeaderRule{{Op: "set", Name: "X-Nusa", Value: "one", Pattern: "https://api.example/**"}},
		Source:  &valueobject.BrowserProfileSource{Kind: "chromium", Browser: "brave", UserDataDir: "/x", Profile: "Default", ImportedAt: when},
	}
	if err := r.Put("work", in); err != nil {
		t.Fatal(err)
	}
	out, ok, err := r.Get("work")
	if err != nil || !ok {
		t.Fatalf("get after put: ok=%v err=%v", ok, err)
	}
	if out.Locale != "id-ID" || !out.Window || len(out.Headers) != 1 || out.Headers[0].Name != "X-Nusa" || out.Source == nil || !out.Source.ImportedAt.Equal(when) {
		t.Fatalf("roundtrip lost fields: %+v", out)
	}
	fi, err := os.Stat(filepath.Join(dir, "work", File))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("settings file mode = %v, want 0600", fi.Mode().Perm())
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "work"))
	if len(entries) != 1 {
		t.Fatalf("temp files left behind: %v", entries)
	}
}

func TestNamesExistsClearDelete(t *testing.T) {
	root := t.TempDir()
	r := New(root)
	// A folder with Chrome data, one with only settings, one with neither,
	// and the default folder, which Names leaves out.
	writeFile(t, filepath.Join(root, "work", "Local State"), "{}")
	writeFile(t, filepath.Join(root, "work", "Default", "Cookies"), "c")
	if err := r.Put("shop", valueobject.BrowserProfileSettings{Window: true}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "empty", "note.txt"), "x")
	writeFile(t, filepath.Join(root, "default", "Local State"), "{}")
	writeFile(t, filepath.Join(root, "Bad_Name", "Local State"), "{}")

	names, err := r.Names()
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "shop,work" {
		t.Fatalf("Names() = %v, want shop,work", names)
	}
	for name, want := range map[string]bool{"work": true, "shop": true, "empty": false, "missing": false, "../x": false} {
		if got, err := r.Exists(name); err != nil || got != want {
			t.Errorf("Exists(%q) = %v, %v; want %v", name, got, err, want)
		}
	}

	if err := r.Clear("work"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "work", "Default")); err == nil {
		t.Fatal("Clear kept the Default folder")
	}
	if ok, _ := r.Exists("work"); ok {
		t.Fatal("a cleared profile without settings must no longer exist")
	}
	if err := r.Put("work", valueobject.BrowserProfileSettings{Locale: "id-ID"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Clear("work"); err != nil {
		t.Fatal(err)
	}
	if s, ok, _ := r.Get("work"); !ok || s.Locale != "id-ID" {
		t.Fatal("Clear must keep the settings file")
	}
	if err := r.Clear("never"); err != nil {
		t.Fatalf("Clear of a missing folder: %v", err)
	}

	if err := r.Delete("shop"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "shop")); err == nil {
		t.Fatal("Delete left the folder")
	}
	err = r.Delete("shop")
	if ae := apperror.As(err); err == nil || ae.StatusCode() != 404 {
		t.Fatalf("delete of a missing profile: err = %v, want 404", err)
	}
	if err := r.Delete("../etc"); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("delete of an invalid name: err = %v, want 400", err)
	}
}

func TestChangeNotices(t *testing.T) {
	r := New(t.TempDir())
	var seen [][2]any
	r.OnChange(func(name string, deleted bool) { seen = append(seen, [2]any{name, deleted}) })

	if err := r.Put("work", valueobject.BrowserProfileSettings{Locale: "id-ID"}); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0] != [2]any{"work", false} {
		t.Fatalf("put notices = %v, want (work, false)", seen)
	}
	if err := r.Put("work", valueobject.BrowserProfileSettings{Locale: "en-US"}); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[1] != [2]any{"work", false} {
		t.Fatalf("second put notices = %v", seen)
	}

	writeFile(t, filepath.Join(r.dir, "work", "Default", "Cookies"), "c")
	if err := r.Clear("work"); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 3 || seen[2] != [2]any{"work", false} {
		t.Fatalf("clear notices = %v, want (work, false)", seen)
	}
	if err := r.Clear("never"); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 3 {
		t.Fatalf("clearing a missing folder announced %v", seen)
	}

	if err := r.Delete("work"); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 4 || seen[3] != [2]any{"work", true} {
		t.Fatalf("delete notices = %v, want (work, true)", seen)
	}
	if err := r.Delete("work"); err == nil {
		t.Fatal("deleting a missing profile must fail")
	}
	if len(seen) != 4 {
		t.Fatalf("a refused delete announced %v", seen)
	}
}
