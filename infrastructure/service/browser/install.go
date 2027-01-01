package browser

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// cftPlatforms maps GOOS/GOARCH onto Chrome for Testing platforms. Google
// ships no linux/arm64 build, so proot on Android goes through the
// distro's package manager.
var cftPlatforms = map[string]string{
	"linux/amd64":   "linux64",
	"darwin/amd64":  "mac-x64",
	"darwin/arm64":  "mac-arm64",
	"windows/amd64": "win64",
	"windows/386":   "win32",
}

// cftIndex lists the current Chrome for Testing downloads.
var cftIndex = "https://googlechromelabs.github.io/chrome-for-testing/last-known-good-versions-with-downloads.json"

// pkgManagers are probed on PATH in order. On Ubuntu `chromium` is a snap
// stub that installs but may not run; the resolve after the install
// reports that honestly.
var pkgManagers = []struct{ id, bin, pkg, label string }{
	{"apt", "apt-get", "chromium", "Debian / proot-distro"},
	{"dnf", "dnf", "chromium", "Fedora / RHEL"},
	{"pacman", "pacman", "chromium", "Arch"},
	{"apk", "apk", "chromium", "Alpine"},
	{"zypper", "zypper", "chromium", "openSUSE"},
}

var lookPath = system.LookPath

// prootLike reports a proot userland (Termux's proot-distro and the like):
// an Android kernel under a Linux distro, or proot's own environment.
// Chrome cannot build its sandbox there.
func prootLike() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	for _, k := range []string{"PROOT_L2S_DIR", "PROOT_TMP_DIR", "PROOT_LOADER", "PROOT_NO_SECCOMP"} {
		if os.Getenv(k) != "" {
			return true
		}
	}
	if strings.Contains(os.Getenv("LD_PRELOAD"), "proot") {
		return true
	}
	rel, err := os.ReadFile("/proc/sys/kernel/osrelease")
	return err == nil && strings.Contains(strings.ToLower(string(rel)), "android")
}

// epelGuide is the RHEL family's advice: chromium lives in EPEL there,
// and adding a repository is the administrator's own choice — NusaShell
// never adds one.
const epelGuide = "Chromium for this system comes from the EPEL repository, which is not enabled here. Adding a repository is your choice."

// manualGuide is the advice beside a method NusaShell cannot run on this
// host: the commands are shown for an administrator to run.
const manualGuide = "Run this as an administrator on the machine running NusaShell, then check again."

// osRelease is what /etc/os-release says about the distribution — the two
// fields the offer reads.
type osRelease struct {
	ID     string
	IDLike []string
}

// rhelFamily reports a Red Hat Enterprise Linux family host — CentOS
// Stream, RHEL, Rocky, Alma — never Fedora, whose own repositories carry
// chromium.
func (o osRelease) rhelFamily() bool {
	if o.ID == "fedora" {
		return false
	}
	if o.ID == "rhel" || o.ID == "centos" {
		return true
	}
	return slices.Contains(o.IDLike, "rhel") || slices.Contains(o.IDLike, "centos")
}

// ubuntuFamily reports Ubuntu and its derivatives: there apt's chromium is
// chromium-browser, a stub that installs the snap — never a kind of
// chromium a headless browser can start — so the apt method is not offered.
func (o osRelease) ubuntuFamily() bool {
	return o.ID == "ubuntu" || slices.Contains(o.IDLike, "ubuntu")
}

// installHost is what the offer and the install plan read from the
// machine: how administrator steps run, which package managers exist, the
// distribution family and its repositories, whether pacman's database
// knows chromium, and whether the Chrome for Testing build could run here.
// Tests build it by hand.
type installHost struct {
	elevated       system.Elevated
	bins           map[string]string // pkg manager id → path on PATH
	rhel           bool
	epel           bool
	ubuntu         bool
	pacmanChromium bool
	download       bool
}

// hostElevated is the host's elevation rule for an install step: root runs
// it, password-free sudo runs it, anything else shows the commands.
func hostElevated(lookup func(string) (string, error)) system.Elevated {
	return system.HostElevated(lookup, func(sudo string, steps [][]string) bool {
		probe, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return system.SudoAllows(probe, sudo, steps)
	})
}

