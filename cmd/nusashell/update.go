package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	appupdate "github.com/jahrulnr/nusashell/application/update"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/cli/admin"
	repobinary "github.com/jahrulnr/nusashell/infrastructure/repository/binary"
	reprelease "github.com/jahrulnr/nusashell/infrastructure/service/release"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// Where the update check looks, and the one command that takes the latest
// release by hand. The installer is the only install path, so an in-app update
// and a fresh install place the same file.
// var, so a test build can point it at a fake release server with -ldflags -X main.releaseAPI=...
var releaseAPI = "https://api.github.com"

const (
	releaseRepo = "jahrulnr/NusaShell"
	// updateTTL caps how often the release source is asked while the WebUI
	// runs; every browser poll in between is answered from the cache.
	updateTTL = time.Hour
	// checksumsAsset is the file the release publishes beside its binaries.
	checksumsAsset = "SHA256SUMS"
)

// installCommand is the terminal one-liner the About panel offers, matched
// to the shell the platform actually ships.
func installCommand() string {
	if runtime.GOOS == "windows" {
		return "irm https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.ps1 | iex"
	}
	return "curl -fsSL https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.sh | bash"
}

// desktopInstallCommand is the terminal one-liner the Desktop update panel
// offers when installing by hand does not fit the in-app path: the installer
// script on Windows, macOS, and Linux without apt, else apt.
func desktopInstallCommand() string {
	const installer = "curl -fsSL https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.sh | bash -s -- --desktop"
	switch runtime.GOOS {
	case "windows":
		return "& ([scriptblock]::Create((irm https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.ps1))) -Desktop"
	case "darwin":
		return installer
	default:
		if _, err := exec.LookPath("apt-get"); err != nil {
			return installer
		}
		return "sudo apt update && sudo apt upgrade"
	}
}

// installedDesktopVersion is the NusaShell Desktop version the update check
// compares releases against, "" when Desktop is not installed or its version
// cannot be read.
func installedDesktopVersion() string {
	path := admin.InstalledDesktopPath()
	if path == "" {
		return ""
	}
	v, err := system.FileVersion(path)
	if err != nil {
		if !errors.Is(err, system.ErrUnsupported) {
			slog.Warn("read NusaShell Desktop version", "path", path, "error", err)
		}
		return ""
	}
	return v
}

// newUpdates wires the update checks and the in-app installs for this build:
// Core, which replaces the installed executable and restarts the WebUI, and
// NusaShell Desktop, which downloads its release and puts it in place.
// Core keeps today's behaviour; Desktop installs where its release builds —
// Windows x64 and macOS — and reports itself disabled elsewhere.
// beforeRestart runs the shutdown barrier on the process-mode path; lifetime
// bounds the install jobs, so shutting the server down stops them.
func newUpdates(svc system.Service, lifetime context.Context, beforeRestart func(ctx context.Context) error) (core, desktop *appupdate.App, err error) {
	bin, err := admin.InstalledBinPath()
	if err != nil {
		return nil, nil, err
	}
	// Only the installed binary may replace itself. An instance running from
	// a checkout, a temp dir, or a test harness would otherwise write a
	// release over the real install and ask the service manager to restart
	// the real service — killing whatever runs there.
	blocked := ""
	if self, selfErr := system.SelfPath(); selfErr != nil {
		blocked = fmt.Sprintf("this process cannot resolve its own executable (%v), so it cannot prove it is the installed binary %s", selfErr, bin)
	} else if !system.SameBinary(self, bin) {
		blocked = fmt.Sprintf("this server runs from %s, not from the installed binary %s — installing here would replace the real installation and restart its service; run %s to update, or use the installer", self, bin, bin)
	}
	// Releases publish linux, windows, and darwin binaries, and each
	// platform picks its own asset. A platform with no release asset
	// keeps the check but cannot install.
	var asset func(string) string
	switch runtime.GOOS {
	case "linux":
		asset = func(string) string { return "nusashell-linux-" + runtime.GOARCH }
	case "windows":
		asset = func(string) string { return "nusashell-windows-" + runtime.GOARCH + ".exe" }
	case "darwin":
		asset = func(string) string { return "nusashell-darwin-" + runtime.GOARCH }
	}
	var companion *appupdate.Companion
	if runtime.GOOS == "windows" {
		if launch, err := admin.InstalledLauncherPath(); err == nil && launch != "" {
			companion = &appupdate.Companion{
				Asset:  "nusashellw-windows-" + runtime.GOARCH + ".exe",
				Binary: repobinary.NewInstalled(launch),
			}
		}
	}
	core = appupdate.New(appupdate.Deps{
		Source:         reprelease.NewGitHub(&http.Client{}, releaseAPI, releaseRepo, ""),
		Binary:         repobinary.NewInstalled(bin),
		Restarter:      restartAfterBarrier{restarter: system.NewRestarter(svc, admin.CLIName, bin, os.Args)},
		BinaryAsset:    asset,
		ChecksumsAsset: checksumsAsset,
		InstallBlocked: blocked,
		BeforeRestart:  beforeRestart,
		Companion:      companion,
		Lifetime:       lifetime,
	}, func() string { return version }, installCommand(), updateTTL)

	desktopAsset, desktopStaged, desktopRestarter := desktopInstall(filepath.Dir(bin))
	desktop = appupdate.New(appupdate.Deps{
		Source:         reprelease.NewGitHub(&http.Client{}, releaseAPI, releaseRepo, "desktop-v"),
		Binary:         repobinary.NewInstalled(desktopStaged),
		Restarter:      desktopRestarter,
		BinaryAsset:    desktopAsset,
		ChecksumsAsset: checksumsAsset,
		InstallBlocked: blocked,
		Lifetime:       lifetime,
	}, installedDesktopVersion, desktopInstallCommand(), updateTTL)
	return core, desktop, nil
}

// restartAfterBarrier owns what happens when the process-mode restart cannot
// happen. By then the barrier has closed admission, drained the sockets and
// closed storage: there is no half-alive state to return to, so a failed exec
// exits 1 with a message — a supervisor restarts the process, a foreground run
// tells the owner to start it again. Service mode is the manager's restart and
// never reaches this point.
type restartAfterBarrier struct {
	restarter system.Restarter
}

func (r restartAfterBarrier) Mode() string { return r.restarter.Mode() }

func (r restartAfterBarrier) Restart(mode string) error {
	err := r.restarter.Restart(mode)
	if err == nil || mode == "service" {
		return err
	}
	fmt.Fprintf(os.Stderr, "%s: restart after shutdown failed: %v — start it again\n", admin.CLIName, err)
	slog.Error("restart after shutdown failed", "error", err)
	os.Exit(1)
	return err // unreachable
}
