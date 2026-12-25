// Package program installs the pinned programs recommended plugins need
// (Himalaya for email) under <storage>/plugins/programs/<plugin>/<version>/.
//
// The download is capped at the manifest's pinned size, its SHA-256 is
// verified before anything is extracted, archives are unpacked through the
// same confinement rules as the computer installer, and a failed or
// cancelled install leaves nothing behind. Redirects may only leave https —
// or reach a loopback test server.
package program

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/download"
)

const downloadTimeout = 40 * time.Minute

// Installer stages pinned plugin programs. goos/goarch are fields so tests
// can pin a platform; production leaves them at runtime values.
type Installer struct {
	programsDir string
	client      *http.Client
	goos        string
	goarch      string
}

// New builds an installer rooted at the programs directory —
// <storage>/plugins/programs.
func New(programsDir string) *Installer {
	return &Installer{
		programsDir: programsDir,
		client: &http.Client{
			Timeout:       downloadTimeout,
			CheckRedirect: redirectPolicy,
		},
		goos:   runtime.GOOS,
		goarch: runtime.GOARCH,
	}
}

// ForTest returns an installer pinned to a platform and client — tests
// point the client at httptest servers.
func (in *Installer) ForTest(goos, goarch string, client *http.Client) *Installer {
	out := *in
	out.goos, out.goarch = goos, goarch
	if client != nil {
		out.client = client
	}
	return &out
}

func (in *Installer) pluginDir(plugin valueobject.PluginID) string {
	return filepath.Join(in.programsDir, plugin.Name())
}

func (in *Installer) versionsDir(plugin valueobject.PluginID) string {
	return in.pluginDir(plugin)
}

// Build resolves the manifest's pinned archive for this platform.
func (in *Installer) Build(app *valueobject.PluginApp) (valueobject.PluginProgramBuild, bool) {
	if app == nil {
		return valueobject.PluginProgramBuild{}, false
	}
	return app.Build(in.goos, in.goarch)
}

// Supported reports whether this platform has a pinned build.
func (in *Installer) Supported(app *valueobject.PluginApp) bool {
	_, ok := in.Build(app)
	return ok
}

// CommandPath answers the pinned version's command path, or "" when that
// version is not usable — a different staged version does not count.
func (in *Installer) CommandPath(plugin valueobject.PluginID, app *valueobject.PluginApp) string {
	build, ok := in.Build(app)
	if !ok || app == nil || app.Program == nil {
		return ""
	}
	path := filepath.Join(in.versionsDir(plugin), app.Program.Version, filepath.FromSlash(build.Command))
	if st, err := os.Stat(path); err == nil && !st.IsDir() {
		return path
	}
	return ""
}

// FoundVersion answers the staged version whose tree contains this
// platform's command — what the view reports as installed.
func (in *Installer) FoundVersion(plugin valueobject.PluginID, app *valueobject.PluginApp) string {
	build, ok := in.Build(app)
	if !ok {
		return ""
	}
	entries, err := os.ReadDir(in.versionsDir(plugin))
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if st, err := os.Stat(filepath.Join(in.versionsDir(plugin), e.Name(), filepath.FromSlash(build.Command))); err == nil && !st.IsDir() {
			return e.Name()
		}
	}
	return ""
}

// Install downloads the pinned archive, verifies size and SHA-256, extracts
// it into a staging sibling, and renames it to the version directory —
// beside any other staged version, which Prune removes once the runtime
// has reloaded onto the new command path.
func (in *Installer) Install(ctx context.Context, plugin valueobject.PluginID, app *valueobject.PluginApp, report func(dservice.ProgramProgress)) error {
	build, ok := in.Build(app)
	if !ok {
		return fmt.Errorf("program install: no pinned build of %s for %s/%s", appProgramName(app), in.goos, in.goarch)
	}
	version := app.Program.Version
	destDir := filepath.Join(in.versionsDir(plugin), version)
	label := appProgramName(app) + " " + version
	err := InstallArchive(ctx, in.client, app.ProgramURL(build), build.SHA256, build.Size, label,
		in.versionsDir(plugin), destDir, build.Command, report)
	if err != nil {
		return fmt.Errorf("program install: %w", err)
	}
	return nil
}

