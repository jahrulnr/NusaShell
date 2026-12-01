package browser

// Importing a profile from a browser installed on this host. The storage
// mechanics — finding the profiles, copying a Chromium profile, reading a
// Firefox cookie database — live in the profile repository. What is here is
// the browser knowledge that repository does not hold (which binary pairs with
// a browser), the import's sequence, and the translation of Firefox cookies
// into the CDP cookies the browser takes.

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/storage"
	"github.com/chromedp/chromedp"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// cookieBatch is how many cookies one storage.setCookies call carries.
const cookieBatch = 200

// chromiumBinaries pairs each Chromium-family browser with its executable on
// this host: PATH names first, then known install paths (darwin: absolute;
// windows: relative to the program folders).
var chromiumBinaries = map[string]struct {
	execs []string
	apps  map[string][]string
}{
	"chrome": {execs: []string{"google-chrome", "google-chrome-stable"}, apps: map[string][]string{
		"darwin":  {"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"},
		"windows": {"Google/Chrome/Application/chrome.exe"},
	}},
	"chrome-beta": {execs: []string{"google-chrome-beta"}},
	"chromium": {execs: []string{"chromium", "chromium-browser"}, apps: map[string][]string{
		"darwin":  {"/Applications/Chromium.app/Contents/MacOS/Chromium"},
		"windows": {"Chromium/Application/chrome.exe"},
	}},
	"brave": {execs: []string{"brave-browser", "brave"}, apps: map[string][]string{
		"darwin":  {"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser"},
		"windows": {"BraveSoftware/Brave-Browser/Application/brave.exe"},
	}},
	"edge": {execs: []string{"microsoft-edge", "microsoft-edge-stable"}, apps: map[string][]string{
		"darwin":  {"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"},
		"windows": {"Microsoft/Edge/Application/msedge.exe"},
	}},
	"vivaldi": {execs: []string{"vivaldi", "vivaldi-stable"}, apps: map[string][]string{
		"darwin":  {"/Applications/Vivaldi.app/Contents/MacOS/Vivaldi"},
		"windows": {"Vivaldi/Application/vivaldi.exe"},
	}},
	"opera": {execs: []string{"opera"}},
}

// chromiumBinary is the executable of a Chromium-family browser on this host,
// or "".
func chromiumBinary(key string) string {
	b, ok := chromiumBinaries[key]
	if !ok {
		return ""
	}
	for _, name := range b.execs {
		if p, err := lookPath(name); err == nil {
			return p
		}
	}
	for _, rel := range b.apps[runtime.GOOS] {
		if filepath.IsAbs(rel) {
			if isExecutableFile(rel) {
				return rel
			}
			continue
		}
		for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			if base := os.Getenv(env); base != "" {
				if p := filepath.Join(base, filepath.FromSlash(rel)); isExecutableFile(p) {
					return p
				}
			}
		}
	}
	return ""
}

// ImportSources lists the importable profiles on this host, each with the
// binary that pairs with its browser when one is installed.
func (m *Manager) ImportSources() []valueobject.BrowserImportSource {
	if m.opts.Settings == nil {
		return nil
	}
	out := m.opts.Settings.Sources()
	for i := range out {
		if out[i].Kind == "chromium" {
			out[i].Exec = chromiumBinary(out[i].Browser)
		}
	}
	return out
}

