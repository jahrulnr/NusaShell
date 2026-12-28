package git

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestGitInstallOfferUsesHostCapabilities(t *testing.T) {
	tests := []struct {
		name, os        string
		bins            []string
		root, container bool
		pacmanHasGit    bool
		sudo            bool
		installed       bool
		want            [][]string
		guideContains   string
	}{
		{name: "existing Git", os: "linux", bins: []string{"git", "apt-get"}, installed: true},
		{name: "Debian as root", os: "linux", bins: []string{"apt-get"}, root: true, want: [][]string{{"/tools/apt-get", "update"}, {"/tools/apt-get", "install", "-y", "git"}}},
		{name: "Fedora with prompt-free sudo", os: "linux", bins: []string{"dnf", "sudo"}, sudo: true, want: [][]string{{"/tools/sudo", "-n", "-k", "--", "/tools/dnf", "install", "-y", "git"}}},
		{name: "regular user without sudo permission", os: "linux", bins: []string{"dnf", "sudo"}, guideContains: "sudo dnf install -y git"},
		{name: "Docker without sudo", os: "linux", bins: []string{"apt-get"}, container: true, guideContains: "apt-get update\napt-get install -y git"},
		{name: "Alpine container as root", os: "linux", bins: []string{"apk"}, root: true, container: true, want: [][]string{{"/tools/apk", "add", "--no-cache", "git"}}},
		{name: "Arch as root", os: "linux", bins: []string{"pacman"}, root: true, pacmanHasGit: true, want: [][]string{{"/tools/pacman", "-S", "--needed", "--noconfirm", "git"}}},
		{name: "Arch without a package database", os: "linux", bins: []string{"pacman"}, root: true, guideContains: "pacman -Syu git"},
		{name: "openSUSE as root", os: "linux", bins: []string{"zypper"}, root: true, want: [][]string{{"/tools/zypper", "--non-interactive", "install", "git"}}},
		{name: "Windows with WinGet", os: "windows", bins: []string{"winget"}, want: [][]string{{"/tools/winget", "install", "--id", "Git.Git", "--exact", "--source", "winget", "--scope", "user", "--silent", "--disable-interactivity", "--accept-package-agreements", "--accept-source-agreements"}}},
		{name: "Windows without WinGet", os: "windows", guideContains: "git-scm.com/install/windows"},
		{name: "Mac with Homebrew", os: "darwin", bins: []string{"/opt/homebrew/bin/brew"}, want: [][]string{{"/opt/homebrew/bin/brew", "install", "git"}}},
		{name: "Mac without Homebrew", os: "darwin", guideContains: "xcode-select --install"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookup := func(name string) (string, error) {
				for _, bin := range tt.bins {
					if bin == name {
						if strings.HasPrefix(bin, "/") {
							return bin, nil
						}
						return "/tools/" + bin, nil
					}
				}
				return "", errors.New("not found")
			}
			plan := planInstall(tt.os, tt.root, tt.container, lookup, func(_ string) bool { return tt.pacmanHasGit }, func(_ string, _ [][]string) bool { return tt.sudo })
			if plan.offer.Installed != tt.installed || plan.offer.CanInstall != (len(tt.want) > 0) || !reflect.DeepEqual(plan.steps, tt.want) {
				t.Fatalf("offer %+v, steps %v, want installed %v and steps %v", plan.offer, plan.steps, tt.installed, tt.want)
			}
			guide := strings.Join(plan.offer.Commands, "\n") + "\n" + plan.offer.GuideURL
			if !strings.Contains(guide, tt.guideContains) {
				t.Errorf("guide %q missing %q", guide, tt.guideContains)
			}
		})
	}
}
