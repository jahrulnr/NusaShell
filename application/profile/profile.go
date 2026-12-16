// Package appprofile reads and edits the owner's profile: user.md, who the
// owner is, and soul.md, the assistant they want. Every thread reads it as
// context; only the owner changes it.
package appprofile

import (
	"context"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// View is what the owner sees: both files as written, where they live, and
// the limit.
type View struct {
	User string `json:"user"`
	Soul string `json:"soul"`
	// Dir is the folder holding user.md and soul.md, for editing by hand.
	Dir string `json:"dir"`
	// Clipped names the files longer than MaxBytes: threads read only their
	// head, and User and Soul still carry the whole text.
	Clipped  []string `json:"clipped"`
	MaxBytes int      `json:"maxBytes"`
}

// Edit changes the files given; an absent one is not touched, "" empties it.
type Edit struct {
	User *string `json:"user"`
	Soul *string `json:"soul"`
}

// App is the use case.
type App struct {
	store drepo.OwnerProfile
	dir   string
}

// New serves the profile kept by store in dir.
func New(store drepo.OwnerProfile, dir string) *App { return &App{store: store, dir: dir} }

// Get answers the profile as the files hold it.
func (a *App) Get(ctx context.Context) (View, error) {
	user, soul, err := a.store.Read(ctx)
	if err != nil {
		return View{}, err
	}
	clipped := valueobject.ClipOwnerProfile(user, soul).Clipped
	if clipped == nil {
		clipped = []string{}
	}
	return View{User: strings.TrimSpace(user), Soul: strings.TrimSpace(soul), Dir: a.dir,
		Clipped: clipped, MaxBytes: valueobject.OwnerProfileMaxBytes}, nil
}

// Update writes the files the edit names and answers the stored profile.
// Every named file is checked before any is written, so a refused edit
// changes nothing; a file whose text is already the edit's is not rewritten.
// Each write replaces one whole file, so concurrent edits of different files
// both stand.
func (a *App) Update(ctx context.Context, e Edit) (View, error) {
	type change struct{ name, text string }
	var changes []change
	for _, f := range []struct {
		name string
		text *string
	}{{valueobject.OwnerUserFile, e.User}, {valueobject.OwnerSoulFile, e.Soul}} {
		if f.text == nil {
			continue
		}
		text, err := valueobject.NewOwnerProfileFile(f.name, *f.text)
		if err != nil {
			return View{}, apperror.New(400, err.Error(), nil)
		}
		changes = append(changes, change{f.name, text})
	}
	if len(changes) > 0 {
		user, soul, err := a.store.Read(ctx)
		if err != nil {
			return View{}, err
		}
		current := map[string]string{valueobject.OwnerUserFile: strings.TrimSpace(user), valueobject.OwnerSoulFile: strings.TrimSpace(soul)}
		for _, c := range changes {
			if current[c.name] == c.text {
				continue
			}
			if err := a.store.Write(ctx, c.name, c.text); err != nil {
				return View{}, err
			}
		}
	}
	return a.Get(ctx)
}

// Append adds text as a new paragraph at the end of one profile file —
// the promote path for a learned line. The merged file is checked against
// the 8 KB limit first (413), then written only while the file still
// holds what the append was built on (409 when it moved).
func (a *App) Append(ctx context.Context, name, text string) (View, error) {
	if name != valueobject.OwnerUserFile && name != valueobject.OwnerSoulFile {
		return View{}, apperror.New(400, name+" is not a profile file", nil)
	}
	user, soul, err := a.store.Read(ctx)
	if err != nil {
		return View{}, err
	}
	current := user
	if name == valueobject.OwnerSoulFile {
		current = soul
	}
	merged := strings.TrimSpace(current)
	if merged != "" {
		merged += "\n\n"
	}
	merged += strings.TrimSpace(text)
	if _, err := valueobject.NewOwnerProfileFile(name, merged); err != nil {
		return View{}, apperror.New(413, name+" is full. Shorten it, then move the line again.", nil)
	}
	ok, err := a.store.WriteIfUnchanged(ctx, name, current, merged)
	if err != nil {
		return View{}, err
	}
	if !ok {
		return View{}, apperror.New(409, "The profile changed while you moved this line. Try again.", nil)
	}
	return a.Get(ctx)
}
