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
	// Remove deletes the whole computer install tree.
	Remove(ctx context.Context) error
}
