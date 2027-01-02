package dockersetup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

var desktopTerms = dservice.DockerTerms{
	Text: "Docker Desktop is free for personal use, education, non-commercial open source, and small businesses: fewer than 250 employees and less than $10 million in yearly revenue. Larger companies and governments need a paid subscription.",
	URL:  "https://docs.docker.com/subscription/desktop-license/",
}

func installPlan(h host) plan {
	if h.container {
		return plan{offer: dservice.DockerSetupOffer{Title: "NusaShell runs in a container",
			Text: "Docker belongs on the computer outside. Run NusaShell there, or point DOCKER_HOST at a Docker it can reach."}}
	}
	switch h.goos {
	case "linux":
		return installLinux(h)
	case "windows":
		return installWindows(h)
	case "darwin":
		return installMac(h)
	}
	return plan{offer: dservice.DockerSetupOffer{Title: "Docker is not installed",
		Text: "NusaShell does not know how to install it on this system. The guide has the official page."}}
}

func installWindows(h host) plan {
	terms := desktopTerms
	p := plan{offer: dservice.DockerSetupOffer{Action: dservice.DockerActionInstall, Title: "Docker is not installed",
		Text:  "NusaShell can install Docker Desktop for your user.",
		Steps: []string{"Turn on WSL 2 if it is off: Windows asks for an administrator's yes", "Install Docker Desktop for your user", "Start it and wait until it answers"},
		Notes: []string{"If WSL 2 has to be turned on, Windows needs a restart. Setup goes on by itself after you sign in again.",
			"The download is more than half a gigabyte."},
		Terms: &terms, CanRun: h.has("winget")}}
	if !p.offer.CanRun {
		p.offer.Text = "NusaShell installs Docker Desktop through WinGet, which this Windows does not have. The guide shows how to install it yourself."
	}
	p.run = runWindows
	return p
}

// runWindows turns WSL 2 on when it is off, then installs Docker Desktop.
func runWindows(ctx context.Context, h host, _ dservice.DockerSetupRun, say func(string), log io.Writer) (string, error) {
	say("Checking WSL 2")
	if !wslReady(ctx) {
		say("Turning on WSL 2: Windows asks for an administrator's yes")
		// The command runs elevated in a window of its own; only its exit
		// code comes back.
		script := `$p = Start-Process -FilePath wsl.exe -ArgumentList '--install','--no-distribution' -Verb RunAs -Wait -PassThru -WindowStyle Hidden; exit $p.ExitCode`
		if err := run(ctx, log, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script); err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", fmt.Errorf("WSL 2 could not be turned on. Open Terminal as administrator and run: wsl --install --no-distribution (%w)", err)
		}
		if !wslReady(ctx) {
			return dservice.DockerRestartComputer, nil
		}
	}
	if desktopApp(h) == "" {
		say("Installing Docker Desktop")
		// The owner accepted the terms in the dialog this came from.
		if err := run(ctx, log, "winget", "install", "--id", "Docker.DockerDesktop", "--exact", "--source", "winget",
			"--accept-package-agreements", "--accept-source-agreements", "--disable-interactivity",
			"--override", "install --user --quiet --accept-license --backend=wsl-2"); err != nil {
			return "", fmt.Errorf("Docker Desktop could not be installed: %w", err)
		}
	}
	say("Starting Docker Desktop. The first start takes a few minutes")
	return "", openDesktop(ctx, h)
}

// wslReady reports a WSL that can run Docker's virtual machine: the version
// command exists only in the one Microsoft updates.
func wslReady(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return quietly(ctx, "wsl.exe", "--version") == nil && quietly(ctx, "wsl.exe", "--status") == nil
}

func run(ctx context.Context, log io.Writer, name string, args ...string) error {
	bin, err := system.LookPath(name)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	out := &stepWriter{say: func(string) {}, log: log}
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = out, out, 5*time.Second
	cmd.Env = system.LoginEnviron(os.Environ())
	quiet(cmd)
	err = cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil && out.last != "" {
		return fmt.Errorf("%s (%w)", out.last, err)
	}
	return err
}

