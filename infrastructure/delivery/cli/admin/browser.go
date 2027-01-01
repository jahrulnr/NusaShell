package admin

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repobrowserprofile "github.com/jahrulnr/nusashell/infrastructure/repository/browserprofile"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
	servicebrowser "github.com/jahrulnr/nusashell/infrastructure/service/browser"
)

const browserUsage = `usage: ` + CLIName + ` browser <status|install|login> [method|profile]

The Chrome or Chromium the threads' browser runs: the one thing the binary
cannot carry. Works without a running server.
  status            which executable resolves, or how to get one
  install [method]  run an install method (default: the first offered)
  login [profile]   open a profile in a window to sign in by hand, with no
                    automation attached (sites such as Google refuse sign-ins
                    from automated browsers). Close the window when done.
                    Stops the server from starting until the window closes.
`

// Browser finds or installs the browser executable.
func Browser(args []string, stdout, stderr io.Writer) int {
	op := "status"
	if len(args) > 0 {
		op = args[0]
	}
	if op == "-h" || op == "--help" || op == "help" {
		fmt.Fprint(stdout, browserUsage)
		return 0
	}
	if (op != "status" && op != "install" && op != "login") || len(args) > 2 || (op == "status" && len(args) > 1) {
		fmt.Fprint(stderr, browserUsage)
		return 2
	}
	cfg, _, err := LoadConfig(false)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	if op == "login" {
		return browserLogin(&cfg, args, stdout, stderr)
	}
	lease, err := AcquireStorageLease(&cfg, storagelease.RoleStorageCLI)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer func() { _ = lease.Close() }()
	m := servicebrowser.New(servicebrowser.Options{ExecPath: cfg.Browser.Exec, InstallDir: filepath.Join(cfg.Storage.Dir, "chrome")})
	defer m.Shutdown()
	// Both commands answer whether a browser works here, so a found one is
	// started, headless, where looking it up does not already do that.
	offer := m.VerifyStart(context.Background())
	if !offer.Missing {
		fmt.Fprintln(stdout, "Browser executable:", offer.ExecPath)
		if !offer.Verified {
			fmt.Fprintln(stdout, "It did not answer in time, so it is not confirmed to work.")
		}
		return 0
	}
	if op == "status" {
		printOffer(stdout, offer)
		return 0
	}
	// The default is the first method NusaShell can run here; a method
	// that needs an administrator is shown with its commands instead.
	method := ""
	for _, me := range offer.Methods {
		if me.CanRun {
			method = me.ID
			break
		}
	}
	if len(args) == 2 {
		method = args[1]
	}
	if method == "" {
		printOffer(stderr, offer)
		fmt.Fprintln(stderr, "nusashell: no install method can run on this host — run the commands above as an administrator, then check again")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	p, err := m.Install(ctx, method, stdout)
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, "Done. Threads use", p, "from their next browser session.")
	return 0
}

// printOffer writes what the browser offer says: what was found and cannot
// start, where it looked, each method — with the commands an administrator
// runs where NusaShell cannot run it — and the host's own advice (the
// EPEL repository on the RHEL family is a choice, never automatic).
func printOffer(w io.Writer, offer dservice.BrowserInstallOffer) {
	for _, u := range offer.Unusable {
		fmt.Fprintf(w, "Found %s, but it cannot start: %s.\n", u.Path, strings.TrimRight(u.Reason, "."))
	}
	if len(offer.Unusable) == 0 {
		fmt.Fprintln(w, "No Chrome or Chromium found. Searched:", offer.Searched)
	}
	if len(offer.Methods) == 0 {
		fmt.Fprintln(w, "\nNo install method works on this host. Install Chrome or Chromium, then put it on PATH or set browser.exec.")
	} else {
		fmt.Fprintln(w, "\nInstall options:")
		runnable := false
		for _, me := range offer.Methods {
			root := ""
			if me.NeedsRoot {
				root = " (needs root)"
			}
			fmt.Fprintf(w, "  %s — %s%s\n      %s\n", me.ID, me.Label, root, me.Detail)
			if me.CanRun {
				runnable = true
			}
			if !me.CanRun && len(me.Commands) > 0 {
				for _, c := range me.Commands {
					fmt.Fprintf(w, "      $ %s\n", c)
				}
			}
		}
		if runnable {
			fmt.Fprintf(w, "\nRun `%s browser install` for the first, or `%s browser install <id>`.\n", CLIName, CLIName)
		}
	}
	if offer.Guide != "" {
		fmt.Fprintln(w, "\n"+offer.Guide)
	}
	for _, c := range offer.Commands {
		fmt.Fprintf(w, "  $ %s\n", c)
	}
	if offer.Proot {
		fmt.Fprintln(w, "\nproot: only a package manager works here (there is no linux/arm64 Chrome build), and the browser runs without its sandbox.")
	}
}

// browserLogin opens one profile in a visible window for a sign-in done by
// hand. It takes the storage lease exclusively: a running server holds it
// shared, so the server cannot use the profile while the window is open.
func browserLogin(cfg *config.Config, args []string, stdout, stderr io.Writer) int {
	profile := servicebrowser.DefaultProfile
	if len(args) == 2 {
		profile = args[1]
	}
	if !valueobject.ValidBrowserProfileName(profile) {
		fmt.Fprintf(stderr, "nusashell: profile name %q: use 1-32 lowercase letters, digits, \"-\" or \"_\"\n", profile)
		return 2
	}
	lease, err := storagelease.Acquire(cfg.Storage.Dir, storagelease.Exclusive, storagelease.Options{
		Role: storagelease.RoleStorageCLI, Command: CLIName, Version: currentBuildVersion(),
	})
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	defer func() { _ = lease.Close() }()
	if err := lease.CheckNoMarker(); err != nil {
		printErr(stderr, err)
		return 1
	}
	cfg.Storage.Dir = lease.Path()
	// The server's profile root, so the window opens the folder the
	// server's sessions read.
	dir := backupBrowserDir(cfg.Browser.Dir, cfg.Storage.Dir)
	if strings.TrimSpace(cfg.Browser.Dir) == "" {
		dir, _ = servicebrowser.ProfileRoot(dir)
	}
	m := servicebrowser.New(servicebrowser.Options{
		ExecPath: cfg.Browser.Exec, InstallDir: filepath.Join(cfg.Storage.Dir, "chrome"),
		ProfileDir: dir, Settings: repobrowserprofile.New(dir),
	})
	defer m.Shutdown()
	if err := m.OpenWindow(profile, stdout); err != nil {
		printErr(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, "Window closed. Threads use the profile's sign-in from their next browser session.")
	return 0
}
