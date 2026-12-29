//go:build linux

package browser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadOSReleaseAndRHELFamily(t *testing.T) {
	cases := []struct {
		name string
		file string
		rhel bool
	}{
		{"centos stream", "NAME=\"CentOS Stream\"\nID=\"centos\"\nID_LIKE=\"rhel fedora\"\n", true},
		{"rhel", "ID=\"rhel\"\nID_LIKE=\"fedora\"\n", true},
		{"rocky", "ID=\"rocky\"\nID_LIKE=\"rhel centos fedora\"\n", true},
		{"almalinux", "ID=\"almalinux\"\nID_LIKE=\"rhel centos fedora\"\n", true},
		{"fedora", "ID=fedora\nVERSION_ID=43\n", false},
		{"fedora with rhel-like", "ID=fedora\nID_LIKE=\"rhel\"\n", false},
		{"debian", "ID=debian\n", false},
		{"alpine", "ID=alpine\n", false},
		{"arch", "ID=arch\nID_LIKE=archlinux\n", false},
		{"commented line ignored", "# ID=centos\nID=debian\n", false},
		{"no file", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "os-release")
			if tc.file != "" {
				if err := os.WriteFile(p, []byte(tc.file), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			old := osReleasePath
			osReleasePath = p
			t.Cleanup(func() { osReleasePath = old })
			if got := readOSRelease().rhelFamily(); got != tc.rhel {
				t.Fatalf("rhelFamily = %v, want %v (parsed %+v)", got, tc.rhel, readOSRelease())
			}
		})
	}
}

func TestRepolistHasEPEL(t *testing.T) {
	stock := `repo id                     repo name
appstream                   CentOS Stream 9 - AppStream
baseos                      CentOS Stream 9 - BaseOS
extras-common               CentOS Stream 9 - Extras packages
`
	withEPEL := stock + `epel                        Extra Packages for Enterprise Linux 9 - x86_64
epel-next                   Extra Packages for Enterprise Linux 9 - Next - x86_64
`
	if repolistHasEPEL(stock) {
		t.Fatal("stock CentOS Stream 9 lists no EPEL repository")
	}
	if !repolistHasEPEL(withEPEL) {
		t.Fatal("an enabled epel repo id must count")
	}
	if !repolistHasEPEL("repo id repo name\nEPEL  Extra Packages\n") {
		t.Fatal("an upper-case EPEL id must count")
	}
	if repolistHasEPEL("") || repolistHasEPEL("repo id repo name\n") {
		t.Fatal("an empty answer names no repository")
	}
}

func TestEPELEnabledRunsDnfWithoutMetadata(t *testing.T) {
	dir := t.TempDir()
	// The fake dnf answers the repolist call only, and records its args.
	log := filepath.Join(dir, "args.txt")
	script := "#!/bin/sh\nprintf '%s' \"$*\" > " + log + "\nprintf 'repo id repo name\\nepel Extra Packages\\n'\n"
	bin := filepath.Join(dir, "dnf")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if !epelEnabled(bin) {
		t.Fatal("epelEnabled = false, want true")
	}
	got, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != "-q repolist --cacheonly" {
		t.Fatalf("dnf args = %q, want -q repolist --cacheonly (no metadata download)", got)
	}
}