func installMac(h host) plan {
	p := plan{offer: dservice.DockerSetupOffer{Action: dservice.DockerActionInstall, Title: "Docker is not installed",
		Text:  "NusaShell can install Docker Desktop on this Mac.",
		Steps: []string{"Download Docker Desktop from Docker", "Check Docker's signature on it", "Copy it to Applications", "Open it and wait until it answers"},
		Notes: []string{"Docker Desktop shows its terms in its own window when it opens. It starts once you accept them there.",
			desktopTerms.Text, "The download is more than half a gigabyte."}, CanRun: true}}
	p.run = runMac
	return p
}

// dockerTeam is the Apple developer team Docker signs its programs with.
const dockerTeam = "9BNSXJN65R"

func runMac(ctx context.Context, h host, _ dservice.DockerSetupRun, say func(string), log io.Writer) (string, error) {
	if desktopApp(h) == "" {
		dir, err := os.MkdirTemp("", "nusashell-docker-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(dir)
		dmg, mount := filepath.Join(dir, "Docker.dmg"), filepath.Join(dir, "disk")
		say("Downloading Docker Desktop")
		if err := run(ctx, log, "curl", "-fL", "--no-progress-meter", "--retry", "3", "-o", dmg,
			"https://desktop.docker.com/mac/main/"+h.arch+"/Docker.dmg"); err != nil {
			return "", fmt.Errorf("the download failed: %w", err)
		}
		if err := run(ctx, log, "hdiutil", "attach", "-nobrowse", "-readonly", "-mountpoint", mount, dmg); err != nil {
			return "", fmt.Errorf("the download could not be opened: %w", err)
		}
		defer func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			_ = run(ctx, log, "hdiutil", "detach", "-force", mount)
		}()
		app := filepath.Join(mount, "Docker.app")
		say("Checking Docker's signature")
		if err := run(ctx, log, "codesign", "--verify", "--strict",
			`-R=anchor apple generic and certificate leaf[subject.OU] = "`+dockerTeam+`"`, app); err != nil {
			return "", fmt.Errorf("the download is not signed by Docker, so it was not installed: %w", err)
		}
		say("Copying it to Applications")
		if err := run(ctx, log, "ditto", app, "/Applications/Docker.app"); err != nil {
			// An account that is not an administrator has a folder of its own.
			own := filepath.Join(h.home, "Applications", "Docker.app")
			if err := errors.Join(os.MkdirAll(filepath.Dir(own), 0o755), run(ctx, log, "ditto", app, own)); err != nil {
				return "", fmt.Errorf("Docker Desktop could not be copied to Applications: %w", err)
			}
		}
	}
	say("Opening Docker Desktop. Accept its terms in its window")
	return "", openDesktop(ctx, h)
}

// desktopApp finds Docker Desktop, "" when it is not installed.
func desktopApp(h host) string {
	var places []string
	switch h.goos {
	case "windows":
		places = []string{filepath.Join(h.env("LOCALAPPDATA"), `Programs\DockerDesktop\Docker Desktop.exe`),
			filepath.Join(h.env("ProgramFiles"), `Docker\Docker\Docker Desktop.exe`)}
	case "darwin":
		places = []string{"/Applications/Docker.app", filepath.Join(h.home, "Applications/Docker.app")}
	}
	for _, place := range places {
		if h.exists(place) {
			return place
		}
	}
	return ""
}

func openDesktop(ctx context.Context, h host) error {
	app := desktopApp(h)
	if app == "" {
		return errors.New("Docker Desktop is not where its installer puts it")
	}
	if h.goos == "darwin" {
		return quietly(ctx, "open", app)
	}
	// It stays when NusaShell ends.
	cmd := exec.Command(app)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
