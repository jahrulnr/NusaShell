package appcontrol

import (
	"context"
	"path/filepath"
	"time"

	appproject "github.com/jahrulnr/nusashell/application/project"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// EditProjectInput changes the name and/or working folders of a project.
type EditProjectInput struct {
	ID      string    `json:"id"`
	Name    *string   `json:"name"`
	Folders *[]string `json:"folders"`
}

// EditProject edits a shared project binding on behalf of the resident room.
func (a *App) EditProject(ctx context.Context, self string, in EditProjectInput) (out appproject.View, err error) {
	target := ""
	defer func(start time.Time) { a.note(self, "edit_project", target, start, err) }(time.Now())
	manages, err := a.ManagesThreads(ctx, self)
	if err != nil {
		return appproject.View{}, err
	}
	if !manages {
		return appproject.View{}, apperror.New(403, "only the resident conversation may edit projects", nil)
	}
	if err := valueobject.ValidID(in.ID); err != nil {
		return appproject.View{}, apperror.New(400, "id must be a non-empty path-safe project id", err)
	}
	target = in.ID
	if in.Folders != nil {
		for _, folder := range *in.Folders {
			if !filepath.IsAbs(folder) {
				return appproject.View{}, apperror.New(400, "project folders must be absolute paths", nil)
			}
		}
	}
	if a.projectWriter == nil {
		return appproject.View{}, apperror.New(503, "project editing is unavailable", nil)
	}
	return a.projectWriter.Edit(ctx, in.ID, appproject.EditPatch{Name: in.Name, Folders: in.Folders})
}
