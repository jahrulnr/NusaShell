package appprovider

import (
	"context"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// CatalogModel is one model of a provider's catalog a thread can run on.
// Current marks the one new threads start on.
type CatalogModel struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Current bool   `json:"current"`
}

// ModelList is the catalog a caller can print for one provider. Known is
// false only when the stored record cannot be read: a record without models
// is a known catalog of nothing, and so is one whose credential does not
// resolve (Broken). DefaultID is the model new threads start on when they
// start on this provider, "" otherwise.
type ModelList struct {
	Known     bool
	Broken    bool
	Models    []CatalogModel
	DefaultID string
}

// UseThreadDefault sets where the provider and model new threads start on are
// read, on each call. It is set once at composition; without it no catalog
// has a current row.
func (app *ProviderApp) UseThreadDefault(fn func() (providerID, modelID string, err error)) {
	app.threadDefault = fn
}

// ModelList answers the models of one provider a thread can run on: the
// entries over the picker floor, in provider order. A default the list does
// not hold marks no row. A default that cannot be read is an error, never a
// provider without one.
func (app *ProviderApp) ModelList(ctx context.Context, id string) (ModelList, error) {
	info, err := app.Get(ctx, id)
	if err != nil {
		return ModelList{}, err
	}
	out := ModelList{Known: !info.Unreadable}
	if app.threadDefault != nil {
		provider, model, err := app.threadDefault()
		if err != nil {
			return ModelList{}, apperror.New(503, "the default model for threads cannot be read", err)
		}
		if provider == id {
			out.DefaultID = model
		}
	}
	if !out.Known {
		return out, nil
	}
	out.Broken = info.Broken
	for _, m := range info.ListedModels() {
		name := m.Name()
		if name == "" {
			name = m.ID()
		}
		out.Models = append(out.Models, CatalogModel{ID: m.ID(), Name: name, Current: m.ID() == out.DefaultID})
	}
	return out, nil
}