// hostInstallFacts reads the host's facts: elevation, package managers on
// PATH, the RHEL family and its EPEL repository, pacman's database, and
// whether the download could run.
func hostInstallFacts(lookup func(string) (string, error)) installHost {
	h := installHost{elevated: hostElevated(lookup)}
	h.bins = map[string]string{}
	for _, pm := range pkgManagers {
		if bin, err := lookup(pm.bin); err == nil {
			h.bins[pm.id] = bin
		}
	}
	h.download = downloadRunnable()
	rel := readOSRelease()
	h.ubuntu = rel.ubuntuFamily()
	if rel.rhelFamily() {
		h.rhel = true
		if bin, ok := h.bins["dnf"]; ok {
			h.epel = epelEnabled(bin)
		}
	}
	if bin, ok := h.bins["pacman"]; ok {
		h.pacmanChromium = pacmanKnows(bin, "chromium")
	}
	return h
}

// plannedMethod is one offered method with the argv steps that run it —
// nil when NusaShell cannot run it on this host.
type plannedMethod struct {
	method dservice.BrowserInstallMethod
	steps  [][]string
}

// planMethods builds the offer's methods from the host's facts: the Chrome
// for Testing download where its loader exists, then each package manager
// found. guide and guideCommands carry host advice that is not itself a
// method — the EPEL repository on the RHEL family, or "run this as an
// administrator" when a method needs one.
func planMethods(h installHost, installDir string) (methods []plannedMethod, guide string, guideCommands []string) {
	if installDir != "" && h.download {
		if plat := cftPlatforms[runtime.GOOS+"/"+runtime.GOARCH]; plat != "" {
			methods = append(methods, plannedMethod{method: dservice.BrowserInstallMethod{
				ID: "download", Label: "Download Chrome for Testing (headless shell)",
				Detail: "chrome-headless-shell " + plat + " into " + installDir, CanRun: true,
			}})
		}
	}
	manual := false
	for _, pm := range pkgManagers {
		bin, ok := h.bins[pm.id]
		if !ok {
			continue
		}
		if pm.id == "apt" && h.ubuntu {
			// Ubuntu's apt chromium is chromium-browser, a snap stub that
			// cannot run as a headless browser: the download is the way
			// there, and with no download (arm64) the "install it
			// yourself" advice stands.
			continue
		}
		if pm.id == "dnf" && h.rhel && !h.epel {
			// chromium is an EPEL package on the RHEL family; enabling a
			// repository is the administrator's choice, so the offer names
			// it and the verified commands instead of offering a button.
			guide = epelGuide
			guideCommands = []string{
				h.elevated.Display("dnf", "install", "-y", "epel-release"),
				h.elevated.Display("dnf", "install", "-y", pm.pkg),
			}
			continue
		}
		if pm.id == "pacman" && !h.pacmanChromium {
			// A database refresh alone may leave Arch partially upgraded, so
			// the system update is the owner's own action, exactly as for Git.
			methods = append(methods, plannedMethod{method: dservice.BrowserInstallMethod{
				ID: "pkg:pacman", Label: "Install " + pm.pkg + " with pacman",
				Detail:    "pacman -Syu " + pm.pkg + " (the package database does not know it yet)",
				NeedsRoot: true, CanRun: false,
				Commands: []string{h.elevated.Display("pacman", "-Syu", pm.pkg)},
			}})
			manual = true
			continue
		}
		args, ok := pkgArgs(pm.bin, pm.pkg)
		if !ok {
			continue
		}
		steps, commands := h.elevated.Plan(bin, pm.bin, args)
		if len(steps) == 0 {
			manual = true
		}
		methods = append(methods, plannedMethod{
			method: dservice.BrowserInstallMethod{
				ID: "pkg:" + pm.id, Label: "Install " + pm.pkg + " with " + pm.bin,
				Detail:    pm.bin + " install " + pm.pkg + " (" + pm.label + ")",
				NeedsRoot: true, CanRun: len(steps) > 0, Commands: commands,
			},
			steps: steps,
		})
	}
	if guide == "" && manual {
		guide = manualGuide
	}
	return methods, guide, guideCommands
}

// InstallOffer reports the executable that resolves, or how to get one.
// Verified says whether that one was seen to start: always on Linux, where the
// lookup starts it, and elsewhere once a launch proved it.
func (m *Manager) InstallOffer() dservice.BrowserInstallOffer {
	recheckBroken()
	return m.offer()
}

