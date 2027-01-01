// Package runtimes keeps llama.cpp itself on disk: official builds from its
// releases, builds from its source, and a llama-server the owner already
// has. A build counts as installed only after it has started here once.
//
// Layout, under the data directory:
//
//	llama/versions/<id>/      one build: llama-server and its libraries
//	llama/versions/<id>/nusashell.json
//	llama/active              the id in use
//	llama/src/                the source tree of builds from git
package runtimes

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/llama/proc"
	"github.com/jahrulnr/nusashell/infrastructure/service/archive"
	"github.com/jahrulnr/nusashell/infrastructure/service/download"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

const (
	projectWeb = "https://github.com/ggml-org/llama.cpp"
	projectAPI = "https://api.github.com/repos/ggml-org/llama.cpp"
	recordFile = "nusashell.json"
)

// MirrorEnv names a host that serves llama.cpp's releases where GitHub is
// not reachable: <mirror>/ggml-org/llama.cpp and
// <mirror>/api/repos/ggml-org/llama.cpp.
const MirrorEnv = "NUSASHELL_LLAMA_MIRROR"

// Runtimes implements the port.
type Runtimes struct {
	dir      string // <data>/llama
	web, api string
	client   *http.Client
	files    *http.Client // no overall deadline: a large file may take long
	check    *system.StartCheck
	lookPath func() string

	mu sync.Mutex // guards the active pointer and the version folders
}

var _ dservice.LlamaRuntimes = (*Runtimes)(nil)

// New builds the store under the data directory.
func New(dataDir string) *Runtimes {
	r := &Runtimes{
		dir: filepath.Join(dataDir, "llama"), web: projectWeb, api: projectAPI,
		client: &http.Client{Timeout: 30 * time.Second},
		files:  &http.Client{Transport: fileTransport()},
		// The first start can be slow: Windows scans new programs, and a
		// CUDA build loads hundreds of megabytes of libraries.
		check: &system.StartCheck{Args: []string{"--version"}, Timeout: 90 * time.Second},
		lookPath: func() string {
			path, err := system.LookPath("llama-server")
			if err != nil {
				return ""
			}
			return path
		},
	}
	if mirror := strings.TrimRight(os.Getenv(MirrorEnv), "/"); mirror != "" {
		if u, err := url.Parse(mirror); err == nil && u.Host != "" {
			r.web, r.api = mirror+"/ggml-org/llama.cpp", mirror+"/api/repos/ggml-org/llama.cpp"
		}
	}
	return r
}

func fileTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 60 * time.Second
	return t
}

func (r *Runtimes) versions() string { return filepath.Join(r.dir, "versions") }

// ServerName is the program's file name here.
func ServerName() string {
	if runtime.GOOS == "windows" {
		return "llama-server.exe"
	}
	return "llama-server"
}

// --- What is published ------------------------------------------------------

var (
	buildTag    = regexp.MustCompile(`^b\d{1,9}$`)
	stableTag   = regexp.MustCompile(`/releases/tag/v?([0-9][0-9.]*)$`)
	unreachable = "Could not ask GitHub which llama.cpp version is current. Check this computer's internet connection, then try again."
)

// Latest asks for the current stable version. Its release page carries no
// programs: a small file on it names the build that does.
func (r *Runtimes) Latest(ctx context.Context) (dservice.LlamaRelease, error) {
	offline := func(err error) error {
		return apperror.NewCoded(502, "llama_releases_unreachable", unreachable, err)
	}
	// The address of the latest release redirects to the one with its name.
	version := ""
	noFollow := *r.client
	noFollow.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.web+"/releases/latest", nil)
	if err != nil {
		return dservice.LlamaRelease{}, err
	}
	if resp, err := noFollow.Do(req); err == nil {
		resp.Body.Close()
		if m := stableTag.FindStringSubmatch(resp.Header.Get("Location")); m != nil {
			version = m[1]
		}
	}
	raw, err := r.read(ctx, r.web+"/releases/latest/download/nightly-tag.txt", 256)
	if err != nil {
		return dservice.LlamaRelease{}, offline(err)
	}
	tag := strings.TrimSpace(string(raw))
	if !buildTag.MatchString(tag) {
		return dservice.LlamaRelease{}, offline(fmt.Errorf("unexpected build name %q", tag))
	}
	return dservice.LlamaRelease{Version: version, Tag: tag}, nil
}

