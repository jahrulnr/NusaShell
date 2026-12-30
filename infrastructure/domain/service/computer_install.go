package service

import "context"

// Computer install phases the use case reports as computer.install
// frames; only download carries byte counts. The values are the shared
// program phases — the names stay so stored frames and tests are unchanged.
const (
	ComputerPhaseDownload = ProgramPhaseDownload
	ComputerPhaseVerify   = ProgramPhaseVerify
	ComputerPhaseExtract  = ProgramPhaseExtract
	ComputerPhaseDone     = ProgramPhaseDone
	ComputerPhaseFailed   = ProgramPhaseFailed
)

// ComputerInstallProgress is one computer install phase report.
type ComputerInstallProgress = ProgramProgress

// ComputerInstallRequirement is a host prerequisite the installer cannot
// satisfy itself — the owner must install or upgrade something by hand.
// A check reports one as its error; the delivery boundary renders it as
// the actionable 412 the install dialog shows.
type ComputerInstallRequirement struct {
	Name     string `json:"name"`
	Guidance string `json:"guidance"`
	URL      string `json:"url,omitempty"`
}

// Error reads as the guidance it carries.
func (r *ComputerInstallRequirement) Error() string { return r.Guidance }

// ComputerInstaller is the port the computer use case installs through:
// the pinned Optimus release, verified and staged under the data dir.
type ComputerInstaller interface {
	// Supported reports whether this platform has a pinned asset.
	Supported() bool
	// InstalledVersion returns the staged version, "" when none.
	InstalledVersion() string
	// CommandPath returns the server executable, "" when none.
	CommandPath() string
	// Install downloads, verifies, and stages the pinned release.
	Install(ctx context.Context, report func(ProgramProgress)) error
	// CheckRequirements verifies the host can run the pinned build before
	// a download starts. nil means ready; a *ComputerInstallRequirement
	// is an actionable manual blocker; any other error means the check
	// itself failed.
	CheckRequirements(ctx context.Context) error
	// Remove deletes the whole computer install tree.
	Remove(ctx context.Context) error
}
