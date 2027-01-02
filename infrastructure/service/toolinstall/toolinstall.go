// Package toolinstall installs the runtimes a plugin's servers start with, for
// the owner's own user: Node.js through nvm and Python packages' runner uv. It
// runs each project's own installer, pinned to one release and checked against
// its digest, and never touches a runtime that is already there.
package toolinstall

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/download"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// script is a project's installer at one release.
type script struct {
	url    string
	sha256 string
}

var (
	nvmScript = script{url: "https://raw.githubusercontent.com/nvm-sh/nvm/v0.42.0/install.sh", sha256: "0c41bdc6d7fb9aa87d07a6e2dbac8584bc0ef76d59a2bfab625a83fe36917b80"}
	uvScript  = script{url: "https://github.com/astral-sh/uv/releases/download/0.14.0/uv-installer.sh", sha256: "1cf969be5fcc047c827961e3d01261692caa370a456a3c422cdb1e8baed247f3"}
)

const scriptLimit = 1 << 20

// nvmInstallLTS installs the current long-term Node.js. nvm makes it the
// default only when the owner has none.
const nvmInstallLTS = `. "$NVM_DIR/nvm.sh" --no-use && nvm install --lts --no-progress`

// command is one process of a plan. A script step's installer is downloaded
// first and its path is the last argument.
type command struct {
	argv   []string
	script *script
	env    map[string]string
	// late looks argv[0] up when the step runs: an earlier step installs it.
	late bool
}

type plan struct {
	offer dservice.ToolOffer
	steps []command
}

// Host is what a plan is decided from, injected so a test can stand in for a
// machine.
type Host struct {
	GOOS     string
	Home     string
	Getenv   func(string) string
	LookPath func(string) (string, error)
	Exists   func(path string) bool
}

func localHost() Host {
	home, _ := os.UserHomeDir()
	return Host{GOOS: runtime.GOOS, Home: home, Getenv: os.Getenv, LookPath: system.LookPath, Exists: func(path string) bool {
		matches, err := filepath.Glob(path)
		return err == nil && len(matches) > 0
	}}
}

// Installer runs the plans, one at a time.
type Installer struct {
	mu   sync.Mutex
	host Host
	http *http.Client
}

func New() *Installer {
	return &Installer{host: localHost(), http: &http.Client{Timeout: 2 * time.Minute}}
}

func (i *Installer) Offer(ctx context.Context, tool string) (dservice.ToolOffer, error) {
	p, err := planFor(i.host, tool)
	if err != nil {
		return dservice.ToolOffer{}, err
	}
	if p.offer.Installed {
		p.offer.Version = version(ctx, i.host, tool)
	}
	return p.offer, nil
}

