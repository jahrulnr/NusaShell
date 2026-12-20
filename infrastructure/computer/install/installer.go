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
// Every downloaded file lands as a temp sibling inside the data dir,
// is verified — SHA-256 — and only then extracted, so a failed or
// cancelled install leaves no partial tree behind.
package install

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/download"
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
	archive, cleanup, err := in.tempFile("computer-optimus-*.tgz")
	if err != nil {
		return err
	}
	defer cleanup()
	url := in.releaseBase + "/" + asset.Name
	if err := download.ToFile(ctx, in.client, url, archive, func(got, total int64) {
		reportProgress(report, dservice.ComputerPhaseDownload, got, total, "Downloading Optimus "+in.version)
	}); err != nil {
		return fmt.Errorf("computer install: download: %w", err)
	}

	reportProgress(report, dservice.ComputerPhaseVerify, 0, 0, "Verifying download")
	if err := verifyArchive(archive, asset.SHA256); err != nil {
		return err
	}

	reportProgress(report, dservice.ComputerPhaseExtract, 0, 0, "Unpacking Optimus "+in.version)
	if err := os.MkdirAll(in.versionsDir(), 0o755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(in.versionsDir(), ".stage-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := extractArchive(archive, stage); err != nil {
		return fmt.Errorf("computer install: unpack: %w", err)
	}
	// The launcher must be runnable regardless of how the archive was
	// packed; zip/tar modes do not always carry the exec bit through.
	if err := os.Chmod(filepath.Join(stage, filepath.FromSlash(asset.Command)), 0o755); err != nil {
		return fmt.Errorf("computer install: chmod: %w", err)
	}
	dst := in.installDir()
	if err := os.RemoveAll(dst); err != nil {
		return fmt.Errorf("computer install: clear previous: %w", err)
	}
	if err := os.Rename(stage, dst); err != nil {
		return fmt.Errorf("computer install: stage: %w", err)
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

// tempFile creates a temp file inside the data dir so renames stay on
// one filesystem.
func (in *Installer) tempFile(pattern string) (string, func(), error) {
	if err := os.MkdirAll(in.dataDir, 0o700); err != nil {
		return "", nil, err
	}
	f, err := os.CreateTemp(in.dataDir, pattern)
	if err != nil {
		return "", nil, err
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		os.Remove(name)
		return "", nil, err
	}
	return name, func() { os.Remove(name) }, nil
}

// verifyArchive checks the downloaded bytes against the pinned digest.
// A mismatch is a hard refusal — nothing is extracted.
func verifyArchive(path, wantSHA string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != wantSHA {
		return errors.New("computer install: checksum mismatch")
	}
	return nil
}

// extractArchive unpacks the release .tgz into dstDir. Entries sit at
// the archive root (bin/…, lib/…, mercury-plugin.json); absolute paths
// and anything escaping dstDir are refused. Regular files keep their
// mode; symlinks are recreated only when their target stays inside.
func extractArchive(archivePath, dstDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		rel, ok := archiveRelPath(hdr.Name)
		if !ok {
			return fmt.Errorf("computer install: unsafe archive entry %q", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dstDir, rel)), 0o755); err != nil {
				return err
			}
			if err := writeExtracted(tr, dstDir, rel, os.FileMode(hdr.Mode)); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if !linkStaysInside(dstDir, rel, hdr.Linkname) {
				continue
			}
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dstDir, rel)), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(hdr.Linkname, filepath.Join(dstDir, rel)); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
		}
	}
}

// archiveRelPath normalizes an entry name and rejects anything that
// would escape dstDir. Unlike the whisper archive there is no top-level
// directory to strip — the release ships its files at the root.
func archiveRelPath(name string) (string, bool) {
	name = filepath.ToSlash(name)
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
		return "", false
	}
	clean := pathClean(name)
	if clean == "" || clean == "." {
		return "", false
	}
	return clean, true
}

// pathClean is filepath.Clean on slash-separated archive names.
func pathClean(name string) string {
	parts := strings.Split(name, "/")
	out := parts[:0]
	for _, p := range parts {
		switch p {
		case "", ".":
		case "..":
			if len(out) > 0 {
				out = out[:len(out)-1]
			} else {
				out = append(out, p)
			}
		default:
			out = append(out, p)
		}
	}
	return strings.Join(out, "/")
}

// linkStaysInside reports whether recreating a symlink at rel pointing
// to target keeps the link inside dstDir.
func linkStaysInside(dstDir, rel, target string) bool {
	if target == "" || strings.HasPrefix(target, "/") {
		return false
	}
	resolved := pathClean(pathJoin(pathDir(rel), target))
	return resolved != ".." && !strings.HasPrefix(resolved, "../")
}

func pathDir(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[:i]
	}
	return "."
}

func pathJoin(a, b string) string {
	if a == "." || a == "" {
		return b
	}
	return a + "/" + b
}

func writeExtracted(r io.Reader, dstDir, rel string, mode os.FileMode) error {
	out, err := os.OpenFile(filepath.Join(dstDir, rel), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, r)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func reportProgress(report func(dservice.ComputerInstallProgress), phase string, got, total int64, message string) {
	if report == nil {
		return
	}
	report(dservice.ComputerInstallProgress{Phase: phase, BytesFetched: got, BytesTotal: total, Message: message})
}