// Import creates the NusaShell profile req.Name from a source profile, or
// replaces it with Replace. The profile's browser is restarted first, so the
// copy never races a running process.
func (m *Manager) Import(ctx context.Context, req dservice.BrowserImportRequest) (dservice.BrowserImportResult, error) {
	if m.opts.Settings == nil {
		return dservice.BrowserImportResult{}, apperror.New(503, "browser profiles are not stored", nil)
	}
	if !valueobject.ValidBrowserProfileName(req.Name) {
		return dservice.BrowserImportResult{}, apperror.New(400, "a profile name is 1-32 lowercase letters, digits, - or _", nil)
	}
	if req.Kind == "chromium" && req.Profile == "" {
		req.Profile = "Default"
	}
	if err := m.opts.Settings.CheckSource(req.Kind, req.UserDataDir, req.Profile); err != nil {
		return dservice.BrowserImportResult{}, err
	}
	browser, label, detected := "custom", "browser", ""
	switch req.Kind {
	case "chromium":
		if req.Browser != "" {
			if _, ok := chromiumBinaries[req.Browser]; !ok {
				return dservice.BrowserImportResult{}, apperror.New(400, "unknown browser "+req.Browser, nil)
			}
			browser, label, detected = req.Browser, req.Browser, chromiumBinary(req.Browser)
		}
	case "firefox":
		browser, label = "firefox", "Firefox"
	}
	if req.Exec != "" {
		if !isExecutableFile(req.Exec) {
			return dservice.BrowserImportResult{}, apperror.New(400, "exec "+req.Exec+" is not an executable file", nil)
		}
		detected = req.Exec
	}
	exists, err := m.opts.Settings.Exists(req.Name)
	if err != nil {
		return dservice.BrowserImportResult{}, err
	}
	if exists && !req.Replace {
		return dservice.BrowserImportResult{}, apperror.New(409, "profile "+req.Name+" already exists: import with replace to overwrite it", nil)
	}
	settings, _, err := m.opts.Settings.Get(req.Name)
	if err != nil {
		return dservice.BrowserImportResult{}, apperror.New(503, "the profile "+req.Name+" settings could not be read", err)
	}
	running := m.opts.Settings.SourceRunning(req.Kind, req.UserDataDir)
	m.RestartProfile(req.Name)
	settings.Source = &valueobject.BrowserProfileSource{Kind: req.Kind, Browser: browser, UserDataDir: req.UserDataDir,
		Profile: req.Profile, ImportedAt: time.Now().UTC()}
	if detected != "" {
		settings.Exec = detected
	}
	var res dservice.BrowserImportResult
	if req.Kind == "chromium" {
		res, err = m.importChromium(ctx, req, exists, settings)
	} else {
		res, err = m.importFirefox(ctx, req, exists, settings)
	}
	if err != nil {
		return dservice.BrowserImportResult{}, err
	}
	if req.Kind == "chromium" && settings.Exec == "" {
		if browser == "custom" {
			res.Warnings = append(res.Warnings, "this profile opens with the browser found on this computer; if the folder came from another browser, its cookies may not decrypt — set this profile's browser binary")
		} else {
			res.Warnings = append(res.Warnings, "the "+label+" binary was not found: cookies it encrypted may not decrypt — set this profile's browser binary")
		}
	}
	if req.Kind == "chromium" && runtime.GOOS == "windows" {
		res.Warnings = append(res.Warnings, "Chrome 127+ binds cookies to the original browser on Windows; logins may not carry over")
	}
	if req.Kind == "firefox" {
		res.Warnings = append(res.Warnings, "only cookies came over from Firefox; sites that bind a session to the browser may ask to sign in again")
	}
	if running {
		res.Warnings = append(res.Warnings, label+" was open; this is a snapshot of that moment")
	}
	res.Profile = m.profileEntry(req.Name)
	return res, nil
}

// importChromium copies the source profile into the profile and stores its
// settings. On a failure after the copy, the copy is cleared.
func (m *Manager) importChromium(ctx context.Context, req dservice.BrowserImportRequest, exists bool, settings valueobject.BrowserProfileSettings) (dservice.BrowserImportResult, error) {
	if exists {
		if err := m.opts.Settings.Clear(req.Name); err != nil {
			return dservice.BrowserImportResult{}, apperror.New(500, "the profile could not be cleared for the import", err)
		}
	}
	copied, err := m.opts.Settings.CloneChromium(ctx, req.UserDataDir, req.Profile, req.Name)
	if err != nil {
		return dservice.BrowserImportResult{}, err
	}
	if err := m.opts.Settings.Put(req.Name, settings); err != nil {
		_ = m.opts.Settings.Clear(req.Name)
		return dservice.BrowserImportResult{}, apperror.New(500, "the import settings could not be stored", err)
	}
	return dservice.BrowserImportResult{CopiedBytes: copied}, nil
}

