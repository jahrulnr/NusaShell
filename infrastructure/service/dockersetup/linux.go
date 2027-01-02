package dockersetup

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Releases Docker's own repository has packages for. Another release gets
// its distribution's package, which every one of them has.
var (
	ubuntuReleases = []string{"jammy", "noble", "resolute", "stonking"}
	debianReleases = []string{"bookworm", "trixie"}
)

const dockerRepo = "https://download.docker.com/linux/"

// distro is what the setup needs to know about a Linux.
type distro struct {
	name   string // as it calls itself
	family string // apt, dnf, zypper, pacman, apk, or ""
	// repo is the part of Docker's own repository for it, "" when there is
	// none; codename is its release there.
	repo     string
	codename string
	page     string // Docker's page for it
}

func distroOf(h host) distro {
	r := h.release
	d := distro{name: r["PRETTY_NAME"]}
	if d.name == "" {
		d.name = "Linux"
	}
	id := r["ID"]
	like := append([]string{id}, strings.Fields(r["ID_LIKE"])...)
	is := func(name string) bool { return slices.Contains(like, name) }
	switch {
	case h.has("apt-get") && (is("ubuntu") || r["UBUNTU_CODENAME"] != ""):
		d.family, d.page = "apt", "ubuntu"
		if d.codename = first(r["UBUNTU_CODENAME"], r["VERSION_CODENAME"]); slices.Contains(ubuntuReleases, d.codename) {
			d.repo = "ubuntu"
		}
	case h.has("apt-get"):
		d.family, d.page = "apt", "debian"
		if d.codename = first(r["DEBIAN_CODENAME"], r["VERSION_CODENAME"]); slices.Contains(debianReleases, d.codename) {
			d.repo = "debian"
		}
	case id == "amzn":
		d.family = "dnf" // Amazon packages Docker itself
	case (h.has("dnf") || h.has("yum")) && id == "fedora":
		d.family, d.repo, d.page = "dnf", "fedora", "fedora"
	case (h.has("dnf") || h.has("yum")) && (is("rhel") || is("centos") || is("fedora")):
		d.family, d.repo, d.page = "dnf", "centos", "centos"
		if id == "rhel" {
			d.repo, d.page = "rhel", "rhel"
		}
	case h.has("zypper"):
		d.family = "zypper"
	case h.has("pacman"):
		d.family = "pacman"
	case h.has("apk"):
		d.family = "apk"
	}
	return d
}

