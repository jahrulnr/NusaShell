package service

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Program install phases a program install reports; only download carries
// byte counts. The computer installer aliases these so its frames and tests
// keep their names.
const (
	ProgramPhaseDownload = "download"
	ProgramPhaseVerify   = "verify"
	ProgramPhaseExtract  = "extract"
	ProgramPhaseDone     = "done"
	ProgramPhaseFailed   = "failed"
)

// ProgramProgress is one install phase report.
type ProgramProgress struct {
	Phase        string
	BytesFetched int64
	BytesTotal   int64
	Message      string
}

// PluginProgramInstaller is the port the plugin use case installs a
// manifest's pinned program through. Programs live under
// <storage>/plugins/programs/<plugin>/<version>/; only the builtin
// marketplace's packages ever reach it.
type PluginProgramInstaller interface {
	// Build resolves the manifest's pinned archive for this platform;
	// ok is false when no build matches or the block is absent.
	Build(app *valueobject.PluginApp) (valueobject.PluginProgramBuild, bool)
	// Supported reports whether this platform has a pinned build.
	Supported(app *valueobject.PluginApp) bool
	// CommandPath answers the pinned version's command path, or "" when
	// that version is not usable — other staged versions do not count.
	CommandPath(plugin valueobject.PluginID, app *valueobject.PluginApp) string
	// FoundVersion answers the newest staged version whose tree holds this
	// platform's command — what the view reports as installed.
	FoundVersion(plugin valueobject.PluginID, app *valueobject.PluginApp) string
	// Install downloads, verifies, and stages the pinned archive; other
	// staged versions stay until Prune. The caller owns single-flight and
	// the reload-then-prune ordering.
	Install(ctx context.Context, plugin valueobject.PluginID, app *valueobject.PluginApp, report func(ProgramProgress)) error
	// Prune removes every staged version except keep.
	Prune(plugin valueobject.PluginID, keep string) error
	// Remove deletes every staged version of the plugin's program.
	Remove(plugin valueobject.PluginID) error
	// Sweep removes program folders no listed plugin name uses, plus
	// leftover archives and staging dirs older than an hour.
	Sweep(keep []string) error
}

// PluginChecker runs a manifest's settings check: the pinned program with
// the check's arguments, the launched server's environment, rendered files
// pointed at by CLAUDE_PLUGIN_DATA, and a hard time limit that kills the
// whole process tree. It answers the combined output and the run's error.
type PluginChecker interface {
	Check(ctx context.Context, command string, args []string, env []string) (output string, err error)
}
