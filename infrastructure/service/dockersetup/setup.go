// Package dockersetup installs Docker on the owner's click and mends what
// keeps an installed one from being used. What it cannot do itself it
// writes down for the owner to do.
package dockersetup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// Setup implements dservice.DockerSetup for this computer.
type Setup struct{}

var _ dservice.DockerSetup = Setup{}

// step is one command. Admin ones need administrator rights.
type step struct {
	text  string // for the owner: what it does
	shell string
	admin bool
	// may fails without ending the setup: an unrelated package source that
	// is down, for one.
	may bool
}

// plan is an offer and what carries it out.
type plan struct {
	offer dservice.DockerSetupOffer
	steps []step
	// run replaces steps where a shell is not the way.
	run func(ctx context.Context, h host, in dservice.DockerSetupRun, say func(string), log io.Writer) (restart string, err error)
	// restart is what a plan that changes the user's groups ends with when
	// Docker still refuses.
	restart string
}

// host is what a plan depends on. Tests fill it in by hand.
type host struct {
	goos      string
	arch      string
	release   map[string]string // /etc/os-release
	user      string
	home      string
	uid       int
	container bool // NusaShell itself runs in one
	systemd   bool
	userUnits bool // systemd --user answers
	ostree    bool
	// elevate is how administrator rights are had: "root", "sudo",
	// "window", or "" when the owner has to type.
	elevate string
	// prefix goes before a command the owner types.
	prefix string
	has    func(name string) bool
	exists func(path string) bool
	read   func(path string) string
	env    func(name string) string
	// groups says whether the docker group exists.
	group bool
}

const probeTime = 3 * time.Second

// thisHost looks at this computer. It changes nothing.
func thisHost(ctx context.Context) host {
	ctx, cancel := context.WithTimeout(ctx, probeTime)
	defer cancel()
	h := host{goos: runtime.GOOS, arch: runtime.GOARCH, uid: os.Getuid(), container: system.InContainer(),
		has:    func(name string) bool { _, err := system.LookPath(name); return err == nil },
		exists: func(path string) bool { _, err := os.Stat(path); return err == nil },
		read:   func(path string) string { b, _ := os.ReadFile(path); return string(b) },
		env:    os.Getenv}
	h.home, _ = os.UserHomeDir()
	if me, err := user.Current(); err == nil {
		h.user = me.Username
	}
	if h.goos != "linux" {
		return h
	}
	h.release = osRelease(h.read("/etc/os-release"))
	h.systemd = h.exists("/run/systemd/system")
	h.ostree = h.exists("/run/ostree-booted")
	_, err := user.LookupGroup("docker")
	h.group = err == nil
	h.userUnits = h.systemd && h.uid != 0 && quietly(ctx, "systemctl", "--user", "show-environment") == nil
	switch sudo, sudoErr := system.LookPath("sudo"); {
	case h.uid == 0:
		h.elevate = "root"
	case sudoErr == nil && system.SudoAllows(ctx, sudo, [][]string{{"/bin/sh", "-c", "true"}}):
		h.elevate, h.prefix = "sudo", "sudo "
	case h.has("pkexec") && hasScreen(ctx, h.user):
		h.elevate, h.prefix = "window", "sudo "
	case sudoErr == nil:
		h.prefix = "sudo "
	case h.has("doas"):
		h.prefix = "doas "
	}
	return h
}

func quietly(ctx context.Context, name string, args ...string) error {
	_, err := capture(ctx, name, args...)
	return err
}

func capture(ctx context.Context, name string, args ...string) (string, error) {
	bin, err := system.LookPath(name)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.WaitDelay = time.Second
	quiet(cmd)
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// hasScreen reports whether someone sits at this user's desktop, where the
// system's password window would show.
func hasScreen(ctx context.Context, name string) bool {
	session, err := capture(ctx, "loginctl", "show-user", name, "--property=Display", "--value")
	if err != nil || session == "" {
		return false
	}
	facts, err := capture(ctx, "loginctl", "show-session", session, "--property=Type", "--property=Active", "--property=Remote")
	return err == nil && strings.Contains(facts, "Active=yes") && strings.Contains(facts, "Remote=no") &&
		(strings.Contains(facts, "Type=wayland") || strings.Contains(facts, "Type=x11"))
}

// osRelease reads KEY=value lines with optional quotes.
func osRelease(text string) map[string]string {
	out := map[string]string{}
	for line := range strings.Lines(text) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			out[k] = strings.Trim(v, `"'`)
		}
	}
	return out
}

