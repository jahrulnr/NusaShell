package admin

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
	"github.com/jahrulnr/nusashell/infrastructure/system"
	"golang.org/x/term"
)

const serveAdminUsage = `Usage: ` + CLIName + ` serve [--port N]
       ` + CLIName + ` serve install [--no-service] [--linger] [--no-migrate]
       ` + CLIName + ` serve start|stop|status|shortcut

The serve family owns the WebUI: run it in the foreground, install it
for the current user, and manage the host service.

install copies this executable to ` + installedBinHint + ` and
registers the WebUI service with the host manager — the service runs
this same binary with "serve" and starts at login, or at boot with OpenRC. Re-running install
updates the binary and restarts a running service onto it; install and
update are one command. ` + CLIName + ` uninstall reverses both.

install also puts that directory on your PATH, so a new terminal finds
` + CLIName + `: in the startup files of your shells on Linux and macOS, in
your account's environment variables on Windows.

shortcut sets this user's NusaShell launcher entry: with NusaShell
Desktop installed it removes the WebUI entry so the menu opens Desktop;
otherwise it writes the WebUI entry. install does the same.

Flags (install):
  --no-service   copy the CLI only
  --linger       keep the service running after logout (where supported)
  --no-migrate   skip the NusaMation migration offer
`

const uninstallUsage = `Usage: ` + CLIName + ` uninstall

Removes the WebUI service registration, the copied binary at
` + installedBinHint + `, and the PATH entry install added.
Config and data stay where they are.
`

// IsServeAdmin reports argv that manages the WebUI service. Flags such
// as --port stay with the foreground server.
func IsServeAdmin(arg string) bool {
	switch arg {
	case "install", "start", "stop", "status", "shortcut":
		return true
	default:
		return false
	}
}

// serveInstall copies the running executable into the user's bin dir
// and registers the WebUI service with the host manager. --no-service
// stops after the copy. A missing or unsupported manager still leaves
// the CLI installed.
func serveInstall(args []string, stdin *os.File, stdout, stderr io.Writer, svc system.Service) int {
	fs := flag.NewFlagSet("serve install", flag.ContinueOnError)
	fs.SetOutput(stderr)
	noService := fs.Bool("no-service", false, "copy the CLI only")
	linger := fs.Bool("linger", false, "keep the user service running after logout")
	noMigrate := fs.Bool("no-migrate", false, "skip the NusaMation migration offer")
	fs.Usage = func() { fmt.Fprint(stderr, serveAdminUsage) }
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "%s: unexpected argument %q\n", CLIName, fs.Arg(0))
		fmt.Fprint(stderr, serveAdminUsage)
		return 2
	}
	configPath, created, err := ensureInstalledConfig()
	if err != nil {
		fmt.Fprintln(stderr, CLIName+":", err)
		return 1
	}
	if created {
		fmt.Fprintf(stderr, "%s: no config found; wrote defaults to %s\n", CLIName, configPath)
	}
	bin, err := userBinPath()
	if err != nil {
		fmt.Fprintln(stderr, CLIName+":", err)
		return 1
	}
	// The launcher is found before anything changes: a missing one must not
	// leave a stopped service behind a half-done install.
	var launcherSrc, launcherDest string
	if !*noService {
		if launcherSrc, launcherDest, err = launcherSource(bin); err != nil {
			fmt.Fprintln(stderr, CLIName+":", err)
			return 1
		}
	}
	// Was there a live service? The question must be asked before
	// prepareBinaryInstall, which may stop one to free the image.
	restarting := !*noService && svc.Active(CLIName)
	if err := prepareBinaryInstall(svc, bin, stderr); err != nil {
		fmt.Fprintln(stderr, CLIName+":", err)
		return 1
	}
	if _, err := installBinary(bin); err != nil {
		fmt.Fprintln(stderr, CLIName+":", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s: installed CLI at %s\n", CLIName, bin)
	if launcherSrc != "" {
		if _, err := copyBinary(launcherSrc, launcherDest); err != nil {
			fmt.Fprintln(stderr, CLIName+":", err)
			return 1
		}
	}
	putOnPath(bin, stdout, stderr)
	if err := syncShortcut(localWebURL(configPath)); err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", CLIName, err)
	}
	// The migration offer runs before any service registration: the
	// migration needs the exclusive storage lease, and a running WebUI
	// holds it.
	if !*noMigrate {
		interactive := stdin != nil && term.IsTerminal(int(stdin.Fd()))
		var in io.Reader
		if stdin != nil {
			in = stdin
		}
		offerNusaMationMigration(in, interactive, stdout, stderr, configPath)
	}
	if *noService {
		if *linger {
			fmt.Fprintf(stderr, "%s: --linger has no effect with --no-service\n", CLIName)
		}
		return 0
	}
	return installWebService(svc, restarting, *linger, stdout, stderr)
}

