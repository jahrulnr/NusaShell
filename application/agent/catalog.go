package appagent

// HarnessEntry is one harness the first-run wizard may offer: how to install
// it, how to sign in, how to launch it as an ACP server, and what the owner
// should know before choosing it. Every field is filled from the vendor's own
// documentation, and VerifiedAt says when. It is app policy, not domain
// meaning: nothing here probes the host or installs anything.
type HarnessEntry struct {
	ID         string // knownCLIs id this entry launches, when one exists
	Label      string
	Binaries   []string // argv[0] names the wizard looks for on PATH
	Install    InstallCommands
	Login      string   // the command the owner runs to sign in
	ACPArgs    []string // argv after the binary, exactly as the vendor documents it
	FreeLabel  string   // "Free tier", "Open source", "Requires a paid plan", ...
	QuotaNote  string   // what usage the plan covers, or that quotas are not published
	TermsNote  string   // data/terms caveats, factual, no ranking
	DocsURL    string
	VerifiedAt string // YYYY-MM-DD of the documentation check
}

// InstallCommand and InstallDownload are the two kinds of install step an
// entry may offer: a shell command the owner copies, or a page they open.
// The kind is explicit so the wizard never offers "copy this command" for a
// download page.
const (
	InstallCommand  = "command"
	InstallDownload = "download"
)

// InstallStep is one platform's way to get the binary. Text is the vendor's
// own one-line installer for InstallCommand — a shell line on macOS/Linux,
// PowerShell on Windows — and an absolute https URL for InstallDownload. A
// shell line must never be offered where the vendor only publishes a
// download: the kind is what keeps the wizard honest about which it shows.
type InstallStep struct {
	Kind string
	Text string
}

// InstallCommands is the vendor's install step per platform; an empty Text
// means the vendor does not publish one for that platform (the wizard then
// shows DocsURL).
type InstallCommands struct {
	Darwin  InstallStep
	Linux   InstallStep
	Windows InstallStep
}

// List answers every harness the wizard may offer. The catalog grows one
// entry at a time, and an entry joins only after its install, sign-in, and
// ACP invocation are verified against the vendor's own documentation —
// VerifiedAt is the date of that check. Each call builds fresh entries, so
// a caller mutating its answer cannot reach the next one.
func List() []HarnessEntry {
	return []HarnessEntry{
		{
			ID: "agy", Label: "Antigravity CLI (Google)",
			Binaries: []string{"agy"},
			Install: InstallCommands{
				Darwin:  InstallStep{Kind: InstallDownload, Text: "https://antigravity.google/download"},
				Linux:   InstallStep{Kind: InstallDownload, Text: "https://antigravity.google/download"},
				Windows: InstallStep{Kind: InstallDownload, Text: "https://antigravity.google/download"},
			},
			Login:      "agy acp --login",
			ACPArgs:    []string{"acp"},
			FreeLabel:  "Free tier",
			QuotaNote:  "A personal Google account works on the Free, Pro, and Ultra plans; quotas differ by plan and are published on the pricing page.",
			TermsNote:  "Google account sign-in; Google's Antigravity terms and privacy policy apply.",
			DocsURL:    "https://antigravity.google/docs/cli/acp",
			VerifiedAt: "2026-12-11",
		},
		{
			ID: "opencode", Label: "OpenCode",
			Binaries: []string{"opencode"},
			Install: InstallCommands{
				Darwin:  InstallStep{Kind: InstallCommand, Text: "curl -fsSL https://opencode.ai/v2/install | bash"},
				Linux:   InstallStep{Kind: InstallCommand, Text: "curl -fsSL https://opencode.ai/v2/install | bash"},
				Windows: InstallStep{Kind: InstallDownload, Text: "https://opencode.ai/update/api/latest/cli/opencode/opencode-windows-x64.zip"},
			},
			Login:      "opencode auth login",
			ACPArgs:    []string{"acp"},
			FreeLabel:  "Open source",
			QuotaNote:  "OpenCode itself is free; model usage is billed by the provider you connect, or by the optional OpenCode Go plan ($10/month).",
			TermsNote:  "Your model provider's terms and data policy apply to requests OpenCode sends.",
			DocsURL:    "https://opencode.ai/docs/cli/acp/",
			VerifiedAt: "2026-12-11",
		},
		{
			ID: "kiro", Label: "Kiro CLI (AWS)",
			Binaries: []string{"kiro-cli"},
			Install: InstallCommands{
				Darwin:  InstallStep{Kind: InstallCommand, Text: "curl -fsSL https://cli.kiro.dev/install | bash"},
				Linux:   InstallStep{Kind: InstallCommand, Text: "curl -fsSL https://cli.kiro.dev/install | bash"},
				Windows: InstallStep{Kind: InstallCommand, Text: "irm 'https://cli.kiro.dev/install.ps1' | iex"},
			},
			Login:      "kiro-cli",
			ACPArgs:    []string{"acp", "--agent-engine=v3"},
			FreeLabel:  "Free tier",
			QuotaNote:  "Kiro has a free tier; paid plans differ and are documented on kiro.dev/docs/billing.",
			TermsNote:  "Kiro may use certain content from the free tier and individual subscribers for service improvement; see its data-protection page to opt out.",
			DocsURL:    "https://kiro.dev/docs/cli/acp/",
			VerifiedAt: "2026-12-11",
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
// steps use. Every other Unix answers as linux: the vendor lines are POSIX
// shell there, and the catalog knows no fourth platform.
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

// Catalog is the wizard's offer for this host: the curated harnesses and the
// platform whose install step applies. The platform is the machine running
// this server — the one that must hold the binary — never the browser's.
type Catalog struct {
	HostPlatform string
	Entries      []HarnessEntry
}