// InstallArchive is the shared download→verify→extract→stage→rename
// pipeline the computer and plugin installers both run: the archive lands
// as a temp sibling of workDir, its SHA-256 (and pinned size when size > 0)
// is verified before extraction, the tgz unpacks under the shared
// confinement rules, the command is made runnable, and the staging dir is
// renamed to destDir — replacing whatever was there. workDir must share
// destDir's filesystem; both callers keep staged versions side by side and
// prune themselves afterwards.
func InstallArchive(ctx context.Context, client *http.Client, rawURL, sha256Hex string, size int64, label, workDir, destDir, command string, report func(dservice.ProgramProgress)) error {
	if !allowedURL(rawURL) {
		return fmt.Errorf("download URL %q is not https", rawURL)
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return err
	}
	archive, cleanup, err := tempFile(workDir, "program-*.tgz")
	if err != nil {
		return err
	}
	defer cleanup()
	progress := func(got, total int64) {
		reportProgress(report, dservice.ProgramPhaseDownload, got, total, "Downloading "+label)
	}
	var dlErr error
	if size > 0 {
		dlErr = download.ToFileCapped(ctx, client, rawURL, archive, size, size, progress)
	} else {
		dlErr = download.ToFile(ctx, client, rawURL, archive, progress)
	}
	if dlErr != nil {
		return fmt.Errorf("download: %w", dlErr)
	}

	reportProgress(report, dservice.ProgramPhaseVerify, 0, 0, "Verifying download")
	if err := verifyArchive(archive, sha256Hex); err != nil {
		return err
	}

	reportProgress(report, dservice.ProgramPhaseExtract, 0, 0, "Unpacking "+label)
	stage, err := os.MkdirTemp(workDir, ".stage-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := extractArchive(archive, stage); err != nil {
		return fmt.Errorf("unpack: %w", err)
	}
	// The launcher must be runnable regardless of how the archive was
	// packed; zip/tar modes do not always carry the exec bit through.
	if err := os.Chmod(filepath.Join(stage, filepath.FromSlash(command)), 0o755); err != nil {
		return fmt.Errorf("chmod: %w", err)
	}
	if err := os.RemoveAll(destDir); err != nil {
		return fmt.Errorf("clear previous: %w", err)
	}
	if err := os.Rename(stage, destDir); err != nil {
		return fmt.Errorf("stage: %w", err)
	}
	return nil
}

// Prune removes every staged version except keep.
func (in *Installer) Prune(plugin valueobject.PluginID, keep string) error {
	entries, err := os.ReadDir(in.versionsDir(plugin))
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && e.Name() != keep {
			if err := os.RemoveAll(filepath.Join(in.versionsDir(plugin), e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// Remove deletes every staged version of the plugin's program.
func (in *Installer) Remove(plugin valueobject.PluginID) error {
	if err := os.RemoveAll(in.pluginDir(plugin)); err != nil {
		return fmt.Errorf("program install: remove: %w", err)
	}
	return nil
}

// Sweep removes program folders no listed plugin name uses — the start-up
// cleanup for plugins uninstalled while their files were locked — plus
// leftover download archives and staging dirs older than an hour inside
// the folders that stay.
func (in *Installer) Sweep(keep []string) error {
	kept := map[string]bool{}
	for _, name := range keep {
		kept[name] = true
	}
	entries, err := os.ReadDir(in.programsDir)
	if err != nil {
		return nil
	}
	cutoff := time.Now().Add(-time.Hour)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if !kept[e.Name()] {
			if err := os.RemoveAll(filepath.Join(in.programsDir, e.Name())); err != nil {
				return err
			}
			continue
		}
		if err := in.sweepLeftovers(filepath.Join(in.programsDir, e.Name()), cutoff); err != nil {
			return err
		}
	}
	return nil
}

// sweepLeftovers removes program-*.tgz files and .stage-* directories
// older than cutoff inside dir — the remains of installs killed mid-flight.
func (in *Installer) sweepLeftovers(dir string, cutoff time.Time) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if e.IsDir() {
			if strings.HasPrefix(e.Name(), ".stage-") {
				if st, err := e.Info(); err == nil && st.ModTime().Before(cutoff) {
					if err := os.RemoveAll(path); err != nil {
						return err
					}
				}
				continue
			}
			if err := in.sweepLeftovers(path, cutoff); err != nil {
				return err
			}
			continue
		}
		if strings.HasPrefix(e.Name(), "program-") && strings.HasSuffix(e.Name(), ".tgz") {
			if st, err := e.Info(); err == nil && st.ModTime().Before(cutoff) {
				if err := os.Remove(path); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func appProgramName(app *valueobject.PluginApp) string {
	if app != nil && app.Program != nil && app.Program.Name != "" {
		return app.Program.Name
	}
	return "program"
}

// allowedURL is the download policy: https everywhere, http only to a
// loopback test server.
func allowedURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return schemeAllowed(u)
}

func schemeAllowed(u *url.URL) bool {
	switch u.Scheme {
	case "https":
		return true
	case "http":
		host := u.Hostname()
		return host == "localhost" || (net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback())
	}
	return false
}

func redirectPolicy(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("program install: too many redirects")
	}
	if !schemeAllowed(req.URL) {
		return fmt.Errorf("program install: redirect to %s refused", req.URL.Scheme)
	}
	return nil
}

func tempFile(dir, pattern string) (string, func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	f, err := os.CreateTemp(dir, pattern)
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
		return errors.New("checksum mismatch")
	}
	return nil
}

// extractArchive unpacks the release .tgz into dstDir with the same
// confinement rules as the computer installer: no absolute paths, nothing
// escaping dstDir, symlinks only when their target stays inside.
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
			return fmt.Errorf("unsafe archive entry %q", hdr.Name)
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

func reportProgress(report func(dservice.ProgramProgress), phase string, got, total int64, message string) {
	if report == nil {
		return
	}
	report(dservice.ProgramProgress{Phase: phase, BytesFetched: got, BytesTotal: total, Message: message})
}
