package service

// Computer use runs Optimus — the desktop controller in Mercury Agent's
// plugins/optimus (MIT) — as the built-in MCP server ComputerMCPServer.
// The release is pinned here; the installer fetches only these assets
// and refuses any download whose digest differs.

// ComputerMCPServer is the reserved name of the built-in computer-use
// MCP server.
const ComputerMCPServer = "computer"

// ComputerOptimusVersion is the pinned Optimus release.
const ComputerOptimusVersion = "0.5.2"

// ComputerOptimusReleaseBase is where the pinned assets download from.
const ComputerOptimusReleaseBase = "https://github.com/cosmicstack-labs/mercury-agent/releases/download/optimus-v0.5.2"

// ComputerLicenceName and ComputerLicenceURL name the licence Optimus
// ships under, shown wherever it is installed.
const (
	ComputerLicenceName = "MIT"
	ComputerLicenceURL  = "https://github.com/cosmicstack-labs/mercury-agent/blob/main/LICENSE"
)

// ComputerAsset is one pinned Optimus release archive for a platform.
type ComputerAsset struct {
	Name    string // asset file name in the release
	SHA256  string // hex digest the download must match
	Command string // server command, relative to the install directory
}

var computerAssets = map[string]ComputerAsset{
	"linux/amd64":   {Name: "mercury-plugin-optimus-linux-x64.tgz", SHA256: "5eb60641e2123be773856cbcb3838fd49c7e65aec40c5c0c0ac8251a0d1b5e3e", Command: "bin/mercury-optimus"},
	"linux/arm64":   {Name: "mercury-plugin-optimus-linux-arm64.tgz", SHA256: "1d6332327a03a1ec7d14560133fc73960d23834955d420046dc976aac2ccd03b", Command: "bin/mercury-optimus"},
	"darwin/arm64":  {Name: "mercury-plugin-optimus-darwin-arm64.tgz", SHA256: "6e6e326b95dcc03edde35dc3ea43e68e74547af10367b211609ac26e7c14f006", Command: "bin/mercury-optimus"},
	"darwin/amd64":  {Name: "mercury-plugin-optimus-darwin-x64.tgz", SHA256: "11a717deca83bf7d90a9cd57f243c12c3e02581bb243c9280dfda80eb53deebf", Command: "bin/mercury-optimus"},
	"windows/amd64": {Name: "mercury-plugin-optimus-win32-x64.tgz", SHA256: "579f7a957d7d0b1f2fec345e926a26feb0d8f4bc648df849dd4704d082f1dc0c", Command: "bin/mercury-optimus.exe"},
}

// ComputerAssetFor resolves the pinned Optimus archive for a platform.
func ComputerAssetFor(goos, goarch string) (ComputerAsset, bool) {
	a, ok := computerAssets[goos+"/"+goarch]
	return a, ok
}

// ComputerToolHidden reports a computer-use tool NusaShell never offers:
// listen needs the Mercury host's voice protocol.
func ComputerToolHidden(tool string) bool { return tool == "listen" }

// ComputerToolNeedsApproval reports whether a call to the computer-use
// server's tool waits for the owner's approval: acting on the screen asks
// on every call; looking, listing windows, opening an app, and checking
// permissions do not.
func ComputerToolNeedsApproval(tool string) bool {
	return tool == "act" || tool == "act_consequential"
}
