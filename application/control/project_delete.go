package appcontrol

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// DeleteProjectInput names the project to delete by id.
type DeleteProjectInput struct {
	ID string `json:"id"`
}

// DeleteProject deletes a project through the same use case the WebUI's
// DELETE route calls: the record goes, the folders and their files stay, and
// the project's threads are released. Only the resident conversation may
// call it.
func (a *App) DeleteProject(ctx context.Context, self string, in DeleteProjectInput) (result map[string]any, err error) {
	target := ""
	defer func(start time.Time) { a.note(self, "delete_project", target, start, err) }(time.Now())
	manages, err := a.ManagesThreads(ctx, self)
	if err != nil {
		return nil, err
	}
	if !manages {
		return nil, apperror.New(403, "only the resident conversation may delete projects", nil)
	}
	if err := valueobject.ValidID(in.ID); err != nil {
		return nil, apperror.New(400, "id must be a non-empty path-safe project id", err)
	}
	target = in.ID
	if a.projectWriter == nil {
		return nil, apperror.New(503, "project deletion is unavailable", nil)
	}
	released, err := a.projectWriter.Delete(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	if released == nil {
		released = []string{}
	}
	return map[string]any{"deleted": true, "id": in.ID, "released": released}, nil
}
