package admin

import (
	"bytes"
	"strings"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func TestPrintOfferCarriesWhatTheUIWouldShow(t *testing.T) {
	var buf bytes.Buffer
	printOffer(&buf, dservice.BrowserInstallOffer{
		Missing: true, Searched: "PATH (chromium)", Platform: "linux/amd64",
		Unusable: []dservice.BrowserUnusable{{Path: "/data/chrome/chrome-headless-shell-linux64/chrome-headless-shell", Reason: "needs glibc, which this system does not have"}, {Path: "/opt/old-chrome", Reason: "Running as root without --no-sandbox is not supported."}},
		Methods: []dservice.BrowserInstallMethod{
			{ID: "pkg:apk", Label: "Install chromium with apk", Detail: "apk install chromium (Alpine)", NeedsRoot: true, CanRun: false, Commands: []string{"sudo apk add chromium"}},
		},
		Guide: "Run this as an administrator on the machine running NusaShell, then check again.",
	})
	out := buf.String()
	for _, want := range []string{
		"Found /data/chrome/chrome-headless-shell-linux64/chrome-headless-shell, but it cannot start: needs glibc, which this system does not have.",
		"Found /opt/old-chrome, but it cannot start: Running as root without --no-sandbox is not supported.",
		"pkg:apk — Install chromium with apk (needs root)",
		"$ sudo apk add chromium",
		"Run this as an administrator on the machine running NusaShell, then check again.",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "No Chrome or Chromium found") {
		t.Fatalf("an unusable browser replaces the nothing-found line:\n%s", out)
	}
	if strings.Contains(out, "browser install` for the first") {
		t.Fatalf("no runnable method should not suggest running install:\n%s", out)
	}
}

func TestPrintOfferNamesTheEPELAdviceAndCommands(t *testing.T) {
	var buf bytes.Buffer
	printOffer(&buf, dservice.BrowserInstallOffer{
		Missing: true, Searched: "PATH (google-chrome, chromium)", Platform: "linux/amd64",
		Methods: []dservice.BrowserInstallMethod{
			{ID: "download", Label: "Download Chrome for Testing (headless shell)", Detail: "chrome-headless-shell linux64 into /data/chrome", CanRun: true},
		},
		Guide:    "Chromium for this system comes from the EPEL repository, which is not enabled here. Adding a repository is your choice.",
		Commands: []string{"sudo dnf install -y epel-release", "sudo dnf install -y chromium"},
	})
	out := buf.String()
	for _, want := range []string{
		"No Chrome or Chromium found. Searched: PATH (google-chrome, chromium)",
		"Chromium for this system comes from the EPEL repository, which is not enabled here. Adding a repository is your choice.",
		"$ sudo dnf install -y epel-release",
		"$ sudo dnf install -y chromium",
		"browser install` for the first",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}