func (r *Runtimes) read(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, &download.StatusError{URL: url, Code: resp.StatusCode}
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

// assets lists one build's files with their checksums.
func (r *Runtimes) assets(ctx context.Context, tag string) ([]dservice.LlamaAsset, error) {
	raw, err := r.read(ctx, r.api+"/releases/tags/"+tag, 16<<20)
	if err != nil {
		if status, ok := errors.AsType[*download.StatusError](err); ok {
			switch status.Code {
			case http.StatusNotFound:
				return nil, apperror.NewCoded(404, "llama_version_gone", "llama.cpp "+tag+" is not published. Choose another version.", err)
			case http.StatusForbidden, http.StatusTooManyRequests:
				// The limit counts a whole network, so an owner behind a
				// provider's shared address meets it without a request of
				// their own. The release page knows the same and has none.
				if out, err := r.pageAssets(ctx, tag); err == nil && len(out) > 0 {
					return out, nil
				}
				return nil, apperror.NewCoded(429, "github_busy", "GitHub is limiting requests from this network. Try again in an hour.", err)
			}
		}
		return nil, apperror.NewCoded(502, "llama_releases_unreachable", unreachable, err)
	}
	var wire struct {
		Assets []struct {
			Name   string `json:"name"`
			Size   int64  `json:"size"`
			Digest string `json:"digest"`
			URL    string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, apperror.NewCoded(502, "llama_releases_unreachable", unreachable, err)
	}
	out := make([]dservice.LlamaAsset, 0, len(wire.Assets))
	for _, a := range wire.Assets {
		sum, _ := strings.CutPrefix(a.Digest, "sha256:")
		out = append(out, dservice.LlamaAsset{
			Name: a.Name, Size: a.Size, SHA256: sum,
			URL: r.web + "/releases/download/" + tag + "/" + url.PathEscape(a.Name),
		})
	}
	return out, nil
}

var (
	pageFile = regexp.MustCompile(`href="[^"]*/releases/download/([^"/]+)/([^"/]+)"`)
	pageSum  = regexp.MustCompile(`sha256:([0-9a-f]{64})`)
)

// pageAssets reads the same list from the release page. It names no exact
// sizes; sized asks for those of the files that are taken. A file without a
// checksum beside it is left without one, and Install refuses it.
func (r *Runtimes) pageAssets(ctx context.Context, tag string) ([]dservice.LlamaAsset, error) {
	raw, err := r.read(ctx, r.web+"/releases/expanded_assets/"+tag, 16<<20)
	if err != nil {
		return nil, err
	}
	page := string(raw)
	at := pageFile.FindAllStringSubmatchIndex(page, -1)
	var out []dservice.LlamaAsset
	for i, m := range at {
		end := len(page)
		if i+1 < len(at) {
			end = at[i+1][0]
		}
		name, err := url.PathUnescape(page[m[4]:m[5]])
		if err != nil || page[m[2]:m[3]] != tag {
			continue
		}
		a := dservice.LlamaAsset{Name: name, URL: r.web + "/releases/download/" + tag + "/" + url.PathEscape(name)}
		if sum := pageSum.FindStringSubmatch(page[m[1]:end]); sum != nil {
			a.SHA256 = sum[1]
		}
		out = append(out, a)
	}
	return out, nil
}

// sized fills in a size the list did not give. Without an answer it stays
// unknown, and only the progress bar is the poorer.
func (r *Runtimes) sized(ctx context.Context, a dservice.LlamaAsset) dservice.LlamaAsset {
	if a.Size > 0 {
		return a
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, a.URL, nil)
	if err != nil {
		return a
	}
	if resp, err := r.client.Do(req); err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK && resp.ContentLength > 0 {
			a.Size = resp.ContentLength
		}
	}
	return a
}

// --- What is installed ------------------------------------------------------

type record struct {
	Build       dservice.LlamaBuild `json:"build"`
	Version     string              `json:"version"`
	Tag         string              `json:"tag"`
	Commit      string              `json:"commit"`
	InstalledAt time.Time           `json:"installedAt"`
}

// Installed lists the builds on disk, newest first, then the owner's own.
func (r *Runtimes) Installed() []dservice.LlamaInstalledRuntime {
	entries, _ := os.ReadDir(r.versions())
	var out []dservice.LlamaInstalledRuntime
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(r.versions(), e.Name())
		raw, err := os.ReadFile(filepath.Join(dir, recordFile))
		if err != nil {
			continue
		}
		var rec record
		if json.Unmarshal(raw, &rec) != nil {
			continue
		}
		program := filepath.Join(dir, ServerName())
		out = append(out, dservice.LlamaInstalledRuntime{
			ID: e.Name(), Build: rec.Build, Version: rec.Version, Tag: rec.Tag, Commit: rec.Commit,
			InstalledAt: rec.InstalledAt, Path: program, Reason: r.check.Reason(program),
		})
	}
	slices.SortFunc(out, func(a, b dservice.LlamaInstalledRuntime) int {
		return cmp.Or(b.InstalledAt.Compare(a.InstalledAt), strings.Compare(a.ID, b.ID))
	})
	if own := r.lookPath(); own != "" {
		out = append(out, dservice.LlamaInstalledRuntime{
			ID: dservice.LlamaSystemRuntime, Build: dservice.LlamaBuildSystem, Path: own, Reason: r.check.Reason(own),
		})
	}
	return out
}

