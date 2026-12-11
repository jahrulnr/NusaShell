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
// binaries to look for, an install line somewhere, the sign-in command, the
// documented ACP argv, the plan facts, and the documentation it was checked
// against on a real date.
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
		if len(e.Binaries) == 0 {
			t.Errorf("%s.Binaries is empty", e.ID)
		}
		for _, b := range e.Binaries {
			if b == "" {
				t.Errorf("%s.Binaries holds an empty name", e.ID)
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
		for platform, step := range map[string]InstallStep{
			"darwin": e.Install.Darwin, "linux": e.Install.Linux, "windows": e.Install.Windows,
		} {
			if step.Text == "" {
				t.Errorf("%s.Install.%s.Text is empty", e.ID, platform)
				continue
			}
			switch step.Kind {
			case InstallDownload:
				u, err := url.Parse(step.Text)
				if err != nil || !u.IsAbs() || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
					t.Errorf("%s.Install.%s is a download but %q is not an absolute http(s) URL", e.ID, platform, step.Text)
				}
			case InstallCommand:
				if strings.HasPrefix(step.Text, "http://") || strings.HasPrefix(step.Text, "https://") {
					t.Errorf("%s.Install.%s is a command but %q is a URL — a download page is not a copyable command", e.ID, platform, step.Text)
				}
			default:
				t.Errorf("%s.Install.%s.Kind %q is neither %q nor %q", e.ID, platform, step.Kind, InstallCommand, InstallDownload)
			}
		}
	}
}

// The kind lock: today's data hands the owner a download page for agy on
// every platform, a shell command for opencode on macOS/Linux but only a
// download zip on Windows (the vendor publishes no Windows package
// manager), and a command everywhere for kiro — its Windows line is the
// vendor's PowerShell installer, not the POSIX curl line. A new entry or a
// changed step must be a deliberate edit here, not drift.
func TestInstallKindsMatchTodaysEntries(t *testing.T) {
	want := map[string]map[string]string{
		"agy":      {"darwin": InstallDownload, "linux": InstallDownload, "windows": InstallDownload},
		"opencode": {"darwin": InstallCommand, "linux": InstallCommand, "windows": InstallDownload},
		"kiro":     {"darwin": InstallCommand, "linux": InstallCommand, "windows": InstallCommand},
	}
	for _, e := range List() {
		kinds, ok := want[e.ID]
		if !ok {
			t.Fatalf("unexpected catalog entry %q — update this test with the new entry's install kinds", e.ID)
		}
		for platform, step := range map[string]InstallStep{
			"darwin": e.Install.Darwin, "linux": e.Install.Linux, "windows": e.Install.Windows,
		} {
			if step.Kind != kinds[platform] {
				t.Errorf("%s.Install.%s.Kind = %q, want %q", e.ID, platform, step.Kind, kinds[platform])
			}
		}
	}
}

// A Windows command step must be a line Windows can actually run: the
// vendor's PowerShell installer or equivalent. curl | bash needs bash,
// which native Windows does not ship — a POSIX line in the Windows slot is
// a copyable lie.
func TestNoBashPipelineIsTheWindowsStep(t *testing.T) {
	posix := []string{"| bash", "bash ", "/bin/sh", "curl -fsSL"}
	for _, e := range List() {
		step := e.Install.Windows
		if step.Kind != InstallCommand {
			continue
		}
		for _, mark := range posix {
			if strings.Contains(step.Text, mark) {
				t.Errorf("%s.Install.windows %q is not a native Windows line — use the vendor's PowerShell or download step", e.ID, step.Text)
			}
		}
	}
}

// List builds fresh entries per call: a caller editing its answer — a
// binary name, an argv, an install line — cannot reach the next answer.
func TestListReturnsFreshEntries(t *testing.T) {
	first := List()
	if len(first) == 0 {
		t.Fatal("catalog is empty")
	}
	first[0].Binaries[0] = "mutated"
	first[0].ACPArgs[0] = "mutated"
	again := List()
	if again[0].Binaries[0] == "mutated" || again[0].ACPArgs[0] == "mutated" {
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
	if got := New(nil, nil, nil, nil, WithHostOS("windows")).Catalog().HostPlatform; got != "windows" {
		t.Fatalf("WithHostOS(windows) HostPlatform = %q", got)
	}
}