// offer is InstallOffer with what is already known about each browser.
func (m *Manager) offer() dservice.BrowserInstallOffer {
	offer := dservice.BrowserInstallOffer{Platform: runtime.GOOS + "/" + runtime.GOARCH, Proot: prootLike(), Methods: []dservice.BrowserInstallMethod{}}
	p, searched, unusable, err := searchExec(m.opts.ExecPath, "browser.exec", m.opts.InstallDir)
	if err == nil {
		if reason, ok := startable(p); ok {
			offer.ExecPath, offer.Verified = p, startVerified(p)
			return offer
		} else {
			unusable = append(unusable, unusableBrowser{Path: p, Reason: reason})
		}
	}
	offer.Missing, offer.Searched = true, searched
	for _, u := range unusable {
		offer.Unusable = append(offer.Unusable, dservice.BrowserUnusable{Path: u.Path, Reason: u.Reason})
	}
	planned, guide, guideCommands := planMethods(hostInstallFacts(lookPath), m.opts.InstallDir)
	for _, p := range planned {
		offer.Methods = append(offer.Methods, p.method)
	}
	offer.Guide, offer.Commands = guide, guideCommands
	return offer
}

// VerifyStart proves that the browser the offer named starts, and answers the
// offer as it stands then: verified, or the next browser, or what is wrong.
func (m *Manager) VerifyStart(ctx context.Context) dservice.BrowserInstallOffer {
	offer := m.InstallOffer()
	for !offer.Missing && !offer.Verified {
		if _, ok := proveStart(ctx, offer.ExecPath); !ok && !startRefused(offer.ExecPath) {
			// No definite answer: the offer stays, unverified.
			return offer
		}
		offer = m.offer()
	}
	return offer
}

// Install runs one offered method and resolves the executable afterwards.
// Only the methods listed here run; nothing the caller sends becomes a
// command. An install reports success only after the executable starts.
func (m *Manager) Install(ctx context.Context, method string, log io.Writer) (string, error) {
	switch {
	case method == "download":
		plat := cftPlatforms[runtime.GOOS+"/"+runtime.GOARCH]
		if plat == "" {
			return "", fmt.Errorf("no Chrome for Testing build exists for %s/%s", runtime.GOOS, runtime.GOARCH)
		}
		if !downloadRunnable() {
			return "", errors.New("the Chrome for Testing build needs the glibc loader /lib64/ld-linux-x86-64.so.2, which this system does not have; install the distribution's chromium instead")
		}
		if m.opts.InstallDir == "" {
			return "", errors.New("no install folder is configured")
		}
		if err := installHeadlessShell(ctx, plat, m.opts.InstallDir, log); err != nil {
			return "", err
		}
		if err := ensureSharedLibraries(ctx, downloadPath(plat, m.opts.InstallDir), log); err != nil {
			return "", err
		}
	case strings.HasPrefix(method, "pkg:"):
		id := strings.TrimPrefix(method, "pkg:")
		planned, _, _ := planMethods(hostInstallFacts(lookPath), m.opts.InstallDir)
		found := false
		var chosen plannedMethod
		for _, p := range planned {
			if p.method.ID == method {
				chosen, found = p, true
				break
			}
		}
		if !found {
			known := false
			for _, pm := range pkgManagers {
				if pm.id == id {
					known = true
				}
			}
			if !known {
				return "", fmt.Errorf("unknown install method %q", method)
			}
			// A known manager that the offer left out is one this host
			// cannot take (chromium without EPEL on the RHEL family).
			return "", fmt.Errorf("%s install is not offered on this host", method)
		}
		if len(chosen.steps) == 0 {
			return "", &dservice.BrowserInstallManual{Commands: chosen.method.Commands}
		}
		if err := runSteps(ctx, chosen.steps, log); err != nil {
			return "", err
		}
	default:
		return "", fmt.Errorf("unknown install method %q", method)
	}
	p, _, err := resolveExec(m.opts.ExecPath, "browser.exec", m.opts.InstallDir)
	if err != nil {
		return "", fmt.Errorf("the install ran but no browser executable resolves: %w", err)
	}
	fmt.Fprintf(log, "Starting %s to check it\n", p)
	if reason, ok := proveStart(ctx, p); !ok {
		return "", fmt.Errorf("the browser at %s cannot start: %s", p, reason)
	}
	fmt.Fprintf(log, "\nResolved executable: %s\n", p)
	return p, nil
}

