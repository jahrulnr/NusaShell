package valueobject

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// BrowserHeaderOp changes one header of a request, or of the response when
// Response is set. Names match case-insensitively.
type BrowserHeaderOp struct {
	Op       string `json:"op"` // set | add | remove
	Name     string `json:"name"`
	Value    string `json:"value,omitempty"` // ignored by remove
	Response bool   `json:"response,omitempty"`
}

// BrowserHeaderRule is a profile's standing header change.
type BrowserHeaderRule struct {
	BrowserHeaderOp
	Pattern  string `json:"pattern,omitempty"` // URL glob as in routes (** * ?); "" matches every URL
	Disabled bool   `json:"disabled,omitempty"`
}

// BrowserProfileSource records where an imported profile came from.
type BrowserProfileSource struct {
	Kind        string    `json:"kind"`              // chromium | firefox
	Browser     string    `json:"browser"`           // chrome, chrome-beta, chromium, brave, edge, vivaldi, opera, firefox, custom
	UserDataDir string    `json:"userDataDir"`       // chromium: the "User Data" folder; firefox: the profile folder
	Profile     string    `json:"profile,omitempty"` // chromium profile folder (Default, "Profile 1")
	ImportedAt  time.Time `json:"importedAt"`
}

// BrowserProfileSettings is how one browser profile launches and presents itself.
type BrowserProfileSettings struct {
	Exec       string                `json:"exec,omitempty"`       // binary for this profile; "" = browser.exec / auto-detect
	Window     bool                  `json:"window,omitempty"`     // visible window instead of headless (needs a display)
	UserAgent  string                `json:"userAgent,omitempty"`  // "" = the browser's own UA with "HeadlessChrome" replaced by "Chrome"
	Locale     string                `json:"locale,omitempty"`     // BCP 47, e.g. id-ID
	Timezone   string                `json:"timezone,omitempty"`   // IANA, e.g. Asia/Jakarta
	Proxy      string                `json:"proxy,omitempty"`      // --proxy-server value
	Extensions []string              `json:"extensions,omitempty"` // absolute paths of unpacked extensions
	Args       []string              `json:"args,omitempty"`       // extra Chrome switches, each "--name" or "--name=value"
	Headers    []BrowserHeaderRule   `json:"headers,omitempty"`
	Source     *BrowserProfileSource `json:"source,omitempty"` // set by import only
}

const (
	maxBrowserHeaderRules   = 64
	maxBrowserHeaderValue   = 8 << 10
	maxBrowserPatternLength = 4 << 10
	maxBrowserProfileText   = 1 << 10
)

var (
	browserProfileName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	// browserHeaderName is the RFC 7230 field-name token set.
	browserHeaderName = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")
	browserLocale     = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)
	browserTimezone   = regexp.MustCompile(`^[A-Za-z_]+(/[A-Za-z0-9_+-]+)*$`)
	browserWhitespace = regexp.MustCompile(`\s`)
)

// ValidBrowserProfileName reports whether name is a profile folder name:
// 1-32 lowercase letters, digits, "-" or "_".
func ValidBrowserProfileName(name string) bool { return browserProfileName.MatchString(name) }

// reservedBrowserArgs are switches NusaShell sets itself; each names the
// settings field that owns it instead.
var reservedBrowserArgs = map[string]string{
	"remote-debugging-port":     "owned by NusaShell (the browser's DevTools channel)",
	"remote-debugging-pipe":     "owned by NusaShell (the browser's DevTools channel)",
	"remote-debugging-address":  "owned by NusaShell (the browser's DevTools channel)",
	"user-data-dir":             "owned by NusaShell (the profile folder is set by the profile itself)",
	"profile-directory":         "owned by NusaShell (set by the import's profile folder)",
	"headless":                  "owned by NusaShell (set window to show a window instead)",
	"load-extension":            "use the extensions field",
	"disable-extensions-except": "use the extensions field",
	"proxy-server":              "use the proxy field",
	"lang":                      "use the locale field",
}

