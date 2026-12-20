package service

import "context"

// Computer install phases the use case reports as computer.install
// frames; only download carries byte counts.
const (
	ComputerPhaseDownload = "download"
	ComputerPhaseVerify   = "verify"
	ComputerPhaseExtract  = "extract"
	ComputerPhaseDone     = "done"
	ComputerPhaseFailed   = "failed"
)

// ComputerInstallProgress is one computer install phase report.
type ComputerInstallProgress struct {
	Phase        string
	BytesFetched int64
	BytesTotal   int64
	Message      string
}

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
	Install(ctx context.Context, report func(ComputerInstallProgress)) error
	// Remove deletes the whole computer install tree.
	Remove(ctx context.Context) error
}