// addUserPath and removeUserPath edit the user's real startup files or
// registry. Tests replace them.
var (
	addUserPath    = system.AddUserPath
	removeUserPath = system.RemoveUserPath
)

// putOnPath lets new terminals find the installed CLI by name and says what
// that took. Failing to do so does not fail the install: the CLI works by its
// full path, and the message carries the line to add by hand.
func putOnPath(bin string, stdout, stderr io.Writer) {
	dir := filepath.Dir(bin)
	changed, err := addUserPath(dir)
	if len(changed) > 0 {
		fmt.Fprintf(stdout, "%s: added %s to PATH in %s\n", CLIName, dir, strings.Join(changed, ", "))
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s: could not add %s to PATH everywhere: %s\nTo add it yourself:\n  %s\n", CLIName, dir, err, pathAdvice(dir))
	}
	// The new entry comes last on PATH, so another copy found now stays
	// ahead of it in every new terminal.
	if found, err := exec.LookPath(CLIName); err == nil && !sameFile(found, bin) {
		fmt.Fprintf(stderr, "%s: typing %s runs %s, not this install; remove that copy to use %s\n", CLIName, CLIName, found, bin)
	} else if !dirOnPath(dir) {
		fmt.Fprintf(stdout, "%s: open a new terminal to run %s by name, or type this in the current one:\n  %s\n", CLIName, CLIName, sessionPathLine(dir))
	}
}

// sameFile reports whether two paths lead to one file, through any symlink.
func sameFile(a, b string) bool {
	ai, aerr := os.Stat(a)
	bi, berr := os.Stat(b)
	return aerr == nil && berr == nil && os.SameFile(ai, bi)
}

// Uninstall removes the service registration, the copied binary, and the
// PATH entry install added.
// Config and data stay where they are.
func Uninstall(args []string, stdout, stderr io.Writer, svc system.Service) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Fprint(stdout, uninstallUsage)
		return 0
	}
	if len(args) != 0 {
		fmt.Fprint(stderr, uninstallUsage)
		return 2
	}
	code := 0
	note, err := svc.Deregister(CLIName)
	if note != "" {
		fmt.Fprintf(stderr, "%s: %s\n", CLIName, note)
	}
	if err != nil {
		if rootErr, ok := errors.AsType[*system.NeedsRootError](err); ok {
			// The service is still installed: remove nothing else, or the
			// binary would go from under a service the owner has not
			// removed yet.
			writeNeedsRoot(stderr, fmt.Sprintf("%s needs root to %s the service. Run these commands, then run %q again:",
				rootErr.Manager, rootErr.What, CLIName+" uninstall"), rootErr.Commands)
			return 1
		}
		fmt.Fprintln(stderr, CLIName+":", err)
		code = 1
	}
	bin, err := userBinPath()
	if err != nil {
		fmt.Fprintln(stderr, CLIName+":", err)
		if code == 0 {
			code = 1
		}
	} else if removed, rmErr := removeInstalledBinary(bin); rmErr != nil {
		fmt.Fprintln(stderr, CLIName+":", rmErr)
		if code == 0 {
			code = 1
		}
	} else if removed {
		fmt.Fprintf(stdout, "%s: removed %s\n", CLIName, bin)
	}
	if launch := serviceExec(bin); bin != "" && !samePath(launch, bin) {
		if removed, rmErr := removeInstalledBinary(launch); rmErr != nil {
			fmt.Fprintln(stderr, CLIName+":", rmErr)
			if code == 0 {
				code = 1
			}
		} else if removed {
			fmt.Fprintf(stdout, "%s: removed %s\n", CLIName, launch)
		}
	}
	if bin != "" {
		dir := filepath.Dir(bin)
		if pathInUse(dir) {
			// Other programs there may rely on the entry by now.
			fmt.Fprintf(stdout, "%s: left %s on PATH; other programs are installed there\n", CLIName, dir)
		} else if changed, err := removeUserPath(dir); err != nil {
			fmt.Fprintf(stderr, "%s: could not take %s off PATH: %s\n", CLIName, dir, err)
			if code == 0 {
				code = 1
			}
		} else if len(changed) > 0 {
			fmt.Fprintf(stdout, "%s: removed %s from PATH in %s\n", CLIName, dir, strings.Join(changed, ", "))
		}
	}
	if err := removeShortcut(); err != nil {
		fmt.Fprintln(stderr, CLIName+":", err)
	}
	cfg, cfgErr := userConfigPath()
	data, dataErr := userDataDir()
	if cfgErr == nil {
		fmt.Fprintf(stdout, "%s: kept config %s\n", CLIName, cfg)
	}
	if dataErr == nil {
		fmt.Fprintf(stdout, "%s: kept data %s\n", CLIName, data)
	}
	return code
}

