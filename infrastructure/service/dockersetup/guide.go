package dockersetup

import (
	"fmt"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

const (
	docsInstall     = "https://docs.docker.com/engine/install/"
	docsPostInstall = "https://docs.docker.com/engine/install/linux-postinstall/"
	docsRootless    = "https://docs.docker.com/engine/security/rootless/"
	docsWindows     = "https://docs.docker.com/desktop/setup/install/windows-install/"
	docsMac         = "https://docs.docker.com/desktop/setup/install/mac-install/"
)

type section = dservice.DockerGuideSection

// guideFor writes the way down for this computer.
func guideFor(h host) dservice.DockerGuide {
	switch h.goos {
	case "windows":
		return dservice.DockerGuide{System: "Windows", Sections: []section{
			{Title: "1. Check what Windows needs", Text: "Windows 10 22H2 or Windows 11 23H2 or newer, 8 GB of memory, and virtualization turned on in the BIOS."},
			{Title: "2. Turn on WSL 2", Text: "In Terminal opened as administrator. Restart Windows if it asks.", Commands: []string{"wsl --install --no-distribution"}},
			{Title: "3. Install Docker Desktop", Text: "Run the installer and keep \"per user\", which needs no administrator. " + desktopTerms.Text, LinkText: "Download Docker Desktop for Windows", LinkURL: docsWindows},
			{Title: "4. Start it", Text: "Open Docker Desktop, accept its terms, and wait until it says that the engine runs. This page sees it by itself."}}}
	case "darwin":
		return dservice.DockerGuide{System: "macOS", Sections: []section{
			{Title: "1. Check what the Mac needs", Text: "The newest macOS or one of the two before it, and 4 GB of memory."},
			{Title: "2. Install Docker Desktop", Text: "Choose Apple silicon or Intel, open the download, and drag Docker to Applications. " + desktopTerms.Text, LinkText: "Download Docker Desktop for Mac", LinkURL: docsMac},
			{Title: "3. Open it", Text: "Accept its terms and wait until it says that the engine runs. This page sees it by itself."}}}
	case "linux":
		return linuxGuide(h)
	}
	return dservice.DockerGuide{System: h.goos, Sections: []section{{Title: "Install Docker", Text: "See whether Docker supports this system.", LinkText: "Docker's installation pages", LinkURL: docsInstall}}}
}

func linuxGuide(h host) dservice.DockerGuide {
	d := distroOf(h)
	prefix := h.prefix
	if prefix == "" && h.uid != 0 {
		prefix = "sudo "
	}
	page, pageText := docsInstall, "Docker's installation pages"
	if d.page != "" {
		page, pageText = docsInstall+d.page+"/", "Docker's own page for this system"
	}
	typed := func(steps []step) []string {
		var out []string
		for _, s := range steps {
			if s.admin {
				out = append(out, prefix+s.shell)
			} else {
				out = append(out, s.shell)
			}
		}
		return out
	}
	g := dservice.DockerGuide{System: d.name}
	if d.family == "" || h.ostree {
		text := "NusaShell does not know this distribution's package for it. Look in your distribution's documentation for Docker, or use Docker's static programs."
		if h.release["ID"] == "nixos" {
			text = "Set virtualisation.docker.rootless.enable = true; and virtualisation.docker.rootless.setSocketVariable = true; in configuration.nix, then run nixos-rebuild switch."
		}
		g.Sections = []section{{Title: "Install Docker", Text: text, LinkText: pageText, LinkURL: page}}
		return g
	}
	pkgs := func(rootless bool) []step {
		switch d.family {
		case "apt":
			return aptSteps(h, d, rootless)
		case "dnf":
			return dnfSteps(h, d, rootless)
		case "zypper":
			if rootless {
				return []step{{shell: "zypper install docker docker-buildx docker-rootless-extras", admin: true}}
			}
			return []step{{shell: "zypper install docker docker-buildx", admin: true}}
		case "pacman":
			return []step{{shell: "pacman -S docker docker-buildx", admin: true}}
		}
		return []step{{shell: "apk add docker docker-cli-buildx", admin: true}}
	}
	n := 0
	title := func(s string) string { n++; return fmt.Sprintf("%d. %s", n, s) }
	if h.systemd && h.uid != 0 && (d.repo != "" || d.family == "zypper") {
		g.Sections = append(g.Sections,
			section{Title: title("Install Docker"), Text: "These add Docker's own package source when it is not there yet, then install from it.", Commands: typed(pkgs(true)), LinkText: pageText, LinkURL: page},
			section{Title: title("Set it up for your user"), Text: "This is rootless Docker: it runs as you, so nothing in it can do more on this computer than you can. Run the last line without sudo.",
				Commands: typed(rootlessSteps(h)), LinkText: "Docker's page on rootless mode", LinkURL: docsRootless},
			section{Title: "Or for the whole computer", Text: "Regular Docker runs as root. Your user joins the docker group, or every command needs sudo and NusaShell cannot use it. " + groupWarning + " Sign out and back in afterwards; restart the computer if NusaShell keeps running when you sign out.",
				Commands: typed(append(serviceSteps(h), regularGroup(h)...)), LinkText: "Docker's page on the group", LinkURL: docsPostInstall})
		return g
	}
	g.Sections = append(g.Sections, section{Title: title("Install Docker"), Commands: typed(pkgs(false)), LinkText: pageText, LinkURL: page})
	if s := serviceSteps(h); len(s) > 0 {
		g.Sections = append(g.Sections, section{Title: title("Start it"), Commands: typed(s)})
	}
	if h.uid != 0 {
		g.Sections = append(g.Sections, section{Title: title("Let your user in"), Text: "Without this, every command needs sudo and NusaShell cannot use Docker. " + groupWarning + " Sign out and back in afterwards; restart the computer if NusaShell keeps running when you sign out.",
			Commands: typed(regularGroup(h)), LinkText: "Docker's page on the group", LinkURL: docsPostInstall})
	}
	return g
}

// regularGroup is joinSteps as a person types them, without the shortcut
// that saves a running program from its old groups.
func regularGroup(h host) []step {
	if h.has("apk") {
		return []step{{shell: "addgroup " + h.user + " docker", admin: true}}
	}
	return []step{{shell: "groupadd -f docker", admin: true}, {shell: "usermod -aG docker " + h.user, admin: true}}
}
