package repository

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// BrowserProfiles stores the browser profile folders: each profile's settings
// and the browser data a profile folder holds. It also reads the profiles of
// browsers installed on this host, for import.
type BrowserProfiles interface {
	// Get returns a profile's settings; a profile without stored settings has zero settings and ok=false.
	Get(name string) (s valueobject.BrowserProfileSettings, ok bool, err error)
	Put(name string, s valueobject.BrowserProfileSettings) error
	// Names lists the profile folders that hold browser data ("Local State") or settings, any order, default excluded.
	Names() ([]string, error)
	// Exists reports whether name holds browser data or settings.
	Exists(name string) (bool, error)
	// Clear empties a profile folder but keeps its settings.
	Clear(name string) error
	// Delete removes a profile folder; a 404 apperror when it is absent.
	Delete(name string) error
	// Sources lists the Chromium-family and Firefox profiles installed on this host, Exec left empty; never one inside the profile root.
	Sources() []valueobject.BrowserImportSource
	// CheckSource validates that a source exists in the shape its kind needs (400 apperror with the specific reason otherwise; also 400 when it lies inside the profile root).
	CheckSource(kind, userDataDir, profile string) error
	// SourceRunning reports whether the source browser holds that source's profile open now.
	SourceRunning(kind, userDataDir string) bool
	// CloneChromium copies a Chromium profile into the named profile's folder as Default, with the rewritten Local State; it reports the bytes copied. On failure it clears what it copied (settings kept).
	CloneChromium(ctx context.Context, userDataDir, profile, name string) (int64, error)
	// FirefoxCookies reads a Firefox profile's cookies from a private copy of cookies.sqlite.
	FirefoxCookies(ctx context.Context, profileDir string) ([]valueobject.BrowserCookie, error)
}
