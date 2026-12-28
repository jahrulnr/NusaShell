package appconversation

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	"github.com/jahrulnr/nusashell/infrastructure/system/livedb"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func filePlaceApp() *ConversationApp {
	app := &ConversationApp{}
	app.deps = appjob.Deps{
		Environments: map[enum.Environment]appjob.EnvironmentDriver{
			enum.EnvironmentLocal: appjob.EnvironmentBundle{WorkspaceStore: repoworkspace.NewLocal()},
		},
	}
	return app
}

// What an agent links is expanded on the machine the thread works on: a
// file: URL, a leading ~, a relative path, an editor's line suffix.
func TestOpenFileExpandsLinkedPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	want := filepath.Join(home, "a#b.md")
	if err := os.WriteFile(want, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	app := filePlaceApp()
	for _, link := range []string{"~/a#b.md", "file://" + filepath.ToSlash(home) + "/a%23b.md", "a#b.md", want + ":12:4"} {
		rc, _, got, err := app.OpenFile(t.Context(), Place{Workspace: home}, link)
		if err != nil {
			t.Fatalf("OpenFile(%s): %v", link, err)
		}
		_ = rc.Close()
		if got != want {
			t.Fatalf("OpenFile(%s) opened %s, want %s", link, got, want)
		}
	}
	if _, _, _, err := app.OpenFile(t.Context(), Place{Workspace: home}, "file://server/share/a.md"); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("a file URL naming another host = %v, want 400", err)
	}
}

// A live database file — or a companion that does not exist yet — is
// refused before any handle opens: closing one in-process would drop
// SQLite's locks. Everything else keeps the missing-file 404.
func TestOpenFileRefusesLiveDatabase(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "a.db")
	if err := os.WriteFile(db, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	livedb.Register(db)

	app := filePlaceApp()
	place := Place{Workspace: dir}
	for _, name := range []string{"a.db", "a.db-shm", "a.db-wal", "a.db-journal"} {
		_, _, _, err := app.OpenFile(context.Background(), place, filepath.Join(dir, name))
		ae := apperror.As(err)
		if ae.StatusCode() != 409 || ae.Code() != "live_database_file" {
			t.Fatalf("OpenFile(%s) = status %d code %q, want 409 live_database_file", name, ae.StatusCode(), ae.Code())
		}
	}

	rc, _, _, err := app.OpenFile(context.Background(), place, filepath.Join(dir, "notes.txt"))
	if err != nil {
		t.Fatalf("OpenFile(notes.txt): %v", err)
	}
	_ = rc.Close()

	_, _, _, err = app.OpenFile(context.Background(), place, filepath.Join(dir, "missing.txt"))
	if ae := apperror.As(err); ae.StatusCode() != 404 {
		t.Fatalf("missing file status = %d, want 404", ae.StatusCode())
	}
}