func (i *Installer) Install(ctx context.Context, tool string) (dservice.ToolOffer, error) {
	if !i.mu.TryLock() {
		return dservice.ToolOffer{}, dservice.ErrToolInstallRunning
	}
	defer i.mu.Unlock()
	p, err := planFor(i.host, tool)
	if err != nil || p.offer.Installed {
		return p.offer, err
	}
	if !p.offer.CanInstall {
		return p.offer, dservice.ErrToolInstallManual
	}
	tmp, err := os.MkdirTemp("", "nusashell-tool-")
	if err != nil {
		return p.offer, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	for _, step := range p.steps {
		if err := i.run(ctx, tmp, step); err != nil {
			return p.offer, err
		}
	}
	p, err = planFor(i.host, tool)
	if err != nil {
		return p.offer, err
	}
	if !p.offer.Installed {
		return p.offer, fmt.Errorf("the installer finished but NusaShell does not find %s", p.offer.Title)
	}
	p.offer.Version = version(ctx, i.host, tool)
	return p.offer, nil
}

func (i *Installer) run(ctx context.Context, tmp string, step command) error {
	argv := step.argv
	if step.script != nil {
		file := filepath.Join(tmp, "install.sh")
		if err := download.ToFileCapped(ctx, i.http, step.script.url, file, scriptLimit, 0, nil); err != nil {
			return fmt.Errorf("download the installer: %w", err)
		}
		body, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if sum := sha256.Sum256(body); hex.EncodeToString(sum[:]) != step.script.sha256 {
			return fmt.Errorf("%s is not the installer NusaShell knows, so it was not run", step.script.url)
		}
		argv = append(append([]string{}, argv...), file)
	}
	env := system.MergeEnv(system.LoginEnviron(os.Environ()), step.env)
	if step.late {
		env = system.MergeEnv(env, system.LoginVars("NVM_HOME", "NVM_SYMLINK"))
	}
	name, err := system.LookPathInEnv(argv[0], env)
	if err != nil {
		return fmt.Errorf("%s: %w", argv[0], err)
	}
	cmd := exec.CommandContext(ctx, name, argv[1:]...)
	// An installer must not pick up files of whatever folder NusaShell runs in.
	cmd.Dir, cmd.Env, cmd.WaitDelay = tmp, env, 5*time.Second
	if out, err := cmd.CombinedOutput(); err != nil {
		text := strings.TrimSpace(string(out))
		if len(text) > 4000 {
			text = text[len(text)-4000:]
		}
		return fmt.Errorf("%w\n%s", err, text)
	}
	return nil
}

// version is what the installed runtime calls itself; "" when it will not say.
func version(ctx context.Context, h Host, tool string) string {
	exe, err := h.LookPath(tool)
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "--version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(string(out)), "uv ")
}

// planFor decides how this machine gets tool. Deciding changes nothing.
func planFor(h Host, tool string) (plan, error) {
	has := func(name string) bool { _, err := h.LookPath(name); return err == nil }
	winget := func(id string) command {
		return command{argv: []string{"winget", "install", "--id", id, "--exact", "--source", "winget", "--silent", "--disable-interactivity", "--accept-package-agreements", "--accept-source-agreements"}}
	}
	var p plan
	switch tool {
	case dservice.ToolNode:
		p.offer = dservice.ToolOffer{Tool: tool, Title: "Node.js", Method: "nvm", Installed: has("node") && has("npx"),
			GuideURL: "https://nodejs.org/en/download", Guide: "Install Node.js on the machine running NusaShell, then check again."}
		if p.offer.Installed {
			break
		}
		if h.GOOS == "windows" {
			p.offer.GuideURL = "https://github.com/coreybutler/nvm-windows#readme"
			nvm := has("nvm")
			if !nvm && !has("winget") {
				break
			}
			if !nvm {
				p.steps = append(p.steps, winget("CoreyButler.NVMforWindows"))
				p.offer.Steps = append(p.offer.Steps, "Installs NVM for Windows with WinGet. Windows may ask for your permission.")
			}
			p.steps = append(p.steps, command{argv: []string{"nvm", "install", "lts"}, late: true}, command{argv: []string{"nvm", "use", "lts"}, late: true})
			p.offer.Steps = append(p.offer.Steps, "Installs the long-term version of Node.js and turns it on.")
			break
		}
		if h.Exists("/lib/ld-musl-*") {
			// nodejs.org has no build for musl, and nvm would compile one for an hour.
			p.offer.Guide = "This system needs its own Node.js package. On Alpine, run this as root, then check again: apk add nodejs npm"
			break
		}
		dir := filepath.Join(h.Home, ".nvm")
		if other := h.Getenv("NVM_DIR"); other != "" && filepath.Clean(other) != dir && h.Exists(filepath.Join(other, "nvm.sh")) {
			p.offer.Guide = "Your nvm is in " + other + ". Run nvm install --lts in a terminal, then restart NusaShell from there."
			break
		}
		if h.Home == "" || !has("bash") || !has("curl") && !has("wget") {
			break
		}
		env := map[string]string{"NVM_DIR": dir, "NODE_VERSION": "", "METHOD": "script"}
		if !h.Exists(filepath.Join(dir, "nvm.sh")) {
			p.steps = append(p.steps, command{argv: []string{"mkdir", "-p", dir}}, command{argv: []string{"bash", "--noprofile", "--norc"}, script: &nvmScript, env: env})
			p.offer.Steps = append(p.offer.Steps, "Installs nvm in ~/.nvm and adds it to your shell's startup file, so you can switch versions in a terminal.")
		}
		p.steps = append(p.steps, command{argv: []string{"bash", "--noprofile", "--norc", "-c", nvmInstallLTS}, env: env})
		p.offer.Steps = append(p.offer.Steps, "Installs the long-term version of Node.js with nvm. A default version you already chose stays.")
	case dservice.ToolUV:
		p.offer = dservice.ToolOffer{Tool: tool, Title: "uv", Method: "uv's own installer", Installed: has("uv") && has("uvx"),
			GuideURL: "https://docs.astral.sh/uv/getting-started/installation/", Guide: "Install uv on the machine running NusaShell, then check again."}
		if p.offer.Installed {
			break
		}
		if h.GOOS == "windows" {
			if has("winget") {
				p.offer.Method = "WinGet"
				p.steps = []command{winget("astral-sh.uv")}
				p.offer.Steps = []string{"Installs uv with WinGet, for your user only."}
			}
			break
		}
		if h.Home == "" || !has("sh") || !has("curl") && !has("wget") {
			break
		}
		p.steps = []command{{argv: []string{"sh"}, script: &uvScript, env: map[string]string{"UV_INSTALL_DIR": filepath.Join(h.Home, ".local", "bin"), "UV_NO_MODIFY_PATH": "1"}}}
		p.offer.Steps = []string{"Puts uv and uvx in ~/.local/bin. Your shell's startup files stay as they are."}
	default:
		return p, dservice.ErrToolUnknown
	}
	p.offer.CanInstall = len(p.steps) > 0
	if p.offer.Installed || p.offer.CanInstall {
		p.offer.Guide = ""
	}
	return p, nil
}
