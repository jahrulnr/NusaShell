package appproject

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	"github.com/jahrulnr/nusashell/migration"
)

type createWorkspace struct {
	drepo.Workspace
	missing string
}

func (w createWorkspace) CheckRoot(dir string) (string, error) {
	if dir == w.missing {
		return "", fs.ErrNotExist
	}
	return filepath.Clean(dir), nil
}

type createProjects struct {
	drepo.Project
	created *aggregate.Project
}

func (r *createProjects) Create(_ context.Context, p *aggregate.Project) error {
	cp := *p
	r.created = &cp
	return nil
}

type createRooms struct{ Rooms }

func (createRooms) List(context.Context) ([]drepo.ConversationInfo, error) { return nil, nil }

// recordingRooms answers every annotation with success, so a restore's
// rejoining runs through the use case as it would in production.
type recordingRooms struct {
	Rooms
	annotated []string
}

func (r *recordingRooms) List(context.Context) ([]drepo.ConversationInfo, error) { return nil, nil }

func (r *recordingRooms) Annotate(_ context.Context, convID string, _ appconversation.Annotation) (bool, error) {
	r.annotated = append(r.annotated, convID)
	return true, nil
}

// Create keeps folder validation before storage and canonicalizes through the
// workspace port; a missing folder is a caller-readable 400 with no write.
func TestCreateValidatesFoldersBeforeStoring(t *testing.T) {
	repo := &createProjects{}
	app := New(repo, createWorkspace{missing: "/missing"}, createRooms{})

	_, err := app.Create(t.Context(), CreateInput{Name: "Broken", Folders: []string{"/missing"}})
	if apperror.As(err).StatusCode() != 400 {
		t.Fatalf("missing folder = %v, want 400", err)
	}
	if repo.created != nil {
		t.Fatalf("a refused folder was stored: %+v", repo.created)
	}

	out, err := app.Create(t.Context(), CreateInput{Folders: []string{"/tmp/../tmp/site"}, Pinned: true})
	if err != nil {
		t.Fatal(err)
	}
	if repo.created == nil || len(repo.created.Folders()) != 1 || repo.created.Folders()[0] != "/tmp/site" {
		t.Fatalf("stored project = %+v", repo.created)
	}
	if out.ID == "" || out.Name != "site" || len(out.Folders) != 1 || out.Folders[0] != "/tmp/site" || !out.Pinned {
		t.Fatalf("view = %+v", out)
	}
}

// The use case owns the minimum-folder rule; callers must not need their own
// copy of it.
func TestCreateRequiresAFolder(t *testing.T) {
	repo := &createProjects{}
	app := New(repo, createWorkspace{}, createRooms{})
	_, err := app.Create(t.Context(), CreateInput{Name: "Empty"})
	if apperror.As(err).StatusCode() != 400 || repo.created != nil {
		t.Fatalf("empty folders = %v, stored %+v", err, repo.created)
	}
	if errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("an empty folder list must fail before workspace resolution: %v", err)
	}
}