// installHeadlessShell downloads the Stable chrome-headless-shell zip and
// unpacks it under root, where resolveExec finds it.
func installHeadlessShell(ctx context.Context, plat, root string, log io.Writer) error {
	fmt.Fprintf(log, "Fetching %s\n", cftIndex)
	var body bytes.Buffer
	if err := download(ctx, cftIndex, &body, 8<<20); err != nil {
		return fmt.Errorf("could not read the Chrome for Testing index: %w", err)
	}
	var doc struct {
		Channels map[string]struct {
			Downloads map[string][]struct {
				Platform string `json:"platform"`
				URL      string `json:"url"`
			} `json:"downloads"`
		} `json:"channels"`
	}
	if err := json.Unmarshal(body.Bytes(), &doc); err != nil {
		return fmt.Errorf("bad Chrome for Testing index: %w", err)
	}
	url := ""
	for _, d := range doc.Channels["Stable"].Downloads["chrome-headless-shell"] {
		if d.Platform == plat {
			url = d.URL
		}
	}
	if url == "" {
		return fmt.Errorf("the index lists no chrome-headless-shell for %s", plat)
	}
	fmt.Fprintf(log, "Downloading %s\n", url)
	tmp, err := os.CreateTemp("", "nusashell-chrome-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = download(ctx, url, tmp, 512<<20)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}
	z, err := zip.OpenReader(tmp.Name())
	if err != nil {
		return fmt.Errorf("the download is not a valid zip: %w", err)
	}
	defer z.Close()
	fmt.Fprintf(log, "Extracting to %s\n", root)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	base := filepath.Clean(root) + string(os.PathSeparator)
	for _, f := range z.File {
		target := filepath.Join(root, f.Name)
		if !strings.HasPrefix(filepath.Clean(target), base) {
			return fmt.Errorf("zip entry escapes the install folder: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("zip entry is a link: %s", f.Name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, f.Mode().Perm()|0o644)
		if err == nil {
			_, err = io.Copy(out, rc)
			if cerr := out.Close(); err == nil {
				err = cerr
			}
		}
		_ = rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// download copies url into w, refusing a body over limit.
func download(ctx context.Context, url string, w io.Writer, limit int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, limit+1))
	if err == nil && n > limit {
		err = fmt.Errorf("larger than %d MB", limit>>20)
	}
	return err
}

// pkgArgs is the install steps for pkg under one package manager. apt-get
// refreshes the index first; pacman runs with --needed so an existing
// chromium is not reinstalled, and its database is checked before the
// method is offered.
func pkgArgs(bin, pkg string) ([][]string, bool) {
	switch bin {
	case "apt-get":
		return [][]string{{"update"}, {"install", "-y", pkg}}, true
	case "dnf", "zypper":
		return [][]string{{"install", "-y", pkg}}, true
	case "pacman":
		return [][]string{{"-S", "--needed", "--noconfirm", pkg}}, true
	case "apk":
		return [][]string{{"add", pkg}}, true
	}
	return nil, false
}

// runSteps runs planned argv steps in order, streaming each to log. apt-get
// runs noninteractive so debconf cannot stall it.
func runSteps(ctx context.Context, steps [][]string, log io.Writer) error {
	for _, args := range steps {
		fmt.Fprintf(log, "$ %s\n", strings.Join(args, " "))
		env := append(system.LoginEnviron(os.Environ()), "DEBIAN_FRONTEND=noninteractive")
		resolved, err := system.LookPathInEnv(args[0], env)
		if err != nil {
			return fmt.Errorf("%s: %w", args[0], err)
		}
		cmd := exec.CommandContext(ctx, resolved, args[1:]...)
		cmd.Env = env
		cmd.Stdout, cmd.Stderr = log, log
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s: %w", strings.Join(args, " "), err)
		}
	}
	return nil
}

// pacmanKnows answers `pacman -Si <pkg>`: a package database that knows the
// package. A packaged script var so tests answer without pacman.
var pacmanKnows = func(bin, pkg string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, bin, "-Si", pkg).Run() == nil
}

// downloadPath is where the Chrome for Testing archive unpacks: the
// install folder holds one directory per platform.
func downloadPath(plat, installDir string) string {
	return filepath.Join(installDir, "chrome-headless-shell-"+plat, "chrome-headless-shell")
}

// isExecutableFile reports a file this platform can run. Windows mode bits
// are synthetic, so the extension decides there.
func isExecutableFile(p string) bool {
	st, err := os.Stat(p)
	if err != nil || st.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		switch strings.ToLower(filepath.Ext(p)) {
		case ".exe", ".bat", ".cmd", ".com":
			return true
		}
		return false
	}
	return st.Mode()&0o111 != 0
}
