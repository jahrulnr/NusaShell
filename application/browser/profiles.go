package appbrowser

import (
	"context"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Profiles lists the browser profiles with their settings, the default one first.
// Under a live desktop lease running and tabs count the profile's native
// tabs across rooms, and notApplied reports the fields Electron cannot
// honor; without one the chromedp manager's answer passes through.
func (a *App) Profiles() []dservice.BrowserProfile {
	out := a.browser.Profiles()
	_, live := a.nativeLive()
	a.mu.Lock()
	defer a.mu.Unlock()
	roomsByProfile := map[string]map[string]bool{}
	for convID, r := range a.nativeRooms {
		for _, t := range r.tabs {
			p := nativeTabProfile(r, t.ID)
			if roomsByProfile[p] == nil {
				roomsByProfile[p] = map[string]bool{}
			}
			roomsByProfile[p][convID] = true
		}
	}
	for i := range out {
		p := &out[i]
		if p.NotApplied == nil {
			p.NotApplied = []string{}
		}
		if !live {
			continue
		}
		rooms := roomsByProfile[p.Name]
		p.Running = len(rooms) > 0
		p.Tabs = len(rooms)
		applied := a.nativeProfileApply[p.Name]
		notApplied := make([]string, 0, len(nativeNotAppliedStatic)+len(applied.NotApplied))
		notApplied = append(notApplied, nativeNotAppliedStatic...)
		p.NotApplied = append(notApplied, applied.NotApplied...)
	}
	return out
}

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
// use starts it with the profile's current settings. Under a live desktop
// lease the profile's native tabs close across rooms instead — a partition
// has no process to stop.
func (a *App) RestartProfile(name string) error {
	if !valueobject.ValidBrowserProfileName(name) {
		return apperror.New(400, "a profile name is 1-32 lowercase letters, digits, - or _", nil)
	}
	if nb, ok := a.nativeLive(); ok {
		a.nativeRestartProfile(name, nb)
		return nil
	}
	a.browser.RestartProfile(name)
	return nil
}

// DeleteProfile removes a profile's folder, its saved logins, and its
// address-bar history. Under a live desktop lease the profile's native
// tabs close and its partition storage clears first.
func (a *App) DeleteProfile(ctx context.Context, name string) error {
	// The guard runs before the native sweep: a refused name must not
	// already have wiped a live partition.
	if name == nativeDefaultProfile || !valueobject.ValidBrowserProfileName(name) {
		return apperror.New(400, "a profile name is 1-32 lowercase letters, digits, - or _, and default cannot be deleted", nil)
	}
	// The store's existence check answers its 404 before any native
	// sweep or clear: a name that was never stored is not a profile,
	// and wiping its partition first would skip the logins and history
	// forget below. This is the same check Settings.Delete makes.
	if a.profiles != nil {
		exists, err := a.profiles.Exists(name)
		if err != nil {
			return err
		}
		if !exists {
			return apperror.NewNotFoundError("browser profile "+name, nil)
		}
	}
	if nb, ok := a.nativeLive(); ok {
		a.nativeDeleteProfile(ctx, name, nb)
	}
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
func (a *App) ImportSources() ([]valueobject.BrowserImportSource, error) {
	if _, ok := a.nativeLive(); ok {
		return nil, errNativeImport
	}
	return a.browser.ImportSources(), nil
}

// Import creates or replaces a profile from a source browser profile.
func (a *App) Import(ctx context.Context, req dservice.BrowserImportRequest) (dservice.BrowserImportResult, error) {
	if _, ok := a.nativeLive(); ok {
		return dservice.BrowserImportResult{}, errNativeImport
	}
	return a.browser.Import(ctx, req)
}

// profileEntry is the listed profile with the name.
func (a *App) profileEntry(name string) dservice.BrowserProfile {
	for _, p := range a.Profiles() {
		if p.Name == name {
			return p
		}
	}
	return dservice.BrowserProfile{Name: name, NotApplied: []string{}}
}