func (Setup) Offer(ctx context.Context, st dservice.DockerStatus) dservice.DockerSetupOffer {
	return planFor(thisHost(ctx), st).offer
}

func (Setup) Guide(ctx context.Context) dservice.DockerGuide { return guideFor(thisHost(ctx)) }

// planFor picks the step a state asks for.
func planFor(h host, st dservice.DockerStatus) plan {
	if st.Remote {
		return plan{offer: dservice.DockerSetupOffer{Title: "Docker on the other computer does not answer",
			Text: "This Docker runs on " + st.Endpoint.Host + ". Check that computer, or choose another Docker below."}}
	}
	switch st.State {
	case dservice.DockerMissing:
		return installPlan(h)
	case dservice.DockerStopped:
		return startPlan(h, st)
	case dservice.DockerNoAccess:
		return joinPlan(h)
	case dservice.DockerRelogin:
		return reloginPlan(h)
	case dservice.DockerWindowsContainers:
		return linuxPlan(h)
	}
	return plan{offer: dservice.DockerSetupOffer{Title: "Docker answers with an error", Text: st.Message}}
}

// finish fills an offer in from its steps: what the click does, and what the
// owner would type.
func (p plan) finish(h host) plan {
	admin := false
	for _, s := range p.steps {
		if s.text != "" {
			p.offer.Steps = append(p.offer.Steps, s.text)
		}
		line := s.shell
		if s.admin {
			admin = true
			line = h.prefix + line
		}
		p.offer.Commands = append(p.offer.Commands, line)
	}
	p.offer.CanRun = !admin || h.elevate != ""
	if admin && h.elevate == "window" {
		p.offer.Notes = append([]string{"Your system asks for your password in a window of its own. NusaShell does not see it."}, p.offer.Notes...)
	}
	return p
}

// readyWait bounds how long Docker may take to answer after a step. Docker
// Desktop's first start makes a virtual machine.
const readyWait = 10 * time.Minute

