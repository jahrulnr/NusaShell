package browser

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// planOn builds the offer's plan from hand-made host facts, so every
// distribution and privilege shape is one table row.
func planOn(h installHost, dir string) (methods []plannedMethod, guide string, guideCommands []string) {
	return planMethods(h, dir)
}

func methodByID(methods []plannedMethod, id string) (plannedMethod, bool) {
	for _, m := range methods {
		if m.method.ID == id {
			return m, true
		}
	}
	return plannedMethod{}, false
}

func methodIDs(methods []plannedMethod) []string {
	out := make([]string, len(methods))
	for i, m := range methods {
		out[i] = m.method.ID
	}
	return out
}

// rootHost is a root host with the named package managers present.
func rootHost(ids ...string) installHost {
	bins := map[string]string{}
	for _, id := range ids {
		bins[id] = "/usr/bin/" + id
	}
	return installHost{elevated: system.Elevated{Root: true}, bins: bins, download: true}
}

func TestPlanMethodsPerDistribution(t *testing.T) {
	if runtime.GOOS+"/"+runtime.GOARCH != "linux/amd64" {
		t.Skip("the download platform table is amd64")
	}
	sudoHost := func(allow bool, ids ...string) installHost {
		h := rootHost(ids...)
		h.elevated = system.Elevated{Sudo: "/usr/bin/sudo", AllowSudo: func([][]string) bool { return allow }}
		return h
	}
	cases := []struct {
		name      string
		host      installHost
		dir       string
		wantIDs   []string
		wantGuide string
		wantCmds  []string
		canRun    map[string]bool
		stepsOf   map[string][][]string
		cmdsOf    map[string][]string
	}{
		{
			name:    "debian as root: download and apt",
			host:    rootHost("apt"),
			dir:     "/data/chrome",
			wantIDs: []string{"download", "pkg:apt"},
			canRun:  map[string]bool{"download": true, "pkg:apt": true},
			stepsOf: map[string][][]string{"pkg:apt": {
				{"/usr/bin/apt", "update"},
				{"/usr/bin/apt", "install", "-y", "chromium"},
			}},
			cmdsOf: map[string][]string{"pkg:apt": {
				"apt-get update",
				"apt-get install -y chromium",
			}},
		},
		{
			name:    "debian with password-free sudo wraps the steps",
			host:    sudoHost(true, "apt"),
			dir:     "/data/chrome",
			wantIDs: []string{"download", "pkg:apt"},
			canRun:  map[string]bool{"pkg:apt": true},
			stepsOf: map[string][][]string{"pkg:apt": {
				{"/usr/bin/sudo", "-n", "-k", "--", "/usr/bin/apt", "update"},
				{"/usr/bin/sudo", "-n", "-k", "--", "/usr/bin/apt", "install", "-y", "chromium"},
			}},
			cmdsOf: map[string][]string{"pkg:apt": {
				"sudo apt-get update",
				"sudo apt-get install -y chromium",
			}},
		},
		{
			name:      "debian without sudo permission: commands and the manual guide",
			host:      sudoHost(false, "apt"),
			dir:       "/data/chrome",
			wantIDs:   []string{"download", "pkg:apt"},
			canRun:    map[string]bool{"download": true, "pkg:apt": false},
			wantGuide: manualGuide,
			stepsOf:   map[string][][]string{"pkg:apt": nil},
			cmdsOf: map[string][]string{"pkg:apt": {
				"sudo apt-get update",
				"sudo apt-get install -y chromium",
			}},
		},
		{
			name:    "alpine: apk alone, no glibc loader",
			host:    installHost{elevated: system.Elevated{Root: true}, bins: map[string]string{"apk": "/sbin/apk"}, download: false},
			dir:     "/data/chrome",
			wantIDs: []string{"pkg:apk"},
			canRun:  map[string]bool{"pkg:apk": true},
			stepsOf: map[string][][]string{"pkg:apk": {{"/sbin/apk", "add", "chromium"}}},
			cmdsOf:  map[string][]string{"pkg:apk": {"apk add chromium"}},
		},
		{
			name:    "alpine non-root: apk commands, no button",
			host:    installHost{elevated: system.Elevated{Sudo: "/usr/bin/sudo", AllowSudo: func([][]string) bool { return false }}, bins: map[string]string{"apk": "/sbin/apk"}, download: false},
			dir:     "/data/chrome",
			wantIDs: []string{"pkg:apk"},
			canRun:  map[string]bool{"pkg:apk": false},
			cmdsOf:  map[string][]string{"pkg:apk": {"sudo apk add chromium"}},
			// the download is not offered, so an administrator's command is
			// the only way: the guide says so
			wantGuide: manualGuide,
		},
		{
			name:      "centos stream without EPEL: download, and the EPEL advice with its commands",
			host:      installHost{elevated: system.Elevated{Root: true}, bins: map[string]string{"dnf": "/usr/bin/dnf"}, rhel: true, epel: false, download: true},
			dir:       "/data/chrome",
			wantIDs:   []string{"download"},
			canRun:    map[string]bool{"download": true},
			wantGuide: epelGuide,
			wantCmds:  []string{"dnf install -y epel-release", "dnf install -y chromium"},
		},
		{
			name:      "centos stream without EPEL as a regular user: sudo in the EPEL commands",
			host:      installHost{elevated: system.Elevated{Sudo: "/usr/bin/sudo", AllowSudo: func([][]string) bool { return false }}, bins: map[string]string{"dnf": "/usr/bin/dnf"}, rhel: true, epel: false, download: true},
			dir:       "/data/chrome",
			wantIDs:   []string{"download"},
			wantGuide: epelGuide,
			wantCmds:  []string{"sudo dnf install -y epel-release", "sudo dnf install -y chromium"},
		},
		{
			name:    "centos stream with EPEL offers dnf chromium",
			host:    installHost{elevated: system.Elevated{Root: true}, bins: map[string]string{"dnf": "/usr/bin/dnf"}, rhel: true, epel: true, download: true},
			dir:     "/data/chrome",
			wantIDs: []string{"download", "pkg:dnf"},
			canRun:  map[string]bool{"pkg:dnf": true},
			stepsOf: map[string][][]string{"pkg:dnf": {{"/usr/bin/dnf", "install", "-y", "chromium"}}},
			cmdsOf:  map[string][]string{"pkg:dnf": {"dnf install -y chromium"}},
		},
		{
			name:    "fedora keeps dnf chromium",
			host:    rootHost("dnf"),
			dir:     "/data/chrome",
			wantIDs: []string{"download", "pkg:dnf"},
			canRun:  map[string]bool{"pkg:dnf": true},
			stepsOf: map[string][][]string{"pkg:dnf": {{"/usr/bin/dnf", "install", "-y", "chromium"}}},
			cmdsOf:  map[string][]string{"pkg:dnf": {"dnf install -y chromium"}},
		},
		{
			name: "arch with a database that knows chromium",
			host: func() installHost {
				h := rootHost("pacman")
				h.pacmanChromium = true
				return h
			}(),
			dir:     "/data/chrome",
			wantIDs: []string{"download", "pkg:pacman"},
			canRun:  map[string]bool{"pkg:pacman": true},
			stepsOf: map[string][][]string{"pkg:pacman": {{"/usr/bin/pacman", "-S", "--needed", "--noconfirm", "chromium"}}},
			cmdsOf:  map[string][]string{"pkg:pacman": {"pacman -S --needed --noconfirm chromium"}},
		},
		{
			name: "arch whose database does not know chromium: the system update is shown, never run",
			host: func() installHost {
				h := rootHost("pacman")
				h.pacmanChromium = false
				return h
			}(),
			dir:       "/data/chrome",
			wantIDs:   []string{"download", "pkg:pacman"},
			canRun:    map[string]bool{"pkg:pacman": false},
			wantGuide: manualGuide,
			stepsOf:   map[string][][]string{"pkg:pacman": nil},
			cmdsOf:    map[string][]string{"pkg:pacman": {"pacman -Syu chromium"}},
		},
		{
			name:      "docker without sudo: commands carry no sudo",
			host:      installHost{elevated: system.Elevated{Container: true}, bins: map[string]string{"apt": "/usr/bin/apt"}, download: true},
			dir:       "/data/chrome",
			wantIDs:   []string{"download", "pkg:apt"},
			canRun:    map[string]bool{"pkg:apt": false},
			wantGuide: manualGuide,
			cmdsOf: map[string][]string{"pkg:apt": {
				"apt-get update",
				"apt-get install -y chromium",
			}},
		},
		{
			name:    "no install folder: no download",
			host:    rootHost("apt"),
			dir:     "",
			wantIDs: []string{"pkg:apt"},
			canRun:  map[string]bool{"pkg:apt": true},
		},
		{
			name: "ubuntu: apt's chromium is a snap stub, so only the download is offered",
			host: func() installHost {
				h := rootHost("apt")
				h.ubuntu = true
				return h
			}(),
			dir:     "/data/chrome",
			wantIDs: []string{"download"},
			canRun:  map[string]bool{"download": true},
		},
		{
			name: "ubuntu without a download (arm64 proot): no method at all, and the advice stands",
			host: func() installHost {
				h := rootHost("apt")
				h.ubuntu = true
				h.download = false
				return h
			}(),
			dir:     "/data/chrome",
			wantIDs: []string{},
			canRun:  map[string]bool{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			methods, guide, guideCommands := planOn(tc.host, tc.dir)
			if !slices.Equal(methodIDs(methods), tc.wantIDs) {
				t.Fatalf("methods = %v, want %v", methodIDs(methods), tc.wantIDs)
			}
			if guide != tc.wantGuide {
				t.Fatalf("guide = %q, want %q", guide, tc.wantGuide)
			}
			if !reflect.DeepEqual(guideCommands, tc.wantCmds) {
				t.Fatalf("guide commands = %v, want %v", guideCommands, tc.wantCmds)
			}
			for id, want := range tc.canRun {
				m, ok := methodByID(methods, id)
				if !ok {
					t.Fatalf("method %s missing", id)
				}
				if m.method.CanRun != want {
					t.Fatalf("%s canRun = %v, want %v", id, m.method.CanRun, want)
				}
			}
			for id, want := range tc.stepsOf {
				m, _ := methodByID(methods, id)
				if !reflect.DeepEqual(m.steps, want) && !(len(m.steps) == 0 && len(want) == 0) {
					t.Fatalf("%s steps = %v, want %v", id, m.steps, want)
				}
			}
			for id, want := range tc.cmdsOf {
				m, _ := methodByID(methods, id)
				if !reflect.DeepEqual(m.method.Commands, want) {
					t.Fatalf("%s commands = %v, want %v", id, m.method.Commands, want)
				}
			}
		})
	}
}

