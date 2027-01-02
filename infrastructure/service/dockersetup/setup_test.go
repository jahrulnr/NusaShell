package dockersetup

import (
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/docker"
)

// linux is a computer with a distribution's release file and programs.
func linux(release string, programs ...string) host {
	return host{goos: "linux", arch: "amd64", release: osRelease(release), user: "ana", home: "/home/ana", uid: 1000,
		systemd: true, userUnits: true, elevate: "window", prefix: "sudo ",
		has:    func(name string) bool { return slices.Contains(programs, name) },
		exists: func(string) bool { return false },
		read:   func(string) string { return "" },
		env:    func(string) string { return "" }}
}

const (
	noble  = "ID=ubuntu\nPRETTY_NAME=\"Ubuntu 24.04 LTS\"\nVERSION_CODENAME=noble\nUBUNTU_CODENAME=noble\n"
	mint   = "ID=linuxmint\nID_LIKE=\"ubuntu debian\"\nPRETTY_NAME=\"Linux Mint 22\"\nVERSION_CODENAME=wilma\nUBUNTU_CODENAME=noble\n"
	trixie = "ID=debian\nPRETTY_NAME=\"Debian 13\"\nVERSION_CODENAME=trixie\n"
	kali   = "ID=kali\nID_LIKE=debian\nPRETTY_NAME=Kali\nVERSION_CODENAME=kali-rolling\n"
	fedora = "ID=fedora\nPRETTY_NAME=\"Fedora 45\"\n"
	alma   = "ID=\"almalinux\"\nID_LIKE=\"rhel centos fedora\"\nPRETTY_NAME=\"AlmaLinux 10\"\n"
	rhel   = "ID=rhel\nID_LIKE=fedora\nPRETTY_NAME=\"RHEL 10\"\n"
	suse   = "ID=\"opensuse-tumbleweed\"\nID_LIKE=\"opensuse suse\"\nPRETTY_NAME=Tumbleweed\n"
	arch   = "ID=arch\nPRETTY_NAME=\"Arch Linux\"\n"
	alpine = "ID=alpine\nPRETTY_NAME=\"Alpine 3.23\"\n"
)

func TestInstallByDistribution(t *testing.T) {
	old := linux(noble, "apt-get")
	old.userUnits = false
	rc := linux(alpine, "apk", "rc-service")
	rc.systemd, rc.userUnits = false, false
	atomic := linux(fedora, "dnf")
	atomic.ostree = true
	for name, tc := range map[string]struct {
		h        host
		rootless bool
		want     []string // in the commands
	}{
		"ubuntu":              {linux(noble, "apt-get"), true, []string{"linux/ubuntu noble stable", "docker-ce-rootless-extras uidmap"}},
		"a relative of it":    {linux(mint, "apt-get"), true, []string{"linux/ubuntu noble stable"}},
		"debian":              {linux(trixie, "apt-get"), true, []string{"linux/debian trixie stable"}},
		"an unknown release":  {linux(kali, "apt-get"), false, []string{"install -y --no-remove docker.io", "usermod -aG docker ana"}},
		"fedora":              {linux(fedora, "dnf"), true, []string{"linux/fedora/docker-ce.repo"}},
		"a relative of rhel":  {linux(alma, "dnf"), true, []string{"linux/centos/docker-ce.repo"}},
		"rhel":                {linux(rhel, "dnf"), true, []string{"linux/rhel/docker-ce.repo"}},
		"opensuse":            {linux(suse, "zypper"), true, []string{"docker-rootless-extras"}},
		"arch":                {linux(arch, "pacman"), false, []string{"pacman -S --needed --noconfirm docker docker-buildx", "usermod -aG docker ana"}},
		"alpine":              {rc, false, []string{"apk add docker docker-cli-buildx", "rc-update add docker default", "addgroup ana docker"}},
		"no user units":       {old, false, []string{"systemctl enable --now docker", "usermod -aG docker ana"}},
		"an image-based root": {atomic, false, nil},
	} {
		t.Run(name, func(t *testing.T) {
			p := installPlan(tc.h)
			all := strings.Join(p.offer.Commands, "\n")
			for _, want := range tc.want {
				if !strings.Contains(all, want) {
					t.Errorf("no %q in:\n%s", want, all)
				}
			}
			if got := strings.Contains(all, "\ndockerd-rootless-setuptool.sh install"); got != tc.rootless {
				t.Errorf("rootless = %v:\n%s", got, all)
			}
			if p.offer.CanRun != (tc.want != nil) {
				t.Errorf("CanRun = %v", p.offer.CanRun)
			}
			for _, bad := range []string{"apt-get remove", "--allowerasing", "--replacefiles", "-Syu"} {
				if strings.Contains(all, bad) {
					t.Errorf("%q could take a program away", bad)
				}
			}
			group := strings.Contains(strings.Join(p.offer.Notes, " "), "become root")
			if group != (!tc.rootless && tc.want != nil) {
				t.Errorf("the group's risk: said = %v", group)
			}
			if g := guideFor(tc.h); len(g.Sections) == 0 || g.Sections[0].LinkURL == "" {
				t.Errorf("guide = %+v", g)
			}
		})
	}
}