func (r *Runtimes) activeFile() string { return filepath.Join(r.dir, "active") }

// Active is the build in use.
func (r *Runtimes) Active() (dservice.LlamaInstalledRuntime, bool) {
	raw, err := os.ReadFile(r.activeFile())
	if err != nil {
		return dservice.LlamaInstalledRuntime{}, false
	}
	id := strings.TrimSpace(string(raw))
	for _, in := range r.Installed() {
		if in.ID == id {
			return in, true
		}
	}
	return dservice.LlamaInstalledRuntime{}, false
}

// Use switches to an installed build that starts here.
func (r *Runtimes) Use(id string) error {
	for _, in := range r.Installed() {
		if in.ID != id {
			continue
		}
		if in.Reason != "" {
			return apperror.New(409, "This version does not start on this computer: "+in.Reason+".", nil)
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.setActive(id)
	}
	return apperror.New(404, "This version is not installed.", nil)
}

func (r *Runtimes) setActive(id string) error {
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return err
	}
	tmp := r.activeFile() + ".tmp"
	if err := os.WriteFile(tmp, []byte(id+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, r.activeFile())
}

// Remove deletes one build. The caller stops a server that runs it first.
func (r *Runtimes) Remove(id string) error {
	if id == dservice.LlamaSystemRuntime {
		return apperror.New(409, "This llama-server was not installed by NusaShell, so NusaShell does not remove it.", nil)
	}
	if id == "" || id != filepath.Base(id) || strings.HasPrefix(id, ".") {
		return apperror.New(404, "This version is not installed.", nil)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	dir := filepath.Join(r.versions(), id)
	if _, err := os.Stat(dir); err != nil {
		return apperror.New(404, "This version is not installed.", nil)
	}
	r.check.Forget(filepath.Join(dir, ServerName()))
	if err := removeAll(dir); err != nil {
		return err
	}
	if raw, err := os.ReadFile(r.activeFile()); err == nil && strings.TrimSpace(string(raw)) == id {
		_ = os.Remove(r.activeFile())
	}
	return nil
}

// removeAll deletes a folder that a program just ended in may still hold for
// a moment on Windows.
func removeAll(dir string) error {
	var err error
	for range 10 {
		if err = os.RemoveAll(dir); err == nil {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return err
}

// Sweep drops what an interrupted install left behind.
func (r *Runtimes) Sweep() {
	entries, _ := os.ReadDir(r.versions())
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			_ = os.RemoveAll(filepath.Join(r.versions(), e.Name()))
		}
	}
}

// --- Install an official build ----------------------------------------------

// Install implements the port. Nothing changes for the build in use until
// the new one has been downloaded, verified, and started once.
func (r *Runtimes) Install(ctx context.Context, build dservice.LlamaBuild, tag, driverCUDA string, report func(dservice.LlamaProgress)) (dservice.LlamaInstalledRuntime, error) {
	var none dservice.LlamaInstalledRuntime
	report(dservice.LlamaProgress{Phase: dservice.LlamaPhasePrepare})
	rel := dservice.LlamaRelease{Tag: tag}
	latest, err := r.Latest(ctx)
	if tag == "" || latest.Tag == tag {
		if err != nil {
			return none, err
		}
		rel = latest
	}
	if !buildTag.MatchString(rel.Tag) {
		return none, apperror.New(400, "A version is named like b13865.", nil)
	}
	if rel.Assets, err = r.assets(ctx, rel.Tag); err != nil {
		return none, err
	}
	assets, err := dservice.PickLlamaAssets(rel, build, runtime.GOOS, runtime.GOARCH, driverCUDA)
	if err != nil {
		return none, apperror.New(409, err.Error()+".", nil)
	}
	var total int64
	for i, a := range assets {
		a = r.sized(ctx, a)
		assets[i] = a
		if a.SHA256 == "" {
			return none, apperror.New(502, "GitHub lists no checksum for "+a.Name+", so it was not installed.", nil)
		}
		total += a.Size
	}
	// Unpacked, a build takes about three times its archive; the archive
	// stays until it is unpacked.
	if err := r.room(total * 4); err != nil {
		return none, err
	}
	if err := os.MkdirAll(r.versions(), 0o755); err != nil {
		return none, err
	}
	stage, err := os.MkdirTemp(r.versions(), ".stage-*")
	if err != nil {
		return none, err
	}
	defer os.RemoveAll(stage)
	tree := filepath.Join(stage, "tree")
	if err := os.Mkdir(tree, 0o755); err != nil {
		return none, err
	}
	var done int64
	for _, a := range assets {
		file := filepath.Join(stage, a.Name)
		fetch := download.Resumable{Client: r.files}
		if err := fetch.Fetch(ctx, a.URL, file, a.Size, func(got int64) {
			report(dservice.LlamaProgress{Phase: dservice.LlamaPhaseDownload, Done: done + got, Total: total})
		}); err != nil {
			return none, downloadProblem(ctx, err)
		}
		done += a.Size
		report(dservice.LlamaProgress{Phase: dservice.LlamaPhaseVerify})
		if err := verify(file, a.SHA256); err != nil {
			return none, err
		}
		report(dservice.LlamaProgress{Phase: dservice.LlamaPhaseExtract})
		if err := archive.Unpack(file, tree, underTop); err != nil {
			return none, fmt.Errorf("llama.cpp could not be unpacked: %w", err)
		}
		_ = os.Remove(file)
	}
	rec := record{Build: build, Version: rel.Version, Tag: rel.Tag, InstalledAt: time.Now().UTC()}
	return r.adopt(ctx, tree, rel.Tag+"-"+string(build), rec, report)
}

// underTop drops the folder a release archive wraps its files in.
func underTop(entry string) string {
	top, rest, ok := strings.Cut(entry, "/")
	if ok && strings.HasPrefix(top, "llama-") {
		return rest
	}
	return entry
}

func (r *Runtimes) room(need int64) error {
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return err
	}
	free, _, err := system.DiskSpace(r.dir)
	if err == nil && int64(free) < need {
		return apperror.NewCoded(507, "disk_full", fmt.Sprintf("Not enough disk space: llama.cpp needs about %s and %s is free.", dservice.SizeGB(need), dservice.SizeGB(int64(free))), nil)
	}
	return nil
}

func downloadProblem(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, download.ErrDiskFull):
		return apperror.NewCoded(507, "disk_full", "The disk is full. Free some space, then try again.", err)
	}
	return apperror.NewCoded(502, "download_failed", "The download kept breaking off. Check this computer's internet connection, then try again.", err)
}

