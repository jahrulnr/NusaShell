package repobrowserprofile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// chromiumBrowser is a Chromium-family browser whose User Data folders can be
// imported from.
type chromiumBrowser struct {
	key   string
	label string
	// dirs are the User Data folders per GOOS, relative to the home folder
	// (windows: to %LOCALAPPDATA%), with "/" separators.
	dirs map[string][]string
}

var chromiumBrowsers = []chromiumBrowser{
	{key: "chrome", label: "Chrome", dirs: map[string][]string{
		"linux":   {".config/google-chrome", ".var/app/com.google.Chrome/config/google-chrome"},
		"darwin":  {"Library/Application Support/Google/Chrome"},
		"windows": {"Google/Chrome/User Data"},
	}},
	{key: "chrome-beta", label: "Chrome Beta", dirs: map[string][]string{"linux": {".config/google-chrome-beta"}}},
	{key: "chromium", label: "Chromium", dirs: map[string][]string{
		"linux":   {".config/chromium", "snap/chromium/common/chromium"},
		"darwin":  {"Library/Application Support/Chromium"},
		"windows": {"Chromium/User Data"},
	}},
	{key: "brave", label: "Brave", dirs: map[string][]string{
		"linux":   {".config/BraveSoftware/Brave-Browser", ".var/app/com.brave.Browser/config/BraveSoftware/Brave-Browser"},
		"darwin":  {"Library/Application Support/BraveSoftware/Brave-Browser"},
		"windows": {"BraveSoftware/Brave-Browser/User Data"},
	}},
	{key: "edge", label: "Edge", dirs: map[string][]string{
		"linux":   {".config/microsoft-edge"},
		"darwin":  {"Library/Application Support/Microsoft Edge"},
		"windows": {"Microsoft/Edge/User Data"},
	}},
	{key: "vivaldi", label: "Vivaldi", dirs: map[string][]string{
		"linux":   {".config/vivaldi"},
		"darwin":  {"Library/Application Support/Vivaldi"},
		"windows": {"Vivaldi/User Data"},
	}},
	{key: "opera", label: "Opera", dirs: map[string][]string{"linux": {".config/opera"}}},
}

// userDataDirs are the browser's User Data folders on this host.
func (b chromiumBrowser) userDataDirs() []string {
	base, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		base = os.Getenv("LOCALAPPDATA")
	}
	var out []string
	for _, rel := range b.dirs[runtime.GOOS] {
		if base != "" {
			out = append(out, filepath.Join(base, filepath.FromSlash(rel)))
		}
	}
	return out
}

// firefoxRoots are the folders Firefox keeps profiles.ini in.
func firefoxRoots() []string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		if base := os.Getenv("APPDATA"); base != "" {
			return []string{filepath.Join(base, "Mozilla", "Firefox")}
		}
		return nil
	case "darwin":
		return []string{filepath.Join(home, "Library", "Application Support", "Firefox")}
	default:
		return []string{
			filepath.Join(home, ".mozilla", "firefox"),
			filepath.Join(home, "snap", "firefox", "common", ".mozilla", "firefox"),
			filepath.Join(home, ".var", "app", "org.mozilla.firefox", ".mozilla", "firefox"),
		}
	}
}

// chromiumLock is the singleton lock Chrome keeps in its User Data folder.
func chromiumLock() string {
	if runtime.GOOS == "windows" {
		return "lockfile"
	}
	return "SingletonLock"
}

// lockExists reports a lock entry, a symlink included.
func lockExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// Sources lists the profiles of the browsers installed on this host, sorted
// by browser then label. Nothing under the profile root is listed.
func (r *Repository) Sources() []valueobject.BrowserImportSource {
	var out []valueobject.BrowserImportSource
	for _, b := range chromiumBrowsers {
		for _, dir := range b.userDataDirs() {
			out = append(out, r.chromiumSources(b, dir)...)
		}
	}
	for _, root := range firefoxRoots() {
		out = append(out, r.firefoxSources(root)...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Browser != out[j].Browser {
			return out[i].Browser < out[j].Browser
		}
		return out[i].Label < out[j].Label
	})
	return out
}

// chromiumSources lists the profiles of one User Data folder, from its Local
// State's info_cache.
func (r *Repository) chromiumSources(b chromiumBrowser, dir string) []valueobject.BrowserImportSource {
	if r.inRoot(dir) {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, "Local State"))
	if err != nil {
		return nil
	}
	var ls struct {
		Profile struct {
			InfoCache map[string]struct {
				Name     string `json:"name"`
				UserName string `json:"user_name"`
			} `json:"info_cache"`
		} `json:"profile"`
	}
	if err := json.Unmarshal(raw, &ls); err != nil {
		return nil
	}
	running := lockExists(filepath.Join(dir, chromiumLock()))
	var out []valueobject.BrowserImportSource
	for key, info := range ls.Profile.InfoCache {
		if fi, err := os.Stat(filepath.Join(dir, key)); err != nil || !fi.IsDir() {
			continue
		}
		name := info.Name
		if name == "" {
			name = key
		}
		label := b.label + " — " + name
		if info.UserName != "" {
			label += " (" + info.UserName + ")"
		}
		out = append(out, valueobject.BrowserImportSource{Kind: "chromium", Browser: b.key, Label: label,
			UserDataDir: dir, Profile: key, Running: running})
	}
	return out
}