// ServeAdmin handles `nusashell serve install|start|stop|status|shortcut`.
func ServeAdmin(args []string, stdin *os.File, stdout, stderr io.Writer, svc system.Service) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, serveAdminUsage)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, serveAdminUsage)
		return 0
	case "install":
		return serveInstall(args[1:], stdin, stdout, stderr, svc)
	case "start", "stop", "status":
		if len(args) != 1 {
			fmt.Fprint(stderr, serveAdminUsage)
			return 2
		}
		return serveControl(args[0], stdout, stderr, svc)
	case "shortcut":
		if len(args) != 1 {
			fmt.Fprint(stderr, serveAdminUsage)
			return 2
		}
		return serveShortcut(stderr)
	default:
		fmt.Fprintf(stderr, "%s: unknown serve command %q\n", CLIName, args[0])
		fmt.Fprint(stderr, serveAdminUsage)
		return 2
	}
}

// serveShortcut re-syncs this user's launcher entry — run after
// NusaShell Desktop comes or goes so the menu opens the right one.
func serveShortcut(stderr io.Writer) int {
	configPath, err := userConfigPath()
	if err != nil {
		fmt.Fprintln(stderr, CLIName+":", err)
		return 1
	}
	if err := syncShortcut(localWebURL(configPath)); err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", CLIName, err)
		return 1
	}
	return 0
}

// serveStopTimeout bounds the graceful drain wait. The shutdown barrier's
// own budget is 25 s; past this the sequence is wedged and the manager's
// stop is the recourse.
const serveStopTimeout = 40 * time.Second

// writeNeedsRoot prints a manager's root refusal: the sentence, then the
// commands one per line in the "$ command" form the other diagnostics use.
func writeNeedsRoot(stderr io.Writer, sentence string, commands []string) {
	fmt.Fprintf(stderr, "%s: %s\n", CLIName, sentence)
	for _, c := range commands {
		fmt.Fprintf(stderr, "  $ %s\n", c)
	}
}

// stopService asks the manager to stop the service and reports the answer:
// a root refusal names the commands, anything else its own error.
func stopService(stderr io.Writer, svc system.Service) int {
	if err := svc.Stop(CLIName); err != nil {
		if rootErr, ok := errors.AsType[*system.NeedsRootError](err); ok {
			writeNeedsRoot(stderr, fmt.Sprintf("%s needs root to %s the service. Run:", rootErr.Manager, rootErr.What), rootErr.Commands)
			return 1
		}
		fmt.Fprintln(stderr, CLIName+":", err)
		return 1
	}
	return 0
}