func verify(file, want string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), want) {
		return apperror.NewCoded(502, "checksum_mismatch", "The downloaded file is not the one llama.cpp published, so it was not installed. Try again.", nil)
	}
	return nil
}

// adopt starts the staged build once, moves it in place, and makes it the
// active one. A build that does not start never replaces one that does.
func (r *Runtimes) adopt(ctx context.Context, tree, id string, rec record, report func(dservice.LlamaProgress)) (dservice.LlamaInstalledRuntime, error) {
	var none dservice.LlamaInstalledRuntime
	report(dservice.LlamaProgress{Phase: dservice.LlamaPhaseCheck})
	program := filepath.Join(tree, ServerName())
	if _, err := os.Stat(program); err != nil {
		return none, fmt.Errorf("the llama.cpp download holds no %s", ServerName())
	}
	_ = os.Chmod(program, 0o755)
	version, err := r.try(ctx, program, "--version")
	if err != nil {
		if ctx.Err() != nil {
			return none, ctx.Err()
		}
		return none, apperror.NewCoded(409, "llama_does_not_start", "llama.cpp was downloaded but does not start here: "+system.StartFailure(program, err, version)+".", err)
	}
	if m := versionLine.FindStringSubmatch(version); m != nil {
		rec.Commit = m[1]
	}
	if rec.Build.GPU() {
		devices, err := r.try(ctx, program, "--list-devices")
		if err != nil || !HasDevice(devices) {
			if ctx.Err() != nil {
				return none, ctx.Err()
			}
			return none, ErrNoDevice
		}
	}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return none, err
	}
	if err := os.WriteFile(filepath.Join(tree, recordFile), raw, 0o644); err != nil {
		return none, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	dest := filepath.Join(r.versions(), id)
	if _, err := os.Stat(dest); err == nil {
		r.check.Forget(filepath.Join(dest, ServerName()))
		if err := removeAll(dest); err != nil {
			// Windows keeps a running program's files. The same build under
			// another name does the job until the old one can go.
			dest = filepath.Join(r.versions(), id+"-"+time.Now().UTC().Format("150405"))
		}
	}
	if err := os.Rename(tree, dest); err != nil {
		return none, err
	}
	id = filepath.Base(dest)
	if err := r.setActive(id); err != nil {
		return none, err
	}
	return dservice.LlamaInstalledRuntime{
		ID: id, Build: rec.Build, Version: rec.Version, Tag: rec.Tag, Commit: rec.Commit,
		InstalledAt: rec.InstalledAt, Path: filepath.Join(dest, ServerName()),
	}, nil
}