// firefoxSources lists the profiles in one profiles.ini that hold cookies.
func (r *Repository) firefoxSources(root string) []valueobject.BrowserImportSource {
	raw, err := os.ReadFile(filepath.Join(root, "profiles.ini"))
	if err != nil {
		return nil
	}
	var out []valueobject.BrowserImportSource
	for _, p := range parseProfilesINI(string(raw)) {
		dir := p.path
		if p.relative {
			dir = filepath.Join(root, filepath.FromSlash(p.path))
		}
		if r.inRoot(dir) {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "cookies.sqlite")); err != nil {
			continue
		}
		name := p.name
		if name == "" {
			name = filepath.Base(dir)
		}
		running := lockExists(filepath.Join(dir, "lock")) || lockExists(filepath.Join(dir, "parent.lock"))
		out = append(out, valueobject.BrowserImportSource{Kind: "firefox", Browser: "firefox", Label: "Firefox — " + name,
			UserDataDir: dir, Running: running})
	}
	return out
}

type firefoxIniProfile struct {
	name     string
	path     string
	relative bool
}

// parseProfilesINI reads the [Profile…] sections of a profiles.ini.
func parseProfilesINI(text string) []firefoxIniProfile {
	var out []firefoxIniProfile
	var cur *firefoxIniProfile
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "["):
			cur = nil
			if strings.HasPrefix(line, "[Profile") {
				out = append(out, firefoxIniProfile{})
				cur = &out[len(out)-1]
			}
		case cur == nil:
		case strings.HasPrefix(line, "Name="):
			cur.name = strings.TrimPrefix(line, "Name=")
		case strings.HasPrefix(line, "Path="):
			cur.path = strings.TrimPrefix(line, "Path=")
		case strings.HasPrefix(line, "IsRelative="):
			cur.relative = strings.TrimPrefix(line, "IsRelative=") == "1"
		}
	}
	return slices.DeleteFunc(out, func(p firefoxIniProfile) bool { return p.path == "" })
}

// inRoot reports whether p is the profile root or inside it: an import never
// reads from, or writes into, its own profiles.
func (r *Repository) inRoot(p string) bool {
	root, ok := r.root()
	if !ok {
		return false
	}
	target, err := filepath.Abs(p)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return true // another volume: refuse rather than guess
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// CheckSource validates an import source: its folder, and the shape its kind
// needs. The errors name the reason; an import from the profile root is refused.
func (r *Repository) CheckSource(kind, userDataDir, profile string) error {
	if kind != "chromium" && kind != "firefox" {
		return apperror.New(400, "kind must be chromium or firefox", nil)
	}
	if !filepath.IsAbs(userDataDir) {
		return apperror.New(400, "userDataDir must be an absolute path", nil)
	}
	if r.inRoot(userDataDir) {
		return apperror.New(400, "a NusaShell profile cannot be imported from its own profile folder", nil)
	}
	if info, err := os.Stat(userDataDir); err != nil || !info.IsDir() {
		return apperror.New(400, "userDataDir "+userDataDir+" is not a folder", err)
	}
	if kind == "firefox" {
		if _, err := os.Stat(filepath.Join(userDataDir, "cookies.sqlite")); err != nil {
			return apperror.New(400, "the Firefox profile has no cookies.sqlite", err)
		}
		return nil
	}
	if _, err := os.Stat(filepath.Join(userDataDir, "Local State")); err != nil {
		return apperror.New(400, "userDataDir has no Local State: not a Chromium User Data folder", err)
	}
	name, err := sourceName(profile)
	if err != nil {
		return err
	}
	if info, err := os.Stat(filepath.Join(userDataDir, name)); err != nil || !info.IsDir() {
		return apperror.New(400, "profile "+name+" is not in "+userDataDir, err)
	}
	return nil
}

// SourceRunning reports whether the source browser holds the profile open.
func (r *Repository) SourceRunning(kind, userDataDir string) bool {
	if kind == "firefox" {
		return lockExists(filepath.Join(userDataDir, "lock")) || lockExists(filepath.Join(userDataDir, "parent.lock"))
	}
	return lockExists(filepath.Join(userDataDir, chromiumLock()))
}
