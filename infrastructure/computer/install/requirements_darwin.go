//go:build darwin

package install

import (
	"context"
	"fmt"
	"os/exec"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// macOSVersion runs sw_vers -productVersion — a var so tests pin the
// probe's answer.
var macOSVersion = func(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "/usr/bin/sw_vers", "-productVersion").Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// hostRequirements checks the macOS floor the Optimus.app bundle
// declares: LSMinimumSystemVersion 12.0. The bundled server itself is
// the same binary Linux and Windows run; the wrapper sets the minimum.
func hostRequirements(ctx context.Context) error {
	out, err := macOSVersion(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("computer requirements: sw_vers: %w", err)
	}
	if major, minor, ok := parseMajorMinor(out); ok && versionAtLeast(major, minor, 12, 0) {
		return nil
	}
	return &dservice.ComputerInstallRequirement{
		Name:     "macOS 12 or later",
		Guidance: "On the Mac running NusaShell, open System Settings → General → Software Update and upgrade macOS. If this Mac is managed, ask your administrator.",
		URL:      "https://support.apple.com/en-us/108382",
	}
}