func (Setup) Run(ctx context.Context, st dservice.DockerStatus, in dservice.DockerSetupRun, ready func(context.Context) bool, say func(string), log io.Writer) (string, error) {
	h := thisHost(ctx)
	p := planFor(h, st)
	if p.offer.Action != in.Action {
		return "", errors.New("Docker needs another step now; look at the page again")
	}
	if !p.offer.CanRun {
		return "", errors.New("this step cannot be done from here; follow the guide")
	}
	if p.offer.Terms != nil && !in.AcceptTerms {
		return "", errors.New("the terms were not accepted")
	}
	restart := ""
	if p.run != nil {
		var err error
		if restart, err = p.run(ctx, h, in, say, log); err != nil || restart != "" {
			return restart, err
		}
	} else if err := runSteps(ctx, h, p.steps, say, log); err != nil {
		return "", err
	}
	say("Waiting for Docker to answer")
	wait := readyWait
	if h.goos == "linux" {
		wait = 45 * time.Second
	}
	for end := time.Now().Add(wait); ; {
		if ready(ctx) {
			return "", nil
		}
		if time.Now().After(end) {
			break
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	if p.restart != "" {
		return p.restart, nil
	}
	if h.goos != "linux" {
		return "", errors.New("Docker Desktop is installed and does not answer yet. Open it: its window says what it waits for, like its terms or a setting in the BIOS")
	}
	return "", errors.New("the steps went through and Docker still does not answer; its log says why: journalctl -u docker, or journalctl --user -u docker")
}

// runSteps runs them in order. Neighbours that need administrator rights
// run as one script, so a password is asked for once.
func runSteps(ctx context.Context, h host, steps []step, say func(string), log io.Writer) error {
	for i := 0; i < len(steps); {
		j := i + 1
		if steps[i].admin {
			for j < len(steps) && steps[j].admin {
				j++
			}
		}
		if err := runScript(ctx, h, steps[i:j], say, log); err != nil {
			return err
		}
		i = j
	}
	return nil
}

// sayMark starts a line that names the step a script has reached.
const sayMark = "\x1enusashell-step:"

func runScript(ctx context.Context, h host, steps []step, say func(string), log io.Writer) error {
	var script strings.Builder
	script.WriteString("export DEBIAN_FRONTEND=noninteractive\n")
	for _, s := range steps {
		if s.text != "" {
			fmt.Fprintf(&script, "printf '%%s\\n' %s\n", quote(sayMark+s.text))
		}
		fmt.Fprintf(&script, "printf '%%s\\n' %s\n", quote("$ "+s.shell))
		script.WriteString(s.shell)
		if s.may {
			script.WriteString(" || true\n")
		} else {
			script.WriteString(" || exit 1\n")
		}
	}
	argv := []string{"/bin/sh", "-c", script.String()}
	if steps[0].admin {
		switch h.elevate {
		case "sudo":
			argv = append([]string{"sudo", "-n", "-k", "--"}, argv...)
		case "window":
			say("Waiting for your password in the system's window")
			argv = append([]string{"pkexec"}, argv...)
		case "root":
		default:
			return errors.New("administrator rights are needed")
		}
	}
	bin, err := system.LookPath(argv[0])
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, argv[1:]...)
	env := system.LoginEnviron(os.Environ())
	// The rootless setup looks for the user's own service manager.
	if os.Getenv("XDG_RUNTIME_DIR") == "" && h.goos == "linux" {
		env = append(env, fmt.Sprintf("XDG_RUNTIME_DIR=/run/user/%d", h.uid))
	}
	path := system.PathInEnv(env) + string(os.PathListSeparator) + "/usr/local/sbin:/usr/sbin:/sbin"
	cmd.Env = system.MergeEnv(env, map[string]string{"PATH": path})
	out := &stepWriter{say: say, log: log}
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = out, out, 5*time.Second
	err = cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		if steps[0].admin && h.elevate == "window" && (exit.ExitCode() == 126 || exit.ExitCode() == 127) {
			return errors.New("administrator rights were not given. Try again, or run the commands in the guide yourself")
		}
		return fmt.Errorf("%s: %s", out.at, out.last)
	}
	return err
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

var (
	colors  = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	failure = regexp.MustCompile(`(?i)^(E|error|fatal|\[error\]|failed|curl)[: ]`)
)

// stepWriter tells steps from output, and keeps the last line that reads
// like a failure, or the last one there is: it is the reason when a step
// does not go through.
type stepWriter struct {
	say  func(string)
	log  io.Writer
	rest string
	at   string
	last string
	// found: last reads like a failure.
	found bool
}

func (w *stepWriter) Write(p []byte) (int, error) {
	w.rest += string(p)
	for {
		line, rest, ok := strings.Cut(w.rest, "\n")
		if !ok {
			return len(p), nil
		}
		w.rest = rest
		if text, step := strings.CutPrefix(line, sayMark); step {
			w.at, w.last, w.found = text, "", false
			w.say(text)
			continue
		}
		line = colors.ReplaceAllString(line, "")
		s := strings.TrimSpace(line)
		switch marked := failure.MatchString(s); {
		case s == "" || strings.HasPrefix(s, "$ ") || (w.found && !marked):
		default:
			w.last, w.found = s, marked
		}
		_, _ = io.WriteString(w.log, line+"\n")
	}
}

func startPlan(h host, st dservice.DockerStatus) plan {
	p := plan{offer: dservice.DockerSetupOffer{Action: dservice.DockerActionStart, Title: "Docker is not running",
		Text: "It is installed on this computer and has to be started."}}
	switch h.goos {
	case "windows", "darwin":
		p.offer.Steps = []string{"Start Docker Desktop"}
		p.offer.CanRun = desktopApp(h) != ""
		p.run = func(ctx context.Context, h host, _ dservice.DockerSetupRun, say func(string), log io.Writer) (string, error) {
			say("Starting Docker Desktop")
			return "", openDesktop(ctx, h)
		}
		if !p.offer.CanRun {
			p.offer.Text = "Docker is installed on this computer and does not answer. Start the program that runs it, like Docker Desktop, OrbStack, or Colima."
		}
		return p
	}
	rootless := strings.HasPrefix(st.Endpoint.Host, "unix:///run/user/") || h.exists(filepath.Join(h.home, ".config/systemd/user/docker.service"))
	switch {
	case strings.Contains(st.Endpoint.Host, "/.docker/desktop/"):
		p.steps = []step{{text: "Start Docker Desktop", shell: "systemctl --user start docker-desktop"}}
	case rootless && h.userUnits:
		p.steps = []step{{text: "Start Docker for your user", shell: "systemctl --user enable --now docker"}}
	case h.systemd:
		p.steps = []step{{text: "Start Docker, now and with the computer", shell: "systemctl enable --now docker", admin: true}}
	case h.has("rc-service"):
		p.steps = []step{{text: "Start Docker with the computer", shell: "rc-update add docker default", admin: true, may: true},
			{text: "Start Docker now", shell: "rc-service docker start", admin: true}}
	case h.has("service"):
		p.steps = []step{{text: "Start Docker", shell: "service docker start", admin: true}}
	default:
		p.offer.Action = dservice.DockerActionNone
		p.offer.Text += " This computer has no service manager NusaShell knows, so start dockerd the way you start other services."
		return p
	}
	return p.finish(h)
}

const groupWarning = "Members of the docker group can become root on this computer without a password, and so can every program you run, models in ordinary threads included."

func joinPlan(h host) plan {
	p := plan{restart: dservice.DockerRestartSession, offer: dservice.DockerSetupOffer{Action: dservice.DockerActionJoin,
		Title: "This user may not use Docker yet",
		Text:  "Docker runs, and lets in root and members of the docker group only.",
		Notes: []string{groupWarning + " Rootless Docker does not have this risk; the guide shows how to set it up beside this one."}}}
	if h.goos != "linux" || h.uid == 0 {
		p.offer.Action = dservice.DockerActionNone
		p.offer.Text = "Docker runs and refuses this user."
		return p
	}
	if h.userUnits && lingers(h) {
		p.restart = dservice.DockerRestartComputer
	}
	p.steps = joinSteps(h)
	return p.finish(h)
}

// joinSteps let the user into the docker group. A running program keeps the
// groups it started with, so the socket itself is opened to the user until
// it is made again.
func joinSteps(h host) []step {
	var s []step
	if !h.group {
		s = append(s, step{shell: "groupadd -f docker", admin: true})
	}
	join := "usermod -aG docker " + h.user
	if h.has("apk") {
		join = "addgroup " + h.user + " docker"
		s = nil // the package makes the group
	}
	return append(s, step{text: "Add " + h.user + " to the docker group", shell: join, admin: true},
		step{shell: "setfacl -m u:" + h.user + ":rw /var/run/docker.sock", admin: true, may: true})
}

func lingers(h host) bool { return h.exists("/var/lib/systemd/linger/" + h.user) }

func reloginPlan(h host) plan {
	p := plan{offer: dservice.DockerSetupOffer{Title: "Docker access is waiting for a new sign-in",
		Text: "Your user is in the docker group, and NusaShell started before that. Sign out of this computer and back in."}}
	if lingers(h) {
		// Signing out does not end a user's services that outlive it.
		p.offer.Text = "Your user is in the docker group, and NusaShell started before that. Its service keeps running when you sign out, so restart this computer."
	}
	return p
}

func linuxPlan(h host) plan {
	p := plan{offer: dservice.DockerSetupOffer{Action: dservice.DockerActionLinux, Title: "Docker runs Windows containers",
		Text: "NusaShell works with Linux containers. In Docker Desktop's menu in the taskbar, choose Switch to Linux containers."}}
	cli := filepath.Join(h.env("ProgramFiles"), `Docker\Docker\DockerCli.exe`)
	if h.goos != "windows" || !h.exists(cli) {
		p.offer.Action = dservice.DockerActionNone
		return p
	}
	p.offer.CanRun = true
	p.offer.Steps = []string{"Switch Docker Desktop to Linux containers"}
	p.offer.Notes = []string{"Windows containers that run now keep running and are not shown while Docker is switched."}
	p.run = func(ctx context.Context, _ host, _ dservice.DockerSetupRun, say func(string), _ io.Writer) (string, error) {
		say("Switching to Linux containers")
		cmd := exec.CommandContext(ctx, cli, "-SwitchLinuxEngine")
		quiet(cmd)
		return "", cmd.Run()
	}
	return p
}