// importFirefox sets the cookies of a Firefox profile in a fresh profile, then
// stops its browser so Chrome flushes them to disk. Only cookies come across:
// the profile's browser is Chrome, which cannot read Firefox's storage.
func (m *Manager) importFirefox(ctx context.Context, req dservice.BrowserImportRequest, exists bool, settings valueobject.BrowserProfileSettings) (dservice.BrowserImportResult, error) {
	rows, err := m.opts.Settings.FirefoxCookies(ctx, req.UserDataDir)
	if err != nil {
		return dservice.BrowserImportResult{}, apperror.New(500, "the Firefox cookies could not be read: "+err.Error(), err)
	}
	var params []*network.CookieParam
	res := dservice.BrowserImportResult{}
	now := time.Now()
	for _, row := range rows {
		if c, ok := firefoxCookieParam(row, now); ok {
			params = append(params, c)
		} else {
			res.Skipped++
		}
	}
	if exists {
		if err := m.opts.Settings.Clear(req.Name); err != nil {
			return dservice.BrowserImportResult{}, apperror.New(500, "the profile could not be cleared for the import", err)
		}
	}
	if err := m.opts.Settings.Put(req.Name, settings); err != nil {
		return dservice.BrowserImportResult{}, apperror.New(500, "the import settings could not be stored", err)
	}
	p, err := m.launch(ctx, req.Name, settings)
	if err != nil {
		return dservice.BrowserImportResult{}, err
	}
	defer m.RestartProfile(req.Name)
	for start := 0; start < len(params); start += cookieBatch {
		end := min(start+cookieBatch, len(params))
		if err := setCookies(ctx, p.ctx, params[start:end]); err == nil {
			res.Cookies += end - start
			continue
		} else if ctx.Err() != nil {
			return dservice.BrowserImportResult{}, ctx.Err()
		}
		// One bad cookie must not drop its batch: retry the batch one by one.
		for _, c := range params[start:end] {
			if err := setCookies(ctx, p.ctx, []*network.CookieParam{c}); err != nil {
				res.Skipped++
				continue
			}
			res.Cookies++
		}
	}
	return res, nil
}

// setCookies sets cookies on the browser, bounded by callWait.
func setCookies(ctx context.Context, browserCtx context.Context, cookies []*network.CookieParam) error {
	c, cancel := context.WithTimeout(browserCtx, callWait)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	_, err := chromedp.CallBrowser(c, storage.SetCookies, storage.SetCookiesParams{Cookies: cookies})
	return err
}

// firefoxCookieParam maps one Firefox cookie to a CDP cookie. ok is false
// for a cookie that does not come across: a container or partitioned one, an
// expired one, or one without a name. Firefox stores expiry in seconds, or
// in milliseconds past 1e11.
func firefoxCookieParam(r valueobject.BrowserCookie, now time.Time) (*network.CookieParam, bool) {
	if r.Name == "" || r.OriginAttributes != "" {
		return nil, false
	}
	c := &network.CookieParam{Name: r.Name, Value: r.Value, Path: r.Path, Secure: r.Secure, HTTPOnly: r.HTTPOnly}
	if r.Expiry > 0 {
		exp := r.Expiry
		if exp > 1e11 {
			exp /= 1000
		}
		if time.Unix(exp, 0).Before(now) {
			return nil, false
		}
		c.Expires = cdp.TimeSinceEpoch(exp) // seconds since the epoch
	}
	switch r.SameSite {
	case 0:
		if r.Secure {
			c.SameSite = network.CookieSameSiteNone
		}
	case 1:
		c.SameSite = network.CookieSameSiteLax
	case 2:
		c.SameSite = network.CookieSameSiteStrict
	}
	if strings.HasPrefix(r.Host, ".") {
		c.Domain = r.Host
		return c, true
	}
	scheme := "http"
	if r.Secure {
		scheme = "https"
	}
	c.URL = (&url.URL{Scheme: scheme, Host: r.Host, Path: r.Path}).String()
	return c, true
}
