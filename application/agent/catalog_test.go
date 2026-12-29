package appagent

import (
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

var harnessIDPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Every entry must carry the whole contract the wizard renders: identity,
// an install command somewhere, the sign-in command, the documented ACP
// argv, the plan facts, and the documentation it was checked against on a
// real date.
func TestHarnessEntriesAreCompleteAndVerified(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range List() {
		if !harnessIDPattern.MatchString(e.ID) {
			t.Errorf("%q: id is not a slug", e.ID)
		}
		if seen[e.ID] {
			t.Errorf("%q: duplicate id", e.ID)
		}
		seen[e.ID] = true
		for name, v := range map[string]string{
			"Label": e.Label, "Login": e.Login, "FreeLabel": e.FreeLabel,
			"QuotaNote": e.QuotaNote, "TermsNote": e.TermsNote, "DocsURL": e.DocsURL,
		} {
			if v == "" {
				t.Errorf("%s.%s is empty", e.ID, name)
			}
		}
		if len(e.ACPArgs) == 0 {
			t.Errorf("%s.ACPArgs is empty", e.ID)
		}
		if _, err := time.Parse("2006-01-02", e.VerifiedAt); err != nil {
			t.Errorf("%s.VerifiedAt %q does not parse as YYYY-MM-DD: %v", e.ID, e.VerifiedAt, err)
		}
		u, err := url.Parse(e.DocsURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			t.Errorf("%s.DocsURL %q is not an absolute http(s) URL", e.ID, e.DocsURL)
		}
		for platform, command := range map[string]string{
			"darwin": e.Install.Darwin, "linux": e.Install.Linux, "windows": e.Install.Windows,
		} {
			if command == "" {
				t.Errorf("%s.Install.%s is empty", e.ID, platform)
			}
		}
	}
}

// The install data is what NusaShell runs when the owner presses Install:
// every platform has a command, no command is a bare URL, and the Windows
// command is a native line — curl | bash needs bash, which native Windows
// does not ship. The vendor texts themselves are pinned: a changed
// installer URL or flag must be a deliberate edit here, not drift.
func TestInstallCommandsMatchTodaysEntries(t *testing.T) {
	for _, e := range List() {
		for platform, command := range map[string]string{
			"darwin": e.Install.Darwin, "linux": e.Install.Linux, "windows": e.Install.Windows,
		} {
			if strings.HasPrefix(command, "http") {
				t.Errorf("%s.Install.%s = %q is a URL, not a runnable command", e.ID, platform, command)
			}
		}
		windows := e.Install.Windows
		for _, mark := range []string{"| bash", "curl -fsSL"} {
			if strings.Contains(windows, mark) {
				t.Errorf("%s.Install.windows %q is not a native Windows line — use the vendor's PowerShell or download step", e.ID, windows)
			}
		}
	}

	byID := map[string]HarnessEntry{}
	for _, e := range List() {
		byID[e.ID] = e
	}
	agy := byID["agy"]
	for _, platform := range []string{"darwin", "linux"} {
		if got := agy.Install.For(platform); got != "curl -fsSL https://antigravity.google/cli/install.sh | bash" {
			t.Errorf("agy Install.%s = %q", platform, got)
		}
	}
	if got := agy.Install.Windows; got != "irm https://antigravity.google/cli/install.ps1 | iex" {
		t.Errorf("agy Install.windows = %q", got)
	}

	oc := byID["opencode"]
	for _, platform := range []string{"darwin", "linux"} {
		if got := oc.Install.For(platform); got != "curl -fsSL https://opencode.ai/v2/install | bash" {
			t.Errorf("opencode Install.%s = %q", platform, got)
		}
	}
	if !strings.Contains(oc.Install.Windows, "opencode-windows-$arch.zip") {
		t.Errorf("opencode Install.windows = %q, want the published Windows zip URL", oc.Install.Windows)
	}

	kiro := byID["kiro"]
	for _, platform := range []string{"darwin", "linux"} {
		if got := kiro.Install.For(platform); got != "curl -fsSL https://cli.kiro.dev/install | bash" {
			t.Errorf("kiro Install.%s = %q", platform, got)
		}
	}
	if got := kiro.Install.Windows; got != "irm https://cli.kiro.dev/install.ps1 | iex" {
		t.Errorf("kiro Install.windows = %q", got)
	}
}

// For folds every platform key that is not darwin or windows into linux,
// the same folding PlatformOf applies.
func TestInstallCommandsFor(t *testing.T) {
	c := InstallCommands{Darwin: "d", Linux: "l", Windows: "w"}
	for platform, want := range map[string]string{
		"darwin": "d", "windows": "w", "linux": "l", "freebsd": "l", "": "l",
	} {
		if got := c.For(platform); got != want {
			t.Errorf("For(%q) = %q, want %q", platform, got, want)
		}
	}
	if got := (InstallCommands{}).For("linux"); got != "" {
		t.Errorf("empty InstallCommands.For = %q, want empty", got)
	}
}

// List builds fresh entries per call: a caller editing its answer — an
// install command, an argv — cannot reach the next answer.
func TestListReturnsFreshEntries(t *testing.T) {
	first := List()
	if len(first) == 0 {
		t.Fatal("catalog is empty")
	}
	first[0].Install.Linux = "mutated"
	first[0].ACPArgs[0] = "mutated"
	again := List()
	if again[0].Install.Linux == "mutated" || again[0].ACPArgs[0] == "mutated" {
		t.Fatalf("List shares slice storage with its caller: %+v", again[0])
	}
}

func TestGetFindsEveryEntry(t *testing.T) {
	for _, e := range List() {
		got, ok := Get(e.ID)
		if !ok || got.ID != e.ID || got.Label != e.Label {
			t.Fatalf("Get(%q) = %+v, %v", e.ID, got, ok)
		}
	}
	if _, ok := Get("nope"); ok {
		t.Fatal(`Get("nope") found an entry`)
	}
}

// PlatformOf knows three install keys — the catalog's platforms — and folds
// every other Go OS into linux, because the vendor lines there are POSIX
// shell and a fourth key would never be read.
func TestPlatformOfMapsGoOSToInstallKeys(t *testing.T) {
	for goos, want := range map[string]string{
		"darwin":  "darwin",
		"windows": "windows",
		"linux":   "linux",
		"freebsd": "linux",
	} {
		if got := PlatformOf(goos); got != want {
			t.Errorf("PlatformOf(%q) = %q, want %q", goos, got, want)
		}
	}
}

// Catalog carries the platform of the machine running the server — the
// install target — alongside the entries; a test can answer as another
// platform through WithHostOS.
func TestCatalogAnswersThisHostsPlatform(t *testing.T) {
	cat := New(nil, nil, nil, nil).Catalog()
	if cat.HostPlatform != PlatformOf(runtime.GOOS) {
		t.Fatalf("HostPlatform = %q, want %q", cat.HostPlatform, PlatformOf(runtime.GOOS))
	}
	if len(cat.Entries) != len(List()) {
		t.Fatalf("entries = %d, want %d", len(cat.Entries), len(List()))
	}
	win := New(nil, nil, nil, nil, WithHostOS("windows")).Catalog()
	if win.HostPlatform != "windows" {
		t.Fatalf("WithHostOS(windows) HostPlatform = %q", win.HostPlatform)
	}
	// InstallCommand follows the answered platform, not the process's.
	for _, e := range win.Entries {
		if e.InstallCommand != e.Install.Windows {
			t.Errorf("%s InstallCommand = %q, want the windows command %q", e.ID, e.InstallCommand, e.Install.Windows)
		}
		if e.InstallCommand == "" {
			t.Errorf("%s InstallCommand is empty on windows", e.ID)
		}
	}
	for _, e := range cat.Entries {
		if e.InstallCommand != e.Install.For(PlatformOf(runtime.GOOS)) {
			t.Errorf("%s InstallCommand = %q, want this host's command", e.ID, e.InstallCommand)
		}
	}
}