// ResolveLinkedPath answers what a link names without streaming it: a
// file the preview serves — wherever OpenFile would read it — or a
// folder inside the place's roots the Files tab can list.
func TestResolveLinkedPath(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	dotted := filepath.Join(root, "notes.d")
	if err := os.Mkdir(dotted, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "a.go")
	if err := os.WriteFile(file, []byte("package a"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	outsideDir := filepath.Join(outside, "out")
	if err := os.Mkdir(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outside, "free.txt")
	if err := os.WriteFile(outsideFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	app := filePlaceApp()
	place := Place{Workspace: root}
	for _, tc := range []struct {
		link, kind, want string
	}{
		{sub, "folder", sub},                          // an absolute folder
		{"sub", "folder", filepath.Join(root, "sub")}, // a relative folder lands on the primary root
		{"notes.d", "folder", dotted},                 // a directory whose name has an extension
		{file, "file", file},
		{file + ":12", "file", file},       // an editor line suffix resolves like OpenFile's retry
		{outsideFile, "file", outsideFile}, // a file outside the roots still previews
	} {
		got, err := app.ResolveLinkedPath(t.Context(), place, tc.link)
		if err != nil {
			t.Fatalf("ResolveLinkedPath(%s): %v", tc.link, err)
		}
		if got.Kind != tc.kind || got.Path != tc.want {
			t.Fatalf("ResolveLinkedPath(%s) = %+v, want %s %s", tc.link, got, tc.kind, tc.want)
		}
	}

	// A folder outside every root, a missing path, and a symlink that
	// would lead the confined stat out of one are all the same refusal.
	escape := filepath.Join(root, "escape")
	if err := os.Symlink(outsideDir, escape); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{outsideDir, escape, filepath.Join(root, "missing")} {
		_, err := app.ResolveLinkedPath(t.Context(), place, link)
		ae := apperror.As(err)
		if ae.StatusCode() != 404 || ae.Error() != "The linked path is missing, unreadable, or outside the workspace folders." {
			t.Fatalf("ResolveLinkedPath(%s) = status %d %q, want the 404 refusal", link, ae.StatusCode(), ae.Error())
		}
	}
}

// LinkFrom answers the absolute path a link written in a document names:
// a relative one joins under the document's own folder — parent folders
// included — while an absolute, ~, or file: path ignores from entirely.
func TestLinkFrom(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	base := t.TempDir()
	root := filepath.Join(base, "proj")
	docs := filepath.Join(root, "docs")
	for _, dir := range []string{docs, filepath.Join(root, "api"), filepath.Join(root, "img")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	guide := filepath.Join(docs, "guide.md")
	for name, content := range map[string]string{
		guide:                                   "guide",
		filepath.Join(docs, "sibling.md"):       "sibling",
		filepath.Join(root, "README.md"):        "readme",
		filepath.Join(root, "api", "some.json"): `{"a":1}`,
		filepath.Join(base, "outside.txt"):      "outside",
	} {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	app := filePlaceApp()
	place := Place{Workspace: root}
	fromAbs := filepath.Join(docs, "guide.md")
	for _, tc := range []struct{ from, path, want string }{
		{fromAbs, "../README.md", filepath.Join(root, "README.md")},
		{fromAbs, "../api/some.json", filepath.Join(root, "api", "some.json")},
		{fromAbs, "sibling.md", filepath.Join(docs, "sibling.md")},
		{fromAbs, "./sibling.md", filepath.Join(docs, "sibling.md")},
		{fromAbs, "../../outside.txt", filepath.Join(base, "outside.txt")},
		{fromAbs, filepath.Join(root, "README.md"), filepath.Join(root, "README.md")}, // absolute ignores from
		{fromAbs, "~/x", filepath.Join(home, "x")},                                    // ~ ignores from
		{"docs/guide.md", "../README.md", filepath.Join(root, "README.md")},           // relative from lands on the primary root
		{"file://" + filepath.ToSlash(docs) + "/guide.md", "../README.md", filepath.Join(root, "README.md")},
	} {
		got, err := app.LinkFrom(t.Context(), place, tc.from, tc.path)
		if err != nil {
			t.Fatalf("LinkFrom(%q, %q): %v", tc.from, tc.path, err)
		}
		if got != tc.want {
			t.Fatalf("LinkFrom(%q, %q) = %s, want %s", tc.from, tc.path, got, tc.want)
		}
	}

	// The answer feeds OpenFile unchanged — including a file above the
	// workspace roots, which the file read still serves.
	for _, link := range []string{"../README.md", "../../outside.txt"} {
		abs, err := app.LinkFrom(t.Context(), place, fromAbs, link)
		if err != nil {
			t.Fatalf("LinkFrom(%q): %v", link, err)
		}
		rc, _, got, err := app.OpenFile(t.Context(), place, abs)
		if err != nil {
			t.Fatalf("OpenFile(LinkFrom(%q)=%s): %v", link, abs, err)
		}
		_ = rc.Close()
		if got != abs {
			t.Fatalf("OpenFile opened %s, want %s", got, abs)
		}
	}
}

// A path missing as written is retried without an editor :line suffix or
// a #fragment — but a file really named with the suffix still wins, and a
// folder behind one still resolves as a folder.
func TestLinkedPathStripsSuffix(t *testing.T) {
	root := t.TempDir()
	readme := filepath.Join(root, "README.md")
	hash := filepath.Join(root, "a#b.md")
	sub := filepath.Join(root, "sub")
	for _, f := range []struct {
		path string
		body string
	}{{readme, "readme"}, {hash, "hash"}} {
		if err := os.WriteFile(f.path, []byte(f.body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	app := filePlaceApp()
	place := Place{Workspace: root}

	rc, _, got, err := app.OpenFile(t.Context(), place, readme+"#install")
	if err != nil {
		t.Fatalf("OpenFile(README.md#install): %v", err)
	}
	_ = rc.Close()
	if got != readme {
		t.Fatalf("OpenFile(README.md#install) opened %s, want %s", got, readme)
	}
	lp, err := app.ResolveLinkedPath(t.Context(), place, readme+"#install")
	if err != nil || lp.Kind != "file" || lp.Path != readme {
		t.Fatalf("ResolveLinkedPath(README.md#install) = %+v, %v", lp, err)
	}

	// The real a#b.md opens as written — the suffix retry never fires.
	rc, _, got, err = app.OpenFile(t.Context(), place, hash)
	if err != nil {
		t.Fatalf("OpenFile(a#b.md): %v", err)
	}
	_ = rc.Close()
	if got != hash {
		t.Fatalf("OpenFile(a#b.md) opened %s, want %s", got, hash)
	}
	lp, err = app.ResolveLinkedPath(t.Context(), place, "sub#x")
	if err != nil || lp.Kind != "folder" || lp.Path != sub {
		t.Fatalf("ResolveLinkedPath(sub#x) = %+v, %v — want folder %s", lp, err, sub)
	}
}

// A live database reached through LinkFrom keeps OpenFile's 409: LinkFrom
// answers the path, the open decides what it is.
func TestLinkFromLiveDatabase(t *testing.T) {
	dir := t.TempDir()
	docs := filepath.Join(dir, "docs")
	if err := os.Mkdir(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "a.db")
	if err := os.WriteFile(db, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	livedb.Register(db)

	app := filePlaceApp()
	place := Place{Workspace: dir}
	abs, err := app.LinkFrom(t.Context(), place, filepath.Join(docs, "guide.md"), "../a.db")
	if err != nil {
		t.Fatalf("LinkFrom(../a.db): %v", err)
	}
	_, _, _, err = app.OpenFile(t.Context(), place, abs)
	ae := apperror.As(err)
	if ae.StatusCode() != 409 || ae.Code() != "live_database_file" {
		t.Fatalf("OpenFile(LinkFrom a.db) = status %d code %q, want 409 live_database_file", ae.StatusCode(), ae.Code())
	}
}

// The live-database guard is OpenFile's own: a database the server holds
// open keeps its coded 409 through resolve, before any folder question.
func TestResolveLinkedPathRefusesLiveDatabase(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "a.db")
	if err := os.WriteFile(db, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	livedb.Register(db)

	app := filePlaceApp()
	_, err := app.ResolveLinkedPath(t.Context(), Place{Workspace: dir}, db)
	ae := apperror.As(err)
	if ae.StatusCode() != 409 || ae.Code() != "live_database_file" {
		t.Fatalf("ResolveLinkedPath(a.db) = status %d code %q, want 409 live_database_file", ae.StatusCode(), ae.Code())
	}
}

// The Files tab lists this machine's disk only: on a remote place a
// folder is refused outright while a regular file still resolves — the
// preview serves it the way it always did.
func TestResolveLinkedPathRemote(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "a.go")
	if err := os.WriteFile(file, []byte("package a"), 0o600); err != nil {
		t.Fatal(err)
	}

	app := filePlaceApp()
	app.deps.SSH = func(context.Context, string) (appjob.EnvironmentDriver, error) {
		return appjob.EnvironmentBundle{WorkspaceStore: repoworkspace.NewLocal(), DefaultRoot: dir}, nil
	}
	place := Place{TargetID: "t1", Workspace: dir}

	got, err := app.ResolveLinkedPath(t.Context(), place, file)
	if err != nil || got.Kind != "file" || got.Path != file {
		t.Fatalf("remote file = %+v, %v — want file %s", got, err, file)
	}
	_, err = app.ResolveLinkedPath(t.Context(), place, sub)
	ae := apperror.As(err)
	if ae.StatusCode() != 400 || ae.Error() != "The Files tab is not available on a remote thread." {
		t.Fatalf("remote folder = status %d %q, want the 400 refusal", ae.StatusCode(), ae.Error())
	}
}