// ErrNoDevice is a graphics build that found no card it can use; the caller
// falls back to the processor.
var ErrNoDevice = errors.New("llama.cpp found no graphics card it can use")

var (
	versionLine = regexp.MustCompile(`commit ([0-9a-f]{7,40})`)
	deviceLine  = regexp.MustCompile(`(?m)^\s+[A-Za-z]+\d+\s*:`)
)

// HasDevice reads the answer of --list-devices.
func HasDevice(output string) bool { return deviceLine.MatchString(output) }

func (r *Runtimes) try(ctx context.Context, program, arg string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, r.check.Timeout)
	defer cancel()
	cmd := exec.Command(program, arg)
	cmd.Env = system.LoginEnviron(os.Environ())
	cmd.Dir = filepath.Dir(program)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	err := proc.Run(ctx, cmd)
	return out.String(), err
}

// Prune deletes every build but the active one and the newest other, which
// stays to go back to. It answers quietly: a build still in use goes next
// time.
func (r *Runtimes) Prune() {
	active, ok := r.Active()
	if !ok {
		return
	}
	spare := ""
	for _, in := range r.Installed() {
		if in.ID == active.ID || in.ID == dservice.LlamaSystemRuntime {
			continue
		}
		if spare == "" && in.Usable() {
			spare = in.ID
			continue
		}
		r.mu.Lock()
		_ = os.RemoveAll(filepath.Join(r.versions(), in.ID))
		r.mu.Unlock()
	}
}