// fakeExecutable writes a script that answers the start check as told.
func fakeExecutable(t *testing.T, dir, name, script string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

const goodBrowser = "#!/bin/sh\necho 'chrome 149.0'\nexit 0\n"

const brokenBrowser = "#!/bin/sh\necho 'chrome: cannot open display' >&2\nexit 1\n"

// A broken browser earlier in the search order does not hide a working one
// later: the automatic search skips what cannot start, and the offer names
// what it skipped when nothing starts.
func TestSearchExecSkipsUnstartableAndTheOfferNamesIt(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the start check is Linux-only")
	}
	dir := t.TempDir()
	broken := fakeExecutable(t, dir, "google-chrome", brokenBrowser)
	good := fakeExecutable(t, dir, "chromium", goodBrowser)
	oldLook := lookPath
	lookPath = func(name string) (string, error) {
		switch name {
		case "google-chrome":
			return broken, nil
		case "chromium":
			return good, nil
		}
		return "", errors.New("not found")
	}
	t.Cleanup(func() { lookPath = oldLook })

	path, _, unusable, err := searchExec("", "browser.exec", "")
	if err != nil || path != good {
		t.Fatalf("searchExec = %q, %v, unusable %+v; want the working later browser", path, err, unusable)
	}
	if len(unusable) != 1 || unusable[0].Path != broken || !strings.Contains(unusable[0].Reason, "cannot open display") {
		t.Fatalf("unusable = %+v, want the skipped broken browser", unusable)
	}

	// Nothing starts: the offer reports the unusable browser and stays missing,
	// and the launch error names that browser with its reason instead of
	// "no Chrome or Chromium found".
	lookPath = func(name string) (string, error) {
		if name == "google-chrome" {
			return broken, nil
		}
		return "", errors.New("not found")
	}
	_, _, _, err = searchExec("", "browser.exec", "")
	wantErr := "the browser at " + broken + " cannot start: chrome: cannot open display. Install a working one from Settings → Tools → Browser or with `nusashell browser install`, or set browser.exec"
	if err == nil || err.Error() != wantErr {
		t.Fatalf("err = %v, want %q", err, wantErr)
	}
	m := New(Options{InstallDir: filepath.Join(dir, "chrome")})
	defer m.Shutdown()
	offer := m.InstallOffer()
	if !offer.Missing || offer.ExecPath != "" {
		t.Fatalf("offer = %+v, want missing with no executable", offer)
	}
	if len(offer.Unusable) != 1 || offer.Unusable[0].Path != broken {
		t.Fatalf("unusable = %+v, want the broken browser", offer.Unusable)
	}
	if !strings.Contains(offer.Unusable[0].Reason, "cannot open display") {
		t.Fatalf("reason = %q", offer.Unusable[0].Reason)
	}
	// With nothing found at all the message keeps saying so.
	lookPath = func(string) (string, error) { return "", errors.New("not found") }
	_, _, _, err = searchExec("", "browser.exec", "")
	if err == nil || !strings.HasPrefix(err.Error(), "no Chrome or Chromium found: ") {
		t.Fatalf("err = %v, want the nothing-found message", err)
	}
}

// A configured browser is never skipped: the owner picked it, and the
// offer reports it unusable rather than quietly searching past it.
func TestConfiguredBrowserIsReportedUnusableNotSkipped(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the start check is Linux-only")
	}
	dir := t.TempDir()
	broken := fakeExecutable(t, dir, "my-chrome", brokenBrowser)
	good := fakeExecutable(t, dir, "chromium", goodBrowser)
	oldLook := lookPath
	lookPath = func(name string) (string, error) {
		switch name {
		case "my-chrome":
			return broken, nil
		case "chromium":
			return good, nil
		}
		return "", errors.New("not found")
	}
	t.Cleanup(func() { lookPath = oldLook })

	m := New(Options{ExecPath: "my-chrome", InstallDir: filepath.Join(dir, "chrome")})
	defer m.Shutdown()
	offer := m.InstallOffer()
	if !offer.Missing || offer.ExecPath != "" {
		t.Fatalf("offer = %+v, want missing with the configured browser unusable", offer)
	}
	if len(offer.Unusable) == 0 || offer.Unusable[0].Path != broken {
		t.Fatalf("unusable = %+v, want the configured browser named", offer.Unusable)
	}
}
