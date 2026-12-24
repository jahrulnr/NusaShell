// Package install downloads and stages the pinned Optimus release —
// Mercury Agent's desktop controller — into the NusaShell data
// directory. The archive's digest is verified before anything is
// extracted; a mismatch leaves nothing behind.
//
// Layout:
//
//	<data>/computer/optimus/<version>/       one staged release
//	  bin/mercury-optimus[.exe] + lib/ + mercury-plugin.json
//
// The download→verify→extract→stage pipeline is shared with the plugin
// program installer (service/program.InstallArchive); this package keeps
// only the Optimus pin, paths, and progress texts.
package install

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/program"
)

const downloadTimeout = 40 * time.Minute // per file; slow links stay valid

// Installer downloads and stages the pinned Optimus release.
// releaseBase may be empty (the production endpoint); tests point it at
// an httptest server and override assetFor/version.
type Installer struct {
	dataDir     string
	releaseBase string
	version     string
	assetFor    func(goos, goarch string) (dservice.ComputerAsset, bool)
	client      *http.Client
}

// New builds an installer rooted at the data directory. releaseBase may
// be empty — the pinned release endpoint; tests point it at an httptest
// server and override assetFor/version.
func New(dataDir, releaseBase string) *Installer {
	if releaseBase == "" {
		releaseBase = dservice.ComputerOptimusReleaseBase
	}
	return &Installer{
		dataDir:     dataDir,
		releaseBase: strings.TrimRight(releaseBase, "/"),
		version:     dservice.ComputerOptimusVersion,
		assetFor:    dservice.ComputerAssetFor,
		client:      &http.Client{Timeout: downloadTimeout},
	}
}

func (in *Installer) root() string { return filepath.Join(in.dataDir, "computer") }

func (in *Installer) versionsDir() string { return filepath.Join(in.root(), "optimus") }

// installDir is where the pinned version's tree lands.
func (in *Installer) installDir() string { return filepath.Join(in.versionsDir(), in.version) }

// asset resolves the pinned archive for this platform.
func (in *Installer) asset() (dservice.ComputerAsset, bool) {
	return in.assetFor(runtime.GOOS, runtime.GOARCH)
}

// Supported reports whether this platform has a pinned Optimus asset.
func (in *Installer) Supported() bool {
	_, ok := in.asset()
	return ok
}

// InstalledVersion returns the staged version whose tree contains this
// platform's server command, or "" when nothing usable is installed.
func (in *Installer) InstalledVersion() string {
	asset, ok := in.asset()
	if !ok {
		return ""
	}
	entries, err := os.ReadDir(in.versionsDir())
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if st, err := os.Stat(filepath.Join(in.versionsDir(), e.Name(), filepath.FromSlash(asset.Command))); err == nil && !st.IsDir() {
			return e.Name()
		}
	}
	return ""
}

// CommandPath returns the server executable of the installed version,
// or "" when nothing is installed.
func (in *Installer) CommandPath() string {
	v := in.InstalledVersion()
	if v == "" {
		return ""
	}
	asset, _ := in.asset()
	return filepath.Join(in.versionsDir(), v, filepath.FromSlash(asset.Command))
}

// Install downloads the pinned asset, verifies its SHA-256, extracts it
// into a staging sibling, and renames it to the version directory —
// replacing any other staged version. Progress reports download bytes,
// then verify and extract phases. The caller owns the single-flight
// lock.
func (in *Installer) Install(ctx context.Context, report func(dservice.ComputerInstallProgress)) error {
	asset, ok := in.asset()
	if !ok {
		return fmt.Errorf("computer install: no pinned Optimus build for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	url := in.releaseBase + "/" + asset.Name
	err := program.InstallArchive(ctx, in.client, url, asset.SHA256, 0, "Optimus "+in.version,
		in.versionsDir(), in.installDir(), asset.Command, report)
	if err != nil {
		return fmt.Errorf("computer install: %w", err)
	}
	// One version at a time: drop every other staged release.
	entries, err := os.ReadDir(in.versionsDir())
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() && e.Name() != in.version {
			if err := os.RemoveAll(filepath.Join(in.versionsDir(), e.Name())); err != nil {
				return fmt.Errorf("computer install: remove old version: %w", err)
			}
		}
	}
	return nil
}

// Remove deletes the whole computer install tree.
func (in *Installer) Remove(_ context.Context) error {
	if err := os.RemoveAll(in.root()); err != nil {
		return fmt.Errorf("computer install: remove: %w", err)
	}
	return nil
}
