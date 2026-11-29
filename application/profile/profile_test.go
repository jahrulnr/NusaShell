package appprofile

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoprofile "github.com/jahrulnr/nusashell/infrastructure/repository/profile"
)

func TestUpdateChangesOnlyTheFilesGiven(t *testing.T) {
	dir := t.TempDir()
	app := New(repoprofile.New(dir), dir)
	ctx := t.Context()
	user, soul := "I am Jahrul.", "Be brief."
	if _, err := app.Update(ctx, Edit{User: &user, Soul: &soul}); err != nil {
		t.Fatal(err)
	}
	next := "  Answer in casual Indonesian.  "
	v, err := app.Update(ctx, Edit{Soul: &next})
	if err != nil {
		t.Fatal(err)
	}
	if v.User != "I am Jahrul." || v.Soul != "Answer in casual Indonesian." || v.Dir != dir || v.MaxBytes == 0 || v.Clipped == nil {
		t.Fatalf("view = %+v", v)
	}
	got, _ := app.Get(ctx)
	if got.User != v.User || got.Soul != v.Soul {
		t.Fatalf("get = %+v, want what the update stored", got)
	}
	long := strings.Repeat("a", 9000)
	if _, err := app.Update(ctx, Edit{User: &long}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("too long = %v; want 400", err)
	}
	if got, _ = app.Get(ctx); got.User != "I am Jahrul." {
		t.Fatalf("a refused edit changed the file: %q", got.User)
	}
}

// A file the owner edited by hand past the limit is theirs: an update of the
// other file leaves it byte for byte, and the view shows all of it.
func TestUpdateOfOneFileKeepsAHandEditedOversizeOther(t *testing.T) {
	dir := t.TempDir()
	original := strings.Repeat("x", valueobject.OwnerProfileMaxBytes+100) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "user.md"), []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	app := New(repoprofile.New(dir), dir)
	soul := "Be brief."
	v, err := app.Update(t.Context(), Edit{Soul: &soul})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "user.md"))
	if err != nil || string(raw) != original {
		t.Fatalf("user.md = %d bytes, %v; want the hand-edited %d bytes untouched", len(raw), err, len(original))
	}
	if len(v.User) != valueobject.OwnerProfileMaxBytes+100 || !slices.Equal(v.Clipped, []string{"user.md"}) {
		t.Fatalf("view user = %d bytes, clipped %v; want all of it, named as clipped", len(v.User), v.Clipped)
	}
}

// writeLog records the writes that reach storage; the first one can be held.
type writeLog struct {
	drepo.OwnerProfile
	mu      sync.Mutex
	names   []string
	hold    chan struct{}
	entered chan struct{}
}

func (w *writeLog) Write(ctx context.Context, name, text string) error {
	w.mu.Lock()
	w.names = append(w.names, name)
	first := len(w.names) == 1
	w.mu.Unlock()
	if first && w.hold != nil {
		close(w.entered)
		<-w.hold
	}
	return w.OwnerProfile.Write(ctx, name, text)
}

// Two edits of different files at once both stand: neither carries the
// other file's old text back.
func TestConcurrentEditsOfDifferentFilesBothStand(t *testing.T) {
	store := &writeLog{OwnerProfile: repoprofile.New(t.TempDir()), hold: make(chan struct{}), entered: make(chan struct{})}
	app := New(store, "")
	user, soul := "user one", "soul one"
	first := make(chan error, 1)
	go func() {
		_, err := app.Update(t.Context(), Edit{User: &user})
		first <- err
	}()
	<-store.entered
	if _, err := app.Update(t.Context(), Edit{Soul: &soul}); err != nil {
		t.Fatal(err)
	}
	close(store.hold)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	got, err := app.Get(t.Context())
	if err != nil || got.User != user || got.Soul != soul {
		t.Fatalf("get = user %q soul %q, %v; want both edits", got.User, got.Soul, err)
	}
}

// Only a file the edit changes is written.
func TestUpdateWritesOnlyChangedFiles(t *testing.T) {
	store := &writeLog{OwnerProfile: repoprofile.New(t.TempDir())}
	app := New(store, "")
	user, soul := "I am Jahrul.", "Be brief."
	if _, err := app.Update(t.Context(), Edit{User: &user, Soul: &soul}); err != nil {
		t.Fatal(err)
	}
	same, changed := " I am Jahrul. ", "Be kind."
	if _, err := app.Update(t.Context(), Edit{User: &same, Soul: &changed}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"user.md", "soul.md", "soul.md"}; !slices.Equal(store.names, want) {
		t.Fatalf("writes = %v; want %v", store.names, want)
	}
}