// serveStop stops the running service. A manager that restarts the service
// after every exit — OpenRC's supervise-daemon — would turn an HTTP stop
// into a restart: the drain ends the process and the manager starts it
// again. Such a manager is asked to stop it directly. Otherwise the HTTP
// path is the graceful one on every platform — on Windows a manager stop
// is a hard kill that leaves the unclean-exit marker the next start
// reports.
func serveStop(stderr io.Writer, svc system.Service) int {
	if svc.RestartsOnExit(CLIName) {
		return stopService(stderr, svc)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	srv, err := dialServer(ctx, "")
	if err == nil {
		addr := strings.TrimPrefix(srv.base, "http://")
		var out struct {
			Stopping bool `json:"stopping"`
		}
		stopErr := srv.call(ctx, http.MethodPost, "/api/system/stop", nil, nil, &out)
		srv.close()
		if stopErr == nil && out.Stopping && waitServerDown(addr, serveStopTimeout) {
			return 0
		}
	}
	return stopService(stderr, svc)
}

// waitServerDown polls the listener until it refuses — the drain closes
// it in the sockets phase, ahead of the storage close that ends the
// process. The settle covers that tail so a following start finds the
// storage lease free.
func waitServerDown(addr string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		conn, err := net.DialTimeout("tcp", addr, 500*time.Millisecond)
		if err != nil {
			time.Sleep(1500 * time.Millisecond)
			return true
		}
		_ = conn.Close()
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func serveControl(action string, stdout, stderr io.Writer, svc system.Service) int {
	if action == "stop" {
		return serveStop(stderr, svc)
	}
	// start and status report against the configured port; stop above
	// needs no config — a broken config path must not block stopping.
	configPath, err := userConfigPath()
	if err != nil {
		fmt.Fprintln(stderr, CLIName+":", err)
		return 1
	}
	port := listenPort(configPath)
	if action == "status" {
		fmt.Fprintf(stdout, "%s: WebUI available at %s\n", CLIName, localWebBase(configPath))
		// The marker says a generated password is in effect — observed
		// only: status never creates the database or mints a password.
		if spec, specConfig, err := webServiceSpec(); err != nil {
			printErr(stderr, err)
		} else if err := serviceLogin(spec, specConfig, false, stdout); err != nil {
			printErr(stderr, err)
		}
		report, state, err := svc.Status(CLIName)
		if report != "" {
			fmt.Fprintln(stdout, report)
		}
		if err != nil {
			fmt.Fprintln(stderr, CLIName+":", err)
			return 1
		}
		if state == system.StateRunning {
			return 0
		}
		// Registered-but-not-running is not a query failure — LSB
		// convention reports it as 3.
		return 3
	}
	// A start against a held port crash-loops the service until the
	// manager's restart budget burns out — then every later start is
	// refused with no hint of the real conflict. Report it up front;
	// an already-running service still delegates so start stays
	// idempotent.
	if !svc.Active(CLIName) && portInUse(port) {
		fmt.Fprintln(stderr, portHeldMessage(port))
		return 1
	}
	// The owner password is settled before the manager starts the
	// service: a generated one prints even when Start then fails,
	// because the database already holds it. A bootstrap that cannot
	// settle it — an unreadable config, a storage the lease refuses —
	// refuses the start: proceeding would boot a service that can
	// demand a login nobody holds the password to.
	spec, specConfig, err := webServiceSpec()
	if err != nil {
		printErr(stderr, err)
		return 1
	}
	if err := serviceLogin(spec, specConfig, true, stdout); err != nil {
		printErr(stderr, err)
		return 1
	}
	if err := svc.Start(CLIName); err != nil {
		if rootErr, ok := errors.AsType[*system.NeedsRootError](err); ok {
			writeNeedsRoot(stderr, fmt.Sprintf("%s needs root to %s the service. Run:", rootErr.Manager, rootErr.What), rootErr.Commands)
			return 1
		}
		if portInUse(port) {
			fmt.Fprintln(stderr, portHeldMessage(port))
		} else {
			fmt.Fprintln(stderr, CLIName+":", err)
		}
		return 1
	}
	return 0
}

func portHeldMessage(port int) string {
	return fmt.Sprintf("%s: 127.0.0.1:%d is already in use — a foreground `nusashell serve`/`make serve` or another process may hold it", CLIName, port)
}

// portInUse reports whether a listener accepts on the loopback port —
// the cheapest way to explain a refused start or a failed bind.
func portInUse(port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func listenPort(configPath string) int {
	fallback := config.NewConfig().Server.Port
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return fallback
	}
	cfg, err := config.Validate(raw)
	if err != nil || cfg.Server.Port < 1 {
		return fallback
	}
	return cfg.Server.Port
}

// serviceWorkingDir is the unit WorkingDirectory. An absolute storage.dir
// is stable. A relative one stays relative to the home directory — pinning
// it under the data directory would nest ./data inside itself.
func serviceWorkingDir(home, configPath string) string {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return home
	}
	cfg, err := config.Validate(raw)
	if err != nil || !filepath.IsAbs(cfg.Storage.Dir) {
		return home
	}
	return cfg.Storage.Dir
}

// localServerConfig is the server section the local URL resolves
// against — the file's validated values, or the defaults when the file
// cannot be read.
func localServerConfig(configPath string) config.ServerConfig {
	srv := config.NewConfig().Server
	if raw, err := os.ReadFile(configPath); err == nil {
		if cfg, err := config.Validate(raw); err == nil {
			srv = cfg.Server
		}
	}
	return srv
}

// localWebURL is where the menu/desktop shortcut points: the
// configured server's local authority, or the defaults when the
// config cannot be read.
func localWebURL(configPath string) string {
	srv := localServerConfig(configPath)
	return "http://" + srv.LocalAuthority(srv.Port) + "/"
}

// localWebBase is localWebURL without the trailing slash — the
// "WebUI available at" lines.
func localWebBase(configPath string) string {
	srv := localServerConfig(configPath)
	return "http://" + srv.LocalAuthority(srv.Port)
}

// desktopEntry is the XDG applications entry `serve install` writes on
// Linux — a launcher that opens the WebUI in the default browser.
func desktopEntry(url string) string {
	return "[Desktop Entry]\n" +
		"Type=Application\n" +
		"Name=" + ProductName + "\n" +
		"Comment=" + ProductName + " WebUI\n" +
		"Exec=xdg-open " + url + "\n" +
		"Icon=" + CLIName + "\n" +
		"Terminal=false\n" +
		"Categories=Network;\n"
}

// internetShortcut is the Start Menu entry `serve install` writes on
// Windows — the .url form Windows opens with the default browser.
func internetShortcut(url string) string {
	return "[InternetShortcut]\r\nURL=" + url + "\r\n"
}

// syncShortcut writes the WebUI launcher entry, or removes it when
// NusaShell Desktop is installed so the menu's NusaShell opens Desktop.
func syncShortcut(url string) error {
	if desktopInstalled() {
		return removeShortcut()
	}
	return installShortcut(url)
}

// installBinary copies the running executable to dest. The same file
// (reinstall from the installed path) is left untouched. The temp file
// sits next to dest so the rename stays on one filesystem, and the
// running process keeps its old inode until it is restarted.
func installBinary(dest string) (bool, error) {
	src, err := os.Executable()
	if err != nil {
		return false, err
	}
	src, err = filepath.EvalSymlinks(src)
	if err != nil {
		return false, err
	}
	return copyBinary(src, dest)
}

// copyBinary installs src at dest through the installBinary mechanics:
// the same file is left untouched, and the temp file sits next to dest
// so the rename stays on one filesystem.
func copyBinary(src, dest string) (bool, error) {
	dest, err := filepath.Abs(dest)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return false, err
	}
	if destInfo, statErr := os.Stat(dest); statErr == nil {
		srcInfo, err := os.Stat(src)
		if err != nil {
			return false, err
		}
		if os.SameFile(srcInfo, destInfo) {
			return false, nil
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return false, statErr
	}
	in, err := os.Open(src)
	if err != nil {
		return false, err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".nusashell-*")
	if err != nil {
		return false, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return false, err
	}
	return true, nil
}

// ensureInstalledConfig creates the user config once. An existing file is
// not rewritten — server.port and storage.dir may already be choices.
// A new file gets an absolute storage.dir so the service and the CLI do
// not depend on the working directory.
func ensureInstalledConfig() (string, bool, error) {
	configPath, err := userConfigPath()
	if err != nil {
		return "", false, err
	}
	dataDir, err := userDataDir()
	if err != nil {
		return "", false, err
	}
	store := repoconfig.NewLocal()
	exists, err := store.Exists(configPath)
	if err != nil || exists {
		return configPath, false, err
	}
	cfg := config.NewConfig()
	cfg.Storage.Dir = dataDir
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", false, err
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return "", false, err
	}
	if err := store.WriteAtomic(configPath, append(raw, '\n')); err != nil {
		return "", false, err
	}
	return configPath, true, nil
}