// Instructions reach storage through create, come back on a fresh read, are
// replaced by a full edit (an empty edit clears them), and survive a delete
// and a restore. A stale edit still loses to the 409 the repository raises,
// and over-cap text is refused before anything is written.
func TestInstructionsRoundTripThroughCreateUpdateAndRestore(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projects := repoproject.New(db)
	rooms := &recordingRooms{}
	app := New(projects, repoworkspace.NewLocal(), rooms)

	const text = "Run go test ./... before you report.\n\nThen paste the tail."
	created, err := app.Create(ctx, CreateInput{Name: "Site", Folders: []string{dir}, Instructions: text})
	if err != nil {
		t.Fatal(err)
	}
	if created.Instructions != text {
		t.Fatalf("created view instructions = %q", created.Instructions)
	}
	stored, err := app.Get(ctx, created.ID)
	if err != nil || stored.Instructions != text {
		t.Fatalf("stored instructions = %q, %v", stored.Instructions, err)
	}

	edit := func(instructions string, pinned bool, readAt time.Time) (View, error) {
		name, folders := "Site", []string{dir}
		return app.Edit(ctx, created.ID, EditPatch{Name: &name, Folders: &folders, Instructions: &instructions, Pinned: &pinned, ReadAt: &readAt})
	}

	// A stale readAt keeps its 409, instructions or not.
	if _, err := edit("newer", true, created.UpdatedAt.Add(-time.Second)); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("stale edit err = %v, want 409", err)
	}
	updated, err := edit("newer", false, created.UpdatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Instructions != "newer" || updated.Pinned {
		t.Fatalf("updated view = %+v", updated)
	}
	if stored, err := app.Get(ctx, created.ID); err != nil || stored.Instructions != "newer" {
		t.Fatalf("after edit stored instructions = %q, %v", stored.Instructions, err)
	}
	cleared, err := edit("", false, updated.UpdatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if cleared.Instructions != "" {
		t.Fatalf("an empty edit left instructions %q", cleared.Instructions)
	}

	if _, err := app.Delete(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	back, rejoined, err := app.Restore(ctx, created.ID, CreateInput{Name: "Site", Folders: []string{dir}, Instructions: "restored guidance"}, []string{"c_one"})
	if err != nil {
		t.Fatal(err)
	}
	if back.ID != created.ID || back.Instructions != "restored guidance" || len(rejoined) != 1 || rejoined[0] != "c_one" {
		t.Fatalf("restore = %+v %v", back, rejoined)
	}
	if stored, err := app.Get(ctx, created.ID); err != nil || stored.Instructions != "restored guidance" {
		t.Fatalf("restored stored instructions = %q, %v", stored.Instructions, err)
	}

	// Over the cap is a 400 the caller can read, and no row is written.
	long := strings.Repeat("x", aggregate.ProjectInstructionsMax+1)
	if _, err := app.Create(ctx, CreateInput{Name: "Big", Folders: []string{dir}, Instructions: long}); apperror.As(err).StatusCode() != 400 ||
		!strings.Contains(err.Error(), "project instructions exceed 16 KiB") {
		t.Fatalf("over-cap create err = %v, want a 400 naming the cap", err)
	}
	if _, err := edit(long, false, back.UpdatedAt); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("over-cap update err = %v, want 400", err)
	}
	if _, _, err := app.Restore(ctx, created.ID+"_x", CreateInput{Name: "Big", Folders: []string{dir}, Instructions: long}, nil); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("over-cap restore err = %v, want 400", err)
	}
	list, err := app.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("projects after refused writes = %+v, %v", list, err)
	}
}

// The memory gates are independent project fields: create defaults them on
// when omitted, a full edit replaces them, and delete-undo carries the
// values the owner had instead of resetting them.
func TestMemoryGatesRoundTripThroughCreateEditAndRestore(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := New(repoproject.New(db), repoworkspace.NewLocal(), &recordingRooms{})

	off, on := false, true
	created, err := app.Create(ctx, CreateInput{Name: "Site", Folders: []string{dir}, MemoryGlobalEnabled: &off, MemoryProjectEnabled: &on})
	if err != nil {
		t.Fatal(err)
	}
	if created.MemoryGlobalEnabled || !created.MemoryProjectEnabled {
		t.Fatalf("created gates = %v/%v", created.MemoryGlobalEnabled, created.MemoryProjectEnabled)
	}
	defaulted, err := app.Create(ctx, CreateInput{Name: "Defaulted", Folders: []string{dir}})
	if err != nil {
		t.Fatal(err)
	}
	if !defaulted.MemoryGlobalEnabled || !defaulted.MemoryProjectEnabled {
		t.Fatalf("omitted gates defaulted to %v/%v, want both on", defaulted.MemoryGlobalEnabled, defaulted.MemoryProjectEnabled)
	}

	name, folders := "Site", []string{dir}
	edited, err := app.Edit(ctx, created.ID, EditPatch{
		Name: &name, Folders: &folders, MemoryGlobalEnabled: &on, MemoryProjectEnabled: &off, ReadAt: &created.UpdatedAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !edited.MemoryGlobalEnabled || edited.MemoryProjectEnabled {
		t.Fatalf("edited gates = %v/%v", edited.MemoryGlobalEnabled, edited.MemoryProjectEnabled)
	}
	if _, err := app.Delete(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	restored, _, err := app.Restore(ctx, created.ID, CreateInput{
		Name: "Site", Folders: []string{dir}, MemoryGlobalEnabled: &on, MemoryProjectEnabled: &off,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !restored.MemoryGlobalEnabled || restored.MemoryProjectEnabled {
		t.Fatalf("restored gates = %v/%v", restored.MemoryGlobalEnabled, restored.MemoryProjectEnabled)
	}
}
