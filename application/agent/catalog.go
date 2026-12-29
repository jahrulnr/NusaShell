package appagent

// HarnessEntry is one harness the first-run wizard may offer: the vendor's
// own install command per platform, how to sign in, how to launch it as an
// ACP server, and what the owner should know before choosing it. Every field
// is filled from the vendor's own documentation, and VerifiedAt says when.
// It is app policy, not domain meaning: this file only describes the
// harness — nothing here probes the host or installs anything.
type HarnessEntry struct {
	ID         string // knownCLIs id this entry launches, when one exists
	Label      string
	Install    InstallCommands
	Login      string   // the command the owner runs to sign in
	ACPArgs    []string // argv after the binary, exactly as the vendor documents it
	FreeLabel  string   // "Free tier", "Open source", "Requires a paid plan", ...
	QuotaNote  string   // what usage the plan covers, or that quotas are not published
	TermsNote  string   // data/terms caveats, factual, no ranking
	DocsURL    string
	VerifiedAt string // YYYY-MM-DD of the documentation check
}

// InstallCommands is the vendor's own install command per platform: a bash
// line on macOS and Linux, PowerShell on Windows. NusaShell runs exactly this
// text when the owner presses Install, and shows it to an owner who would
// rather run it. An empty command means there is none for that platform.
type InstallCommands struct {
	Darwin  string
	Linux   string
	Windows string
}

// For answers the command for a PlatformOf key.
func (c InstallCommands) For(platform string) string {
	switch platform {
	case "darwin":
		return c.Darwin
	case "windows":
		return c.Windows
	default:
		return c.Linux
	}
}

// openCodeWindows installs OpenCode's published Windows build the way its
// installer does on macOS and Linux: into ~/.opencode/bin, on the user's
// PATH. The vendor publishes a zip for Windows and no PowerShell installer,
// and its npm package would need Node on the machine first.
const openCodeWindows = `$dir = "$env:USERPROFILE\.opencode\bin"
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'x64' }
$zip = "$env:TEMP\opencode-install.zip"
Invoke-WebRequest -UseBasicParsing "https://opencode.ai/update/api/latest/cli/opencode/opencode-windows-$arch.zip" -OutFile $zip
Expand-Archive -Force $zip $dir
Remove-Item $zip
$path = [Environment]::GetEnvironmentVariable('Path', 'User')
if (($path -split ';') -notcontains $dir) { [Environment]::SetEnvironmentVariable('Path', "$dir;$path", 'User') }`

// List answers every harness the wizard may offer. The catalog grows one
// entry at a time, and an entry joins only after its install, sign-in, and
// ACP invocation are verified against the vendor's own documentation —
// VerifiedAt is the date of that check. Each call builds fresh entries, so
// a caller mutating its answer cannot reach the next one.
func List() []HarnessEntry {
	return []HarnessEntry{
		{
			ID: "agy", Label: "Antigravity CLI (Google)",
			Install: InstallCommands{
				Darwin:  "curl -fsSL https://antigravity.google/cli/install.sh | bash",
				Linux:   "curl -fsSL https://antigravity.google/cli/install.sh | bash",
				Windows: "irm https://antigravity.google/cli/install.ps1 | iex",
			},
			Login:      "agy acp --login",
			ACPArgs:    []string{"acp"},
			FreeLabel:  "Free tier",
			QuotaNote:  "Sign in with a Google account. Free, with limits set by your plan.",
			TermsNote:  "Google account sign-in; Google's Antigravity terms and privacy policy apply.",
			DocsURL:    "https://antigravity.google/docs/cli/acp",
			VerifiedAt: "2026-12-29",
		},
		{
			ID: "opencode", Label: "OpenCode",
			Install: InstallCommands{
				Darwin:  "curl -fsSL https://opencode.ai/v2/install | bash",
				Linux:   "curl -fsSL https://opencode.ai/v2/install | bash",
				Windows: openCodeWindows,
			},
			Login:      "opencode auth login",
			ACPArgs:    []string{"acp"},
			FreeLabel:  "Open source",
			QuotaNote:  "Works right away with its free models, or sign in to a provider.",
			TermsNote:  "Your model provider's terms and data policy apply to requests OpenCode sends.",
			DocsURL:    "https://opencode.ai/docs/cli/acp/",
			VerifiedAt: "2026-12-29",
		},
		{
			ID: "kiro", Label: "Kiro CLI (AWS)",
			Install: InstallCommands{
				Darwin:  "curl -fsSL https://cli.kiro.dev/install | bash",
				Linux:   "curl -fsSL https://cli.kiro.dev/install | bash",
				Windows: "irm https://cli.kiro.dev/install.ps1 | iex",
			},
			Login:      "kiro-cli",
			ACPArgs:    []string{"acp", "--agent-engine=v3"},
			FreeLabel:  "Free tier",
			QuotaNote:  "Sign in to use its free tier.",
			TermsNote:  "Kiro may use certain content from the free tier and individual subscribers for service improvement; see its data-protection page to opt out.",
			DocsURL:    "https://kiro.dev/docs/cli/acp/",
			VerifiedAt: "2026-12-29",
		},
	}
}

// Get finds one harness by id.
func Get(id string) (HarnessEntry, bool) {
	for _, e := range List() {
		if e.ID == id {
			return e, true
		}
	}
	return HarnessEntry{}, false
}

// PlatformOf maps a Go OS name to the platform key the catalog's install
// commands use. Every other Unix answers as linux: the vendor lines are
// POSIX shell there, and the catalog knows no fourth platform.
func PlatformOf(goos string) string {
	switch goos {
	case "darwin":
		return "darwin"
	case "windows":
		return "windows"
	default:
		return "linux"
	}
}

// CatalogEntry is one curated harness as it stands on this host.
type CatalogEntry struct {
	HarnessEntry
	// InstallCommand is Install for this host's platform.
	InstallCommand string
	// Command is the detected executable, empty while the agent is not
	// installed on this host.
	Command string
	// Status is where an install NusaShell runs stands.
	Status InstallStatus
}

// Catalog is the wizard's offer for this host: the curated harnesses as
// they stand on this machine — detected command and install standing
// included — plus the platform whose install command applies. The platform
// is the machine running this server — the one that must hold the binary —
// never the browser's.
type Catalog struct {
	HostPlatform string
	Entries      []CatalogEntry
}