// InstalledLauncherPath is where the service launcher is installed, or ""
// where the service runs the CLI itself (every platform but Windows).
func InstalledLauncherPath() (string, error) {
	bin, err := userBinPath()
	if err != nil {
		return "", err
	}
	if launch := serviceExec(bin); !samePath(launch, bin) {
		return launch, nil
	}
	return "", nil
}

// InstalledBinPath is the executable `serve install` places for the current
// user, the path the host service runs and an in-place update replaces.
func InstalledBinPath() (string, error) {
	return userBinPath()
}

func dirOnPath(dir string) bool {
	dir = filepath.Clean(dir)
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		if entry == "" {
			continue
		}
		cleaned := filepath.Clean(entry)
		if !filepath.IsAbs(cleaned) {
			abs, err := filepath.Abs(cleaned)
			if err != nil {
				continue
			}
			cleaned = abs
		}
		if samePath(cleaned, dir) {
			return true
		}
	}
	return false
}

// webServiceSpec describes the WebUI service for the host manager —
// the installed binary, the storage dir as cwd, the config path pinned
// in its environment. The registration identity is CLIName.
func webServiceSpec() (system.Spec, string, error) {
	bin, err := userBinPath()
	if err != nil {
		return system.Spec{}, "", err
	}
	configPath, err := userConfigPath()
	if err != nil {
		return system.Spec{}, "", err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return system.Spec{}, "", err
	}
	return system.Spec{
		Name:        CLIName,
		Description: ProductName,
		Exec:        serviceExec(bin),
		Args:        []string{"serve"},
		WorkingDir:  serviceWorkingDir(home, configPath),
		Env:         serviceEnv(home, configPath),
	}, configPath, nil
}

