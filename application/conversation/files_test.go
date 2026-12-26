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
