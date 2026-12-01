package appbrowser

import (
	"context"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Profiles lists the browser profiles with their settings, the default one first.
func (a *App) Profiles() []dservice.BrowserProfile { return a.browser.Profiles() }

// SaveProfile replaces a profile's settings and returns the profile as listed.
// The import record (Source) is kept from the stored settings: a client cannot
// set it. The settings apply when the profile's browser next starts; a
// running browser keeps its launch flags until RestartProfile.
func (a *App) SaveProfile(ctx context.Context, name string, s valueobject.BrowserProfileSettings) (dservice.BrowserProfile, error) {
	if a.profiles == nil {
		return dservice.BrowserProfile{}, apperror.New(503, "browser profile settings are not stored", nil)
	}
	if !valueobject.ValidBrowserProfileName(name) {
		return dservice.BrowserProfile{}, apperror.New(400, "a profile name is 1-32 lowercase letters, digits, - or _", nil)
	}
	if err := s.Validate(); err != nil {
		return dservice.BrowserProfile{}, apperror.New(400, err.Error(), err)
	}
	old, _, err := a.profiles.Get(name)
	if err != nil {
		return dservice.BrowserProfile{}, err
	}
	s.Source = old.Source
	if err := a.profiles.Put(name, s); err != nil {
		return dservice.BrowserProfile{}, err
	}
	return a.profileEntry(name), nil
}

// RestartProfile closes the profile's tabs and stops its browser; the next
// use starts it with the profile's current settings.
func (a *App) RestartProfile(name string) error {
	if !valueobject.ValidBrowserProfileName(name) {
		return apperror.New(400, "a profile name is 1-32 lowercase letters, digits, - or _", nil)
	}
	a.browser.RestartProfile(name)
	return nil
}

// DeleteProfile removes a profile's folder, its saved logins, and its
// address-bar history.
func (a *App) DeleteProfile(ctx context.Context, name string) error {
	if err := a.browser.DeleteProfile(name); err != nil {
		return err
	}
	if a.logins == nil {
		return nil
	}
	saved, err := a.logins.List(ctx, name)
	if err != nil {
		return err
	}
	for _, l := range saved {
		if err := a.logins.Delete(ctx, l.ID()); err != nil {
			return err
		}
	}
	if a.history != nil {
		return a.history.DeleteProfile(ctx, name)
	}
	return nil
}

// ImportSources lists the browser profiles on this host that can be imported.
func (a *App) ImportSources() []valueobject.BrowserImportSource { return a.browser.ImportSources() }

// Import creates or replaces a profile from a source browser profile.
func (a *App) Import(ctx context.Context, req dservice.BrowserImportRequest) (dservice.BrowserImportResult, error) {
	return a.browser.Import(ctx, req)
}

// profileEntry is the listed profile with the name.
func (a *App) profileEntry(name string) dservice.BrowserProfile {
	for _, p := range a.browser.Profiles() {
		if p.Name == name {
			return p
		}
	}
	return dservice.BrowserProfile{Name: name}
}