// installWebService registers the WebUI service with the selected host
// manager. A manager that is not available degrades to a warning — the
// CLI copy already stands by the time this runs. restarting is the
// pre-install active state, kept since a platform that had to stop the
// service to replace the binary can no longer ask.
func installWebService(svc system.Service, restarting, linger bool, stdout, stderr io.Writer) int {
	spec, configPath, err := webServiceSpec()
	if err != nil {
		fmt.Fprintln(stderr, CLIName+":", err)
		return 1
	}
	if err := svc.Available(); err != nil {
		fmt.Fprintf(stderr, "%s: %s; service was not installed\n", CLIName, err)
		return 0
	}
	// The owner password is settled before the manager is asked: a
	// generated one prints even when Register then fails, because the
	// database already holds it. A bootstrap that cannot settle it
	// refuses the registration — a service started without it could
	// demand a login nobody holds the password to.
	if err := serviceLogin(spec, configPath, true, stdout); err != nil {
		printErr(stderr, err)
		return 1
	}
	// The report names what Register actually did: a running service is
	// restarted onto the new binary, a stopped one is started — install
	// and update are one command either way.
	if err := svc.Register(spec); err != nil {
		if rootErr, ok := errors.AsType[*system.NeedsRootError](err); ok {
			if rootErr.Restarted {
				writeNeedsRoot(stderr, fmt.Sprintf("service restarted onto the new binary. Its %s service file also changed, and that needs root. Run these commands:", rootErr.Manager), rootErr.Commands)
			} else {
				writeNeedsRoot(stderr, fmt.Sprintf("the service is not installed yet: %s needs root for it. Run these commands, then open %s:", rootErr.Manager, localWebURL(configPath)), rootErr.Commands)
			}
			return 0
		}
		fmt.Fprintln(stderr, CLIName+":", err)
		return 1
	}
	action := "service started"
	if restarting {
		action = "service restarted onto the new binary"
	}
	fmt.Fprintf(stdout, "%s: WebUI available at %s (%s, starts at %s)\n", CLIName, localWebBase(configPath), action, svc.StartsAt())
	if linger {
		if err := svc.PersistAcrossLogout(); err != nil {
			if errors.Is(err, system.ErrUnsupported) {
				fmt.Fprintf(stderr, "%s: the %s cannot keep the service running after logout; --linger skipped\n", CLIName, svc.Name())
			} else {
				fmt.Fprintln(stderr, CLIName+":", err)
			}
		}
	}
	// The service is running; a host whose manager does not let it bound
	// local commands will refuse exec and terminals. The install itself
	// worked, so the exit code stays 0 — the diagnosis and its commands
	// go to stderr. Nothing is changed on the host here.
	writeWorkloadBlock(stderr, svc.WorkloadBlock())
	return 0
}

// writeWorkloadBlock renders one diagnosis — message, commands, note — or
// nothing for a nil block (the host's boundary works).
func writeWorkloadBlock(w io.Writer, block *dservice.WorkloadBlock) {
	if block == nil {
		return
	}
	fmt.Fprintf(w, "%s: local commands (exec, sessions, the terminal) are unavailable: %s\n", CLIName, block.Message)
	for _, c := range block.Commands {
		fmt.Fprintf(w, "  $ %s\n", c)
	}
	if block.Note != "" {
		fmt.Fprintln(w, block.Note)
	}
}
