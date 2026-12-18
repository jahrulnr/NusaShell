package appcontrol

import (
	"context"
	"testing"
	"time"

	appproject "github.com/jahrulnr/nusashell/application/project"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type fakeProjectCreator struct {
	input appproject.CreateInput
	view  appproject.View
	err   error
}

func (f *fakeProjectCreator) Create(_ context.Context, in appproject.CreateInput) (appproject.View, error) {
	f.input = in
	f.input.Folders = append([]string(nil), in.Folders...)
	return f.view, f.err
}

func (f *fakeProjectCreator) Edit(context.Context, string, appproject.EditPatch) (appproject.View, error) {
	return appproject.View{}, apperror.New(503, "project editing is unavailable", nil)
}

func (f *fakeProjectCreator) Delete(context.Context, string) ([]string, error) {
	return nil, apperror.New(503, "project deletion is unavailable", nil)
}

func newCreateProjectApp(t *testing.T, creator ProjectWriter) *App {
	t.Helper()
	_, rooms, turns := setup(t)
	return New(context.Background(), rooms, turns, nil, &fakeQueue{}, &fakeSteers{}, nil, fakeProjects{}, creator, nil, nil, nil, nil, nil)
}

// Creation is a delegate, not a second project validator: the arguments reach
// the project use case exactly as the caller supplied them, and the created id
// becomes both the answer's handle and the activity target.
func TestCreateProjectDelegatesAndRecordsActivity(t *testing.T) {
	at := time.Date(2026, 2, 20, 12, 0, 0, 0, time.UTC)
	creator := &fakeProjectCreator{view: appproject.View{
		ID: "p_new", Name: "Site", Folders: []string{"/tmp/site"}, Pinned: true,
		CreatedAt: at, UpdatedAt: at,
	}}
	app := newCreateProjectApp(t, creator)

	out, err := app.CreateProject(t.Context(), "c_self", CreateProjectInput{
		Name: "Site", Folders: []string{"/tmp/site"}, Pinned: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.ID != "p_new" || out.Name != "Site" || len(out.Folders) != 1 || out.Folders[0] != "/tmp/site" || !out.Pinned {
		t.Fatalf("project = %+v", out)
	}
	if creator.input.Name != "Site" || len(creator.input.Folders) != 1 || creator.input.Folders[0] != "/tmp/site" || !creator.input.Pinned {
		t.Fatalf("delegated input = %+v", creator.input)
	}
	if creator.input.MemoryGlobalEnabled != nil || creator.input.MemoryProjectEnabled != nil {
		t.Fatalf("agent-facing create chose owner memory gates: %+v", creator.input)
	}
	entries := app.Activity(ActivityFilter{Caller: "c_self", Limit: 1})
	if len(entries) != 1 || entries[0].Tool != "create_project" || entries[0].Target != "p_new" || entries[0].Outcome != "ok" {
		t.Fatalf("activity = %+v", entries)
	}
}

// A refusal is still one audited cross-thread mutation attempt, but it has no
// project id yet, so the log's target stays empty rather than leaking folders.
func TestCreateProjectPropagatesRefusalAndRecordsError(t *testing.T) {
	creator := &fakeProjectCreator{err: apperror.New(400, "folder does not exist or is not a directory: /missing", nil)}
	app := newCreateProjectApp(t, creator)

	_, err := app.CreateProject(t.Context(), "c_self", CreateProjectInput{
		Name: "Broken", Folders: []string{"/missing"},
	})
	if apperror.As(err).StatusCode() != 400 {
		t.Fatalf("create error = %v, want the project use case's 400", err)
	}
	entries := app.Activity(ActivityFilter{Caller: "c_self", Limit: 1})
	if len(entries) != 1 || entries[0].Tool != "create_project" || entries[0].Target != "" || entries[0].Outcome != "error" {
		t.Fatalf("activity = %+v", entries)
	}
}

// A server without the project use case refuses explicitly instead of
// panicking or pretending the write happened.
func TestCreateProjectUnavailable(t *testing.T) {
	app := newCreateProjectApp(t, nil)
	_, err := app.CreateProject(t.Context(), "c_self", CreateProjectInput{Folders: []string{"/tmp/site"}})
	if apperror.As(err).StatusCode() != 503 {
		t.Fatalf("unavailable create = %v, want 503", err)
	}
	entries := app.Activity(ActivityFilter{Caller: "c_self", Limit: 1})
	if len(entries) != 1 || entries[0].Tool != "create_project" || entries[0].Target != "" || entries[0].Outcome != "error" {
		t.Fatalf("activity = %+v", entries)
	}
}