func first(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

// packages are Docker's own, in the order its guide lists them.
const packages = "docker-ce docker-ce-cli containerd.io docker-buildx-plugin"

// installLinux sets Docker up for the user alone where that is possible, and
// for the computer where it is not.
func installLinux(h host) plan {
	d := distroOf(h)
	p := plan{offer: dservice.DockerSetupOffer{Action: dservice.DockerActionInstall, Title: "Docker is not installed",
		Text: "NusaShell can install it on " + d.name + "."}}
	// Rootless needs the user's own service manager, and a user who is not
	// root to begin with.
	rootless := h.userUnits && (d.repo != "" || d.family == "zypper")
	switch d.family {
	case "apt":
		p.steps = aptSteps(h, d, rootless)
	case "dnf":
		p.steps = dnfSteps(h, d, rootless)
	case "zypper":
		pkgs := "docker docker-buildx"
		if rootless {
			pkgs += " docker-rootless-extras"
		}
		p.steps = []step{{text: "Install Docker from " + d.name, shell: "zypper --non-interactive install " + pkgs, admin: true}}
	case "pacman":
		p.steps = []step{{text: "Install Docker from " + d.name, shell: "pacman -S --needed --noconfirm docker docker-buildx", admin: true}}
	case "apk":
		p.steps = []step{{text: "Install Docker from " + d.name, shell: "apk add docker docker-cli-buildx", admin: true}}
	}
	switch {
	case d.family == "" || h.ostree:
		p.steps, p.offer.Action = nil, dservice.DockerActionNone
		p.offer.Text = "NusaShell does not know how to install it on " + d.name + ". The guide has the official pages."
		return p
	case rootless:
		p.steps = append(p.steps, rootlessSteps(h)...)
		p.offer.Text += " It is set up rootless: Docker runs as your user and has no more rights than you."
		p.offer.Notes = append(p.offer.Notes, "Docker keeps running for your user after you sign out.")
	default:
		p.steps = append(p.steps, serviceSteps(h)...)
		if h.uid != 0 {
			p.steps = append(p.steps, joinSteps(h)...)
			p.restart = dservice.DockerRestartSession
			p.offer.Text += " It runs for the whole computer, and your user joins the docker group."
			p.offer.Notes = append(p.offer.Notes, groupWarning,
				"You may have to sign out and back in afterwards. NusaShell says so if it is needed.")
		}
	}
	return p.finish(h)
}

const (
	aptList = "/etc/apt/sources.list.d/docker.list"
	aptKey  = "/etc/apt/keyrings/docker.asc"
)

func aptSteps(h host, d distro, rootless bool) []step {
	s := []step{{text: "Read the package lists", shell: "apt-get update", admin: true, may: true}}
	if d.repo == "" {
		return append(s, step{text: "Install Docker from " + d.name, shell: "apt-get install -y --no-remove docker.io", admin: true})
	}
	// A source of ours whose key is missing is half an installation.
	half := strings.Contains(h.read(aptList), aptKey) && !h.exists(aptKey)
	if half || !knowsRepo(h, aptList, "/etc/apt/sources.list.d/docker.sources", "/etc/apt/sources.list") {
		list := fmt.Sprintf(`deb [arch=$(dpkg --print-architecture) signed-by=%s] %s%s %s stable`, aptKey, dockerRepo, d.repo, d.codename)
		s = append(s,
			step{shell: "apt-get install -y ca-certificates curl", admin: true},
			step{text: "Add Docker's own package source", shell: "install -m 0755 -d /etc/apt/keyrings", admin: true},
			step{shell: "curl -fsSL " + dockerRepo + d.repo + "/gpg -o " + aptKey, admin: true},
			step{shell: "chmod a+r " + aptKey, admin: true},
			step{shell: `sh -c 'echo "` + list + `" > ` + aptList + `'`, admin: true},
			step{shell: "apt-get update", admin: true, may: true})
	}
	// --no-remove: a container program that is there already is not ours to
	// take away.
	pkgs := packages
	if rootless {
		pkgs += " docker-ce-rootless-extras uidmap slirp4netns dbus-user-session"
	}
	return append(s, step{text: "Install Docker", shell: "apt-get install -y --no-remove " + pkgs, admin: true})
}

func dnfSteps(h host, d distro, rootless bool) []step {
	dnf := "dnf"
	if !h.has("dnf") {
		dnf = "yum"
	}
	if d.repo == "" {
		return []step{{text: "Install Docker from " + d.name, shell: dnf + " install -y docker", admin: true}}
	}
	var s []step
	if !knowsRepo(h, "/etc/yum.repos.d/docker-ce.repo") {
		s = append(s, step{text: "Add Docker's own package source",
			shell: "curl -fsSL " + dockerRepo + d.repo + "/docker-ce.repo -o /etc/yum.repos.d/docker-ce.repo", admin: true})
	}
	pkgs := packages
	if rootless {
		pkgs += " docker-ce-rootless-extras shadow-utils slirp4netns fuse-overlayfs iptables"
	}
	return append(s, step{text: "Install Docker", shell: dnf + " install -y " + pkgs, admin: true})
}

func knowsRepo(h host, files ...string) bool {
	return slices.ContainsFunc(files, func(f string) bool { return strings.Contains(h.read(f), "download.docker.com") })
}

// serviceSteps start the computer's Docker, now and on every start.
func serviceSteps(h host) []step {
	switch {
	case h.systemd:
		return []step{{text: "Start Docker, now and with the computer", shell: "systemctl enable --now docker", admin: true}}
	case h.has("rc-service"):
		return []step{{shell: "rc-update add docker default", admin: true},
			{text: "Start Docker, now and with the computer", shell: "rc-service docker start", admin: true}}
	case h.has("service"):
		return []step{{text: "Start Docker", shell: "service docker start", admin: true}}
	}
	return nil
}

// rootlessSteps turn the packages into a Docker of the user's own. The
// computer's service came with the packages a moment ago and is not needed.
func rootlessSteps(h host) []step {
	s := []step{{text: "Set Docker up for your user", shell: "systemctl disable --now docker.service docker.socket", admin: true, may: true}}
	if !hasRange(h.read("/etc/subuid"), h.user) || !hasRange(h.read("/etc/subgid"), h.user) {
		from := freeRange(h.read("/etc/subuid") + "\n" + h.read("/etc/subgid"))
		s = append(s, step{shell: fmt.Sprintf("usermod --add-subuids %[1]d-%[2]d --add-subgids %[1]d-%[2]d %[3]s", from, from+idRange-1, h.user), admin: true})
	}
	// Without this a processor limit has no effect. It counts from the next
	// sign-in on, and the page says so until then.
	controllers := h.read(fmt.Sprintf("/sys/fs/cgroup/user.slice/user-%[1]d.slice/user@%[1]d.service/cgroup.controllers", h.uid))
	const delegate = "/etc/systemd/system/user@.service.d/delegate.conf"
	if controllers != "" && !slices.Contains(strings.Fields(controllers), "cpu") && !h.exists(delegate) {
		s = append(s,
			step{shell: "mkdir -p /etc/systemd/system/user@.service.d", admin: true},
			step{shell: `sh -c 'printf "[Service]\nDelegate=cpu cpuset io memory pids\n" > ` + delegate + `'`, admin: true},
			step{shell: "systemctl daemon-reload", admin: true})
	}
	// Only root can load this one, and the user's Docker needs it from the
	// first start after a restart on.
	const modules = "/etc/modules-load.d/docker-rootless.conf"
	if !h.exists(modules) {
		s = append(s, step{shell: "sh -c 'echo nf_tables > " + modules + "'", admin: true}, step{shell: "modprobe nf_tables", admin: true, may: true})
	}
	return append(s,
		step{shell: "loginctl enable-linger " + h.user, admin: true},
		step{text: "Start Docker", shell: "dockerd-rootless-setuptool.sh install --force"})
}

const idRange = 65536

func hasRange(file, name string) bool {
	for line := range strings.Lines(file) {
		f := strings.Split(strings.TrimSpace(line), ":")
		if len(f) == 3 && f[0] == name {
			if n, err := strconv.Atoi(f[2]); err == nil && n >= idRange {
				return true
			}
		}
	}
	return false
}

// freeRange answers where the next unused block of ids starts.
func freeRange(files string) int {
	next := 100000
	for line := range strings.Lines(files) {
		f := strings.Split(strings.TrimSpace(line), ":")
		if len(f) != 3 {
			continue
		}
		start, err1 := strconv.Atoi(f[1])
		n, err2 := strconv.Atoi(f[2])
		if err1 == nil && err2 == nil {
			next = max(next, start+n)
		}
	}
	return next
}
