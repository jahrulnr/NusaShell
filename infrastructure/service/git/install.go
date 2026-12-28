package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// Installer installs the host Git shared by source control and plugins.
type Installer struct {
	mu sync.Mutex
}

// installPlan pairs the UI offer with the exact commands the server runs.
// Client input is never part of a command.
type installPlan struct {
	offer dservice.GitInstallOffer
	steps [][]string
}

func (i *Installer) Offer(ctx context.Context) dservice.GitInstallOffer {
	return hostInstallPlan(ctx).offer
}

func (i *Installer) Install(ctx context.Context) (dservice.GitInstallOffer, error) {
	if !i.mu.TryLock() {
		return dservice.GitInstallOffer{}, dservice.ErrGitInstallRunning
	}
	defer i.mu.Unlock()
	plan := hostInstallPlan(ctx)
	if plan.offer.Installed {
		return plan.offer, nil
	}
	if !plan.offer.CanInstall {
		return plan.offer, dservice.ErrGitInstallManual
	}
	output := &tail{limit: messageLimit}
	for _, step := range plan.steps {
		cmd := exec.CommandContext(ctx, step[0], step[1:]...)
		cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive", "HOMEBREW_NO_AUTO_UPDATE=1")
		cmd.Stdout, cmd.Stderr, cmd.WaitDelay = output, output, waitDelay
		if err := cmd.Run(); err != nil {
			return plan.offer, fmt.Errorf("%s: %w\n%s", plan.offer.Method, err, strings.TrimSpace(string(output.bytes())))
		}
	}
	if _, err := system.LookPath("git"); err != nil {
		return plan.offer, fmt.Errorf("the installer finished but Git is unavailable to NusaShell: %w", err)
	}
	return dservice.GitInstallOffer{Installed: true}, nil
}

func hostInstallPlan(ctx context.Context) installPlan {
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return planInstall(runtime.GOOS, os.Geteuid() == 0, system.InContainer(), system.LookPath, func(pacman string) bool {
		return exec.CommandContext(probe, pacman, "-Si", "git").Run() == nil
	}, func(sudo string, steps [][]string) bool {
		// Check for prompt-free root access and permission to run each exact
		// installer step. Every install step still uses -n at execution time.
		if err := exec.CommandContext(probe, sudo, "-n", "-k", "--", "/bin/true").Run(); err != nil {
			return false
		}
		for _, step := range steps {
			args := slices.Concat([]string{"-n", "-k", "-l", "--"}, step)
			if err := exec.CommandContext(probe, sudo, args...).Run(); err != nil {
				return false
			}
		}
		return true
	})
}

// planInstall selects an installation recipe from host facts. Discovering a
// recipe never starts a package manager or changes the host.
func planInstall(goos string, root, container bool, lookup func(string) (string, error), pacmanHasGit func(string) bool, allowSudo func(string, [][]string) bool) installPlan {
	if _, err := lookup("git"); err == nil {
		return installPlan{offer: dservice.GitInstallOffer{Installed: true}}
	}
	plan := installPlan{offer: dservice.GitInstallOffer{GuideURL: "https://git-scm.com/install"}}
	switch goos {
	case "windows":
		plan.offer.GuideURL = "https://git-scm.com/install/windows"
		plan.offer.Guide = "Install Git for Windows on the machine running NusaShell."
		if bin, err := lookup("winget"); err == nil {
			plan.offer.Method = "WinGet"
			plan.steps = [][]string{{bin, "install", "--id", "Git.Git", "--exact", "--source", "winget", "--scope", "user", "--silent", "--disable-interactivity", "--accept-package-agreements", "--accept-source-agreements"}}
		}
	case "darwin":
		plan.offer.GuideURL = "https://developer.apple.com/documentation/xcode/installing-the-command-line-tools/"
		plan.offer.Guide = "Run this in Terminal on the Mac, then accept the Command Line Tools prompt."
		plan.offer.Commands = []string{"xcode-select --install"}
		if !root {
			for _, name := range []string{"brew", "/opt/homebrew/bin/brew", "/usr/local/bin/brew"} {
				if bin, err := lookup(name); err == nil {
					plan.offer.Method = "Homebrew"
					plan.steps = [][]string{{bin, "install", "git"}}
					break
				}
			}
		}
	case "linux":
		plan.offer.GuideURL = "https://git-scm.com/install/linux"
		plan.offer.Guide = "Have an administrator install Git on the machine running NusaShell."
		if container {
			plan.offer.Guide = "Run these commands as root in the container where NusaShell is running."
		}
		for _, pm := range gitPackageManagers {
			bin, err := lookup(pm.name)
			if err != nil {
				continue
			}
			plan.offer.Method = pm.name
			if pm.name == "pacman" && !pacmanHasGit(bin) {
				// Refreshing the database alone may leave Arch partially upgraded.
				// A system update is a separate action the owner runs explicitly.
				command := "pacman -Syu git"
				if !root && !container {
					if _, err := lookup("sudo"); err == nil {
						command = "sudo " + command
					}
				}
				plan.offer.Commands = []string{command}
				break
			}
			for _, args := range pm.args {
				plan.steps = append(plan.steps, slices.Concat([]string{bin}, args))
				command := pm.name + " " + strings.Join(args, " ")
				if !container && !root {
					command = "sudo " + command
				}
				plan.offer.Commands = append(plan.offer.Commands, command)
			}
			if !root {
				sudo, err := lookup("sudo")
				if err != nil || !allowSudo(sudo, plan.steps) {
					plan.steps = nil
					if err != nil && !container {
						for i, command := range plan.offer.Commands {
							plan.offer.Commands[i] = strings.TrimPrefix(command, "sudo ")
						}
					}
				} else {
					for i, step := range plan.steps {
						plan.steps[i] = slices.Concat([]string{sudo, "-n", "-k", "--"}, step)
					}
				}
			}
			break
		}
	default:
		plan.offer.Guide = "Install Git on the machine running NusaShell and add it to PATH."
	}
	plan.offer.CanInstall = len(plan.steps) > 0
	return plan
}

var gitPackageManagers = []struct {
	name string
	args [][]string
}{
	{"apt-get", [][]string{{"update"}, {"install", "-y", "git"}}},
	{"dnf", [][]string{{"install", "-y", "git"}}},
	{"yum", [][]string{{"install", "-y", "git"}}},
	{"pacman", [][]string{{"-S", "--needed", "--noconfirm", "git"}}},
	{"apk", [][]string{{"add", "--no-cache", "git"}}},
	{"zypper", [][]string{{"--non-interactive", "install", "git"}}},
}