// ValidateBrowserHeaderOp checks one header change: a known op, a token
// name, and a value that cannot break the header block.
func ValidateBrowserHeaderOp(op BrowserHeaderOp) error {
	switch op.Op {
	case "set", "add", "remove":
	default:
		return fmt.Errorf("header op must be set, add, or remove, not %q", op.Op)
	}
	if !browserHeaderName.MatchString(op.Name) {
		return fmt.Errorf("header name %q is not a valid HTTP token", op.Name)
	}
	if len(op.Value) > maxBrowserHeaderValue {
		return fmt.Errorf("header %s value is longer than %d bytes", op.Name, maxBrowserHeaderValue)
	}
	if strings.ContainsAny(op.Value, "\r\n\x00") {
		return fmt.Errorf("header %s value contains a line break or NUL", op.Name)
	}
	return nil
}

// Validate checks the settings a profile launches with. The error names the
// field at fault; callers present it as a bad request.
func (s BrowserProfileSettings) Validate() error {
	if len(s.Headers) > maxBrowserHeaderRules {
		return fmt.Errorf("at most %d header rules per profile", maxBrowserHeaderRules)
	}
	for i, h := range s.Headers {
		if err := ValidateBrowserHeaderOp(h.BrowserHeaderOp); err != nil {
			return fmt.Errorf("headers[%d]: %w", i, err)
		}
		if len(h.Pattern) > maxBrowserPatternLength {
			return fmt.Errorf("headers[%d]: pattern is longer than %d bytes", i, maxBrowserPatternLength)
		}
		if h.Pattern != "" {
			if _, err := GlobURL(h.Pattern, false); err != nil {
				return fmt.Errorf("headers[%d]: invalid pattern: %w", i, err)
			}
		}
	}
	for _, arg := range s.Args {
		if err := validateBrowserArg(arg); err != nil {
			return err
		}
	}
	for _, ext := range s.Extensions {
		if !filepath.IsAbs(ext) {
			return fmt.Errorf("extension %q must be an absolute path", ext)
		}
	}
	if s.Locale != "" && !browserLocale.MatchString(s.Locale) {
		return fmt.Errorf("locale %q must be a BCP 47 tag such as id-ID", s.Locale)
	}
	if s.Timezone != "" && !browserTimezone.MatchString(s.Timezone) {
		return fmt.Errorf("timezone %q must be an IANA name such as Asia/Jakarta", s.Timezone)
	}
	if len(s.Proxy) > maxBrowserProfileText || browserWhitespace.MatchString(s.Proxy) {
		return errors.New("proxy must be at most 1 KiB and contain no browserWhitespace")
	}
	if len(s.UserAgent) > maxBrowserProfileText || strings.ContainsAny(s.UserAgent, "\r\n") {
		return errors.New("userAgent must be at most 1 KiB and contain no line break")
	}
	return nil
}

func validateBrowserArg(arg string) error {
	if !strings.HasPrefix(arg, "--") {
		return fmt.Errorf("arg %q must start with --", arg)
	}
	name, _, _ := strings.Cut(arg, "=")
	if name == "--" || browserWhitespace.MatchString(name) {
		return fmt.Errorf("arg %q is not a switch", arg)
	}
	if why, ok := reservedBrowserArgs[strings.TrimPrefix(name, "--")]; ok {
		return fmt.Errorf("arg %s is %s", name, why)
	}
	return nil
}

// BrowserImportSource is one profile of a browser installed on this host.
type BrowserImportSource struct {
	Kind        string `json:"kind"`    // chromium | firefox
	Browser     string `json:"browser"` // chrome, chrome-beta, chromium, brave, edge, vivaldi, opera, firefox
	Label       string `json:"label"`   // human name, e.g. "Brave — Work (a@b.c)"
	UserDataDir string `json:"userDataDir"`
	Profile     string `json:"profile,omitempty"`
	Exec        string `json:"exec,omitempty"` // that browser's binary when found here
	Running     bool   `json:"running"`        // the source browser has it open; import still takes a snapshot
}

// BrowserCookie is one Firefox cookie as its cookies.sqlite row stores it,
// before any translation into a browser protocol.
type BrowserCookie struct {
	Name             string
	Value            string
	Host             string
	Path             string
	Expiry           int64 // as stored: seconds, or milliseconds past 1e11; 0 for a session cookie
	Secure           bool
	HTTPOnly         bool
	SameSite         int // Firefox's code: 0 none, 1 lax, 2 strict
	OriginAttributes string
}
