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
