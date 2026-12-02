package appproject

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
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

// Create keeps folder validation before storage and canonicalizes through the
// workspace port; a missing folder is a caller-readable 400 with no write.
func TestCreateValidatesFoldersBeforeStoring(t *testing.T) {
	repo := &createProjects{}
	app := New(repo, createWorkspace{missing: "/missing"}, createRooms{})

	_, err := app.Create(t.Context(), "Broken", []string{"/missing"}, false)
	if apperror.As(err).StatusCode() != 400 {
		t.Fatalf("missing folder = %v, want 400", err)
	}
	if repo.created != nil {
		t.Fatalf("a refused folder was stored: %+v", repo.created)
	}

	out, err := app.Create(t.Context(), "", []string{"/tmp/../tmp/site"}, true)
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
	_, err := app.Create(t.Context(), "Empty", nil, false)
	if apperror.As(err).StatusCode() != 400 || repo.created != nil {
		t.Fatalf("empty folders = %v, stored %+v", err, repo.created)
	}
	if errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("an empty folder list must fail before workspace resolution: %v", err)
	}
}