// Without a way to ask for administrator rights the commands are shown, and
// nothing runs.
func TestInstallWithoutRights(t *testing.T) {
	h := linux(noble, "apt-get")
	h.elevate = ""
	if p := installPlan(h); p.offer.CanRun || len(p.offer.Commands) == 0 || !strings.HasPrefix(p.offer.Commands[0], "sudo ") {
		t.Fatalf("offer = %+v", p.offer)
	}
	h.container = true
	if p := installPlan(h); p.offer.CanRun || p.offer.Action != "" {
		t.Fatalf("offer = %+v", p.offer)
	}
}

func TestExistingPackageSourceIsKept(t *testing.T) {
	h := linux(noble, "apt-get")
	h.read = func(path string) string {
		if path == "/etc/apt/sources.list.d/docker.sources" {
			return "URIs: https://download.docker.com/linux/ubuntu"
		}
		return ""
	}
	if all := strings.Join(installPlan(h).offer.Commands, "\n"); strings.Contains(all, "keyrings") {
		t.Fatalf("a second source was added:\n%s", all)
	}
}

func TestSubordinateIDs(t *testing.T) {
	file := "root:100000:65536\nbob:165536:65536\nana:1:10\n"
	if hasRange(file, "ana") || !hasRange(file, "bob") || freeRange(file) != 231072 || freeRange("") != 100000 {
		t.Fatalf("free = %d", freeRange(file))
	}
}

func TestStateAsksForItsStep(t *testing.T) {
	h := linux(noble, "apt-get")
	joined := h
	joined.exists = func(path string) bool { return path == "/var/lib/systemd/linger/ana" }
	for name, tc := range map[string]struct {
		h      host
		st     dservice.DockerStatus
		action string
		text   string
	}{
		"regular is off":  {h, dservice.DockerStatus{State: dservice.DockerStopped}, dservice.DockerActionStart, "systemctl enable --now docker"},
		"rootless is off": {h, dservice.DockerStatus{State: dservice.DockerStopped, Endpoint: dservice.DockerEndpoint{Host: "unix:///run/user/1000/docker.sock"}}, dservice.DockerActionStart, "systemctl --user"},
		"no access":       {h, dservice.DockerStatus{State: dservice.DockerNoAccess}, dservice.DockerActionJoin, "become root"},
		"sign out":        {h, dservice.DockerStatus{State: dservice.DockerRelogin}, "", "Sign out of this computer"},
		"restart":         {joined, dservice.DockerStatus{State: dservice.DockerRelogin}, "", "restart this computer"},
		"elsewhere":       {h, dservice.DockerStatus{State: dservice.DockerStopped, Remote: true}, "", "other computer"},
	} {
		t.Run(name, func(t *testing.T) {
			o := planFor(tc.h, tc.st).offer
			all := strings.Join(slices.Concat([]string{o.Title, o.Text}, o.Commands, o.Notes), "\n")
			if o.Action != tc.action || !strings.Contains(all, tc.text) {
				t.Fatalf("offer = %+v", o)
			}
		})
	}
}

// Docker Desktop's terms are the owner's to accept: without that nothing
// runs.
func TestTermsComeFirst(t *testing.T) {
	h := host{goos: "windows", has: func(string) bool { return true }, exists: func(string) bool { return false }, env: func(string) string { return "" }}
	if p := installPlan(h); p.offer.Terms == nil || p.offer.Terms.URL == "" || !p.offer.CanRun {
		t.Fatalf("offer = %+v", p.offer)
	}
}

// What the page says on the computer this runs on, whichever it is: a state,
// and a way on from it.
func TestThisComputer(t *testing.T) {
	st := docker.New().Status(t.Context(), "")
	offer, guide := Setup{}.Offer(t.Context(), st), Setup{}.Guide(t.Context())
	t.Logf("state %s (%s) %s %s\noffer %+v\nguide for %s", st.State, st.Message, st.Product, st.Version, offer, guide.System)
	if guide.System == "" || len(guide.Sections) == 0 {
		t.Errorf("guide = %+v", guide)
	}
	if st.State != dservice.DockerReady && (offer.Title == "" || offer.Text == "" || (!offer.CanRun && len(offer.Commands) == 0 && len(guide.Sections) == 0)) {
		t.Errorf("offer = %+v", offer)
	}
}

// This changes the computer it runs on, so it runs on one that is thrown
// away: NUSASHELL_DOCKER_SETUP_TEST=install.
func TestLiveInstall(t *testing.T) {
	action := os.Getenv("NUSASHELL_DOCKER_SETUP_TEST")
	if action == "" {
		t.Skip("installs Docker on this computer")
	}
	e := docker.New()
	st := e.Status(t.Context(), "")
	offer := Setup{}.Offer(t.Context(), st)
	t.Logf("state %s (%s)\n%s", st.State, st.Message, strings.Join(offer.Commands, "\n"))
	if offer.Action != action || !offer.CanRun {
		t.Fatalf("offer = %+v", offer)
	}
	restart, err := Setup{}.Run(t.Context(), st, dservice.DockerSetupRun{Action: action, AcceptTerms: true},
		func(ctx context.Context) bool { return e.Status(ctx, "").State == dservice.DockerReady },
		func(s string) { t.Log("==", s) }, io.MultiWriter(os.Stdout))
	after := e.Status(t.Context(), "")
	t.Logf("restart = %q, state = %+v", restart, after)
	if err != nil || (restart == "" && after.State != dservice.DockerReady) {
		t.Fatal(err)
	}
}
