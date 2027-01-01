package admin

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// TestMain keeps the package's installs away from the developer's own PATH:
// shell startup files found through ZDOTDIR, and the registry on Windows.
func TestMain(m *testing.M) {
	addUserPath = func(string) ([]string, error) { return nil, nil }
	removeUserPath = func(string) ([]string, error) { return nil, nil }
	os.Exit(m.Run())
}

func isolateInstallHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("CONFIG_PATH", "")
	// A test run from inside a NusaShell shell inherits NUSASHELL_ADDR;
	// dialServer would then talk to that live server instead of the one a
	// test staged.
	t.Setenv("NUSASHELL_ADDR", "")
	t.Setenv("NUSAMATION_DATA_DIR", "")
	t.Setenv("PATH", "/usr/bin")
	t.Chdir(t.TempDir())
	return home
}

// fakeService is the system.Service port scripted per test — the admin
// layer is exercised through the interface, the way main wires it.
type fakeService struct {
	availErr   error
	registered system.Spec
	regErr     error
	deregName  string
	deregNote  string
	deregErr   error
	startCalls int
	startErr   error
	stopCalls  int
	stopErr    error
	isActive   bool
	elsewhere  bool
	statusOut  string
	state      system.State
	statusErr  error
	lingerErr  error
	calls      []string
	startsAt   string
	restartOn  bool
	block      *dservice.WorkloadBlock
}

func (f *fakeService) Name() string { return "test service" }
func (f *fakeService) Available() error {
	f.calls = append(f.calls, "available")
	return f.availErr
}
func (f *fakeService) Register(spec system.Spec) error {
	f.calls = append(f.calls, "register")
	f.registered = spec
	return f.regErr
}
func (f *fakeService) Deregister(name string) (string, error) {
	f.calls = append(f.calls, "deregister "+name)
	f.deregName = name
	return f.deregNote, f.deregErr
}
func (f *fakeService) Start(name string) error {
	f.calls = append(f.calls, "start "+name)
	f.startCalls++
	return f.startErr
}
func (f *fakeService) Stop(name string) error {
	f.calls = append(f.calls, "stop "+name)
	f.stopCalls++
	return f.stopErr
}
func (f *fakeService) Restart(name string) error {
	f.calls = append(f.calls, "restart "+name)
	return nil
}
func (f *fakeService) Status(name string) (string, system.State, error) {
	f.calls = append(f.calls, "status "+name)
	return f.statusOut, f.state, f.statusErr
}
func (f *fakeService) Active(string) bool          { return f.isActive }
func (f *fakeService) ActiveElsewhere(string) bool { return f.elsewhere }
func (f *fakeService) MainPID(string) int          { return 0 }
func (f *fakeService) PersistAcrossLogout() error {
	f.calls = append(f.calls, "linger")
	return f.lingerErr
}
func (f *fakeService) StartsAt() string {
	if f.startsAt == "" {
		return "login"
	}
	return f.startsAt
}
func (f *fakeService) RestartsOnExit(string) bool { return f.restartOn }
func (f *fakeService) WorkloadBlock() *dservice.WorkloadBlock {
	return f.block
}

// writeServeConfig places a user config carrying the given port under
// the isolated HOME — serveControl reads the port from it via
// listenPort.
func writeServeConfig(t *testing.T, home string, port int) {
	t.Helper()
	cfg := filepath.Join(home, ".config", "nusashell", "config.json")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, fmt.Appendf(nil, "{\"server\":{\"port\":%d}}\n", port), 0o644); err != nil {
		t.Fatal(err)
	}
}

// heldPort opens a loopback listener and keeps it — the port counts
// as in-use until the caller closes the returned listener.
func heldPort(t *testing.T) (int, net.Listener) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln.Addr().(*net.TCPAddr).Port, ln
}

// freePort returns a loopback port that answered "refused" a moment
// ago — good enough to exercise the not-in-use branch.
func freePort(t *testing.T) int {
	t.Helper()
	port, ln := heldPort(t)
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

func TestServeLifecycle(t *testing.T) {
	for _, arg := range []string{"install", "start", "stop", "status", "shortcut"} {
		if !IsServeAdmin(arg) {
			t.Fatalf("IsServeAdmin(%q) = false", arg)
		}
	}
	for _, arg := range []string{"--port", "-h", "help", "--help", "repair", "uninstall"} {
		if IsServeAdmin(arg) {
			t.Fatalf("IsServeAdmin(%q) = true", arg)
		}
	}
}

func TestServeStartRefusesHeldPort(t *testing.T) {
	home := isolateInstallHome(t)
	port, ln := heldPort(t)
	defer ln.Close()
	writeServeConfig(t, home, port)
	svc := &fakeService{}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"start"}, nil, &out, &errs, svc); code == 0 {
		t.Fatal("start on a held port succeeded")
	}
	if !strings.Contains(errs.String(), "already in use") {
		t.Fatalf("stderr = %q, want the port conflict named", errs.String())
	}
	if svc.startCalls != 0 {
		t.Fatalf("start reached the manager with a held port: %v", svc.calls)
	}
}

func TestServeStartDelegates(t *testing.T) {
	home := isolateInstallHome(t)
	writeServeConfig(t, home, freePort(t))
	svc := &fakeService{}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"start"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("start exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	if svc.startCalls != 1 {
		t.Fatalf("start did not reach the manager: %v", svc.calls)
	}
}

func TestServeStopDelegatesWithoutConfig(t *testing.T) {
	isolateInstallHome(t)
	// stop must not depend on the config path resolving — a broken
	// config cannot be allowed to block stopping the service.
	svc := &fakeService{}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"stop"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("stop exit %d\n%s", code, errs.String())
	}
	if svc.stopCalls != 1 {
		t.Fatalf("stop did not reach the manager: %v", svc.calls)
	}
}

func TestWaitServerDown(t *testing.T) {
	// A refused port counts as down — plus the settle for the storage
	// close that follows the listener.
	port := freePort(t)
	start := time.Now()
	if !waitServerDown(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 5*time.Second) {
		t.Fatal("free port did not count as down")
	}
	if time.Since(start) < 1500*time.Millisecond {
		t.Fatal("returned before the post-listener settle")
	}
	// A held listener stays up until its timeout.
	port, ln := heldPort(t)
	defer ln.Close()
	if waitServerDown(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 300*time.Millisecond) {
		t.Fatal("held port counted as down")
	}
}

func TestServeStopSurfacesImplError(t *testing.T) {
	isolateInstallHome(t)
	svc := &fakeService{stopErr: errors.New("systemctl --user stop: boom")}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"stop"}, nil, &out, &errs, svc); code == 0 {
		t.Fatal("stop succeeded against a failing manager")
	}
	if !strings.Contains(errs.String(), "boom") {
		t.Fatalf("stderr = %q", errs.String())
	}
}

func TestServeStartFailureNamesHeldPort(t *testing.T) {
	home := isolateInstallHome(t)
	// The service believes itself active (so the preflight delegates),
	// start still fails, and the port turns out held — the conflict
	// message beats the raw manager error.
	port, ln := heldPort(t)
	defer ln.Close()
	writeServeConfig(t, home, port)
	svc := &fakeService{isActive: true, startErr: errors.New("systemctl --user start nusashell.service: boom")}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"start"}, nil, &out, &errs, svc); code == 0 {
		t.Fatal("start succeeded against a failing manager")
	}
	if !strings.Contains(errs.String(), "already in use") {
		t.Fatalf("stderr = %q, want the port conflict named", errs.String())
	}
}

func TestServeStartDelegatesWhenServiceActive(t *testing.T) {
	home := isolateInstallHome(t)
	// The service's own listener holds the port — an active service
	// must still delegate start (a no-op), not be refused as a
	// foreign port conflict.
	port, ln := heldPort(t)
	defer ln.Close()
	writeServeConfig(t, home, port)
	svc := &fakeService{isActive: true}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"start"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("start exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	if svc.startCalls != 1 {
		t.Fatalf("active service start did not reach the manager: %v", svc.calls)
	}
}

func TestServeStartFailureSurfacesImplError(t *testing.T) {
	home := isolateInstallHome(t)
	writeServeConfig(t, home, freePort(t))
	svc := &fakeService{startErr: errors.New("start failed — see `journalctl -u x`")}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"start"}, nil, &out, &errs, svc); code == 0 {
		t.Fatal("start succeeded against a failing manager")
	}
	if !strings.Contains(errs.String(), "journalctl") {
		t.Fatalf("stderr = %q, want the impl's own hint passed through", errs.String())
	}
}

func TestServeInstallWarnsWhenManagerUnavailable(t *testing.T) {
	home := isolateInstallHome(t)
	// serve install is the full install — the CLI copy stands even when
	// no manager exists, so the service gap degrades to a warning.
	svc := &fakeService{availErr: errors.New("user systemd is unavailable (no bus)")}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"install"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("install exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "bin", "nusashell")); err != nil {
		t.Fatal(err)
	}
	for _, c := range svc.calls {
		if c == "register" {
			t.Fatalf("register ran without a manager: %v", svc.calls)
		}
	}
	if !strings.Contains(errs.String(), "service was not installed") {
		t.Fatalf("stderr = %q", errs.String())
	}
}

func TestInstallLingerUnsupportedIsNote(t *testing.T) {
	isolateInstallHome(t)
	svc := &fakeService{lingerErr: fmt.Errorf("%w: test service", system.ErrUnsupported)}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"install", "--linger"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("install exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	if !strings.Contains(errs.String(), "--linger skipped") {
		t.Fatalf("stderr = %q, want the unsupported note", errs.String())
	}
}

func TestServeStatusMapsStateToExitCode(t *testing.T) {
	home := isolateInstallHome(t)
	writeServeConfig(t, home, freePort(t))
	for _, tc := range []struct {
		state    system.State
		statusEr error
		wantCode int
	}{
		{system.StateRunning, nil, 0},
		{system.StateStopped, nil, 3},
		{system.StateFailed, nil, 3},
		{system.StateUnknown, errors.New("bus gone"), 1},
	} {
		t.Run(fmt.Sprint(tc.state), func(t *testing.T) {
			svc := &fakeService{statusOut: "report", state: tc.state, statusErr: tc.statusEr}
			var out, errs bytes.Buffer
			if code := ServeAdmin([]string{"status"}, nil, &out, &errs, svc); code != tc.wantCode {
				t.Fatalf("status exit %d, want %d", code, tc.wantCode)
			}
		})
	}
}

func TestUninstallDeregisters(t *testing.T) {
	home := isolateInstallHome(t)
	bin := filepath.Join(home, ".local", "bin", "nusashell")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	svc := &fakeService{deregNote: "bus down; removed the file anyway"}
	var out, errs bytes.Buffer
	if code := Uninstall(nil, &out, &errs, svc); code != 0 {
		t.Fatalf("uninstall exit %d", code)
	}
	if svc.deregName != "nusashell" {
		t.Fatalf("deregister called with %q, want the CLI name", svc.deregName)
	}
	if _, err := os.Stat(bin); !os.IsNotExist(err) {
		t.Fatalf("binary still present after uninstall: %v", err)
	}
	if !strings.Contains(errs.String(), "removed the file anyway") {
		t.Fatalf("stderr = %q, want the impl's note surfaced", errs.String())
	}
}

func TestInstallCopiesExecutable(t *testing.T) {
	src, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	src, err = filepath.EvalSymlinks(src)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "nusashell")
	copied, err := installBinary(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !copied {
		t.Fatal("expected a copy")
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, before) {
		t.Fatal("copied bytes differ from the executable")
	}
	fi, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %v, want 0755", fi.Mode().Perm())
	}
	after, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, before) {
		t.Fatal("source executable was modified")
	}
}

func TestInstallBinarySkipsSameFile(t *testing.T) {
	src, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	src, err = filepath.EvalSymlinks(src)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	copied, err := installBinary(src)
	if err != nil {
		t.Fatal(err)
	}
	if copied {
		t.Fatal("reinstall of the running executable copied onto itself")
	}
	after, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if before.Size() != after.Size() || before.ModTime() != after.ModTime() || before.Mode() != after.Mode() {
		t.Fatalf("executable changed: before %+v after %+v", before, after)
	}
}

func TestInstallRegistersWebService(t *testing.T) {
	home := isolateInstallHome(t)
	svc := &fakeService{}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"install"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("install exit %d\nstdout:\n%s\nstderr:\n%s", code, out.String(), errs.String())
	}
	bin := filepath.Join(home, ".local", "bin", "nusashell")
	if _, err := os.Stat(bin); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(home, ".config", "nusashell", "config.json")
	spec := svc.registered
	if spec.Name != "nusashell" {
		t.Fatalf("spec.Name = %q", spec.Name)
	}
	if spec.Exec != bin || len(spec.Args) != 1 || spec.Args[0] != "serve" {
		t.Fatalf("spec.Exec/Args = %q %v, want %s serve", spec.Exec, spec.Args, bin)
	}
	if spec.Env["CONFIG_PATH"] != cfg {
		t.Fatalf("spec.Env = %v, want CONFIG_PATH=%s", spec.Env, cfg)
	}
	if runtime.GOOS == "windows" {
		path := spec.Env["PATH"]
		if !strings.Contains(path, filepath.Join(home, "go", "bin")) {
			t.Fatalf("spec.Env PATH %q missing user Go bin", path)
		}
	} else if _, ok := spec.Env["PATH"]; ok {
		t.Fatalf("spec.Env froze a PATH outside Windows: %v", spec.Env)
	}
	data := filepath.Join(home, ".local", "share", "nusashell")
	if spec.WorkingDir != data {
		t.Fatalf("spec.WorkingDir = %q, want %q", spec.WorkingDir, data)
	}
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Storage.Dir != data {
		t.Fatalf("storage.dir = %q, want %q", loaded.Storage.Dir, data)
	}
	if !strings.Contains(out.String(), "open a new terminal") {
		t.Fatalf("stdout = %q, want the hint for the current terminal", out.String())
	}
	if !strings.Contains(out.String(), "http://127.0.0.1:10994") {
		t.Fatalf("stdout = %q, want WebUI url", out.String())
	}
}

func TestInstallWritesDesktopEntryAndIcon(t *testing.T) {
	home := isolateInstallHome(t)
	svc := &fakeService{}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"install"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("install exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	desktop := filepath.Join(home, ".local", "share", "applications", "nusashell.desktop")
	body, err := os.ReadFile(desktop)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"[Desktop Entry]",
		"Name=NusaShell",
		"Exec=xdg-open http://127.0.0.1:10994/",
		"Icon=nusashell",
		"Terminal=false",
		"Categories=Network;",
	} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("desktop entry missing %q:\n%s", want, body)
		}
	}
	icon := filepath.Join(home, ".local", "share", "icons", "hicolor", "256x256", "apps", "nusashell.png")
	raw, err := os.ReadFile(icon)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < 8 || !bytes.Equal(raw[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		t.Fatal("icon is not a PNG")
	}
}

func TestUninstallRemovesDesktopEntryAndIcon(t *testing.T) {
	home := isolateInstallHome(t)
	shortcuts := []string{
		filepath.Join(home, ".local", "share", "applications", "nusashell.desktop"),
		filepath.Join(home, ".local", "share", "icons", "hicolor", "256x256", "apps", "nusashell.png"),
	}
	for _, path := range shortcuts {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	svc := &fakeService{}
	var out, errs bytes.Buffer
	if code := Uninstall(nil, &out, &errs, svc); code != 0 {
		t.Fatalf("uninstall exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	for _, path := range shortcuts {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s still present after uninstall: %v", path, err)
		}
	}
}

func TestShortcutContent(t *testing.T) {
	url := "http://127.0.0.1:10994/"
	if got := internetShortcut(url); got != "[InternetShortcut]\r\nURL="+url+"\r\n" {
		t.Fatalf("internetShortcut = %q", got)
	}
	if got := desktopEntry(url); !strings.Contains(got, "Exec=xdg-open "+url) {
		t.Fatalf("desktopEntry = %q", got)
	}
}

func TestLocalWebURLFollowsConfiguredPort(t *testing.T) {
	home := isolateInstallHome(t)
	writeServeConfig(t, home, 1234)
	cfg := filepath.Join(home, ".config", "nusashell", "config.json")
	if got := localWebURL(cfg); got != "http://127.0.0.1:1234/" {
		t.Fatalf("localWebURL = %q", got)
	}
	if got := localWebURL(filepath.Join(home, "missing.json")); got != "http://127.0.0.1:10994/" {
		t.Fatalf("localWebURL(missing) = %q", got)
	}
}

func TestInstallReportsStartVsRestart(t *testing.T) {
	for _, tc := range []struct {
		name    string
		active  bool
		wantOut string
	}{
		{"fresh install starts", false, "service started"},
		{"update restarts", true, "service restarted onto the new binary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateInstallHome(t)
			svc := &fakeService{isActive: tc.active}
			var out, errs bytes.Buffer
			if code := ServeAdmin([]string{"install"}, nil, &out, &errs, svc); code != 0 {
				t.Fatalf("install exit %d\n%s\n%s", code, out.String(), errs.String())
			}
			if !strings.Contains(out.String(), tc.wantOut) {
				t.Fatalf("stdout = %q, want %q", out.String(), tc.wantOut)
			}
		})
	}
}

func TestInstallSkipsServiceWhenManagerUnavailable(t *testing.T) {
	home := isolateInstallHome(t)
	svc := &fakeService{availErr: errors.New("user systemd is unavailable (no bus)")}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"install"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("install exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "bin", "nusashell")); err != nil {
		t.Fatal(err)
	}
	for _, c := range svc.calls {
		if c == "register" {
			t.Fatalf("register ran without a manager: %v", svc.calls)
		}
	}
	if !strings.Contains(errs.String(), "service was not installed") {
		t.Fatalf("stderr = %q", errs.String())
	}
}

func TestInstallNoServiceSkipsManager(t *testing.T) {
	home := isolateInstallHome(t)
	svc := &fakeService{}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"install", "--no-service"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("install exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "bin", "nusashell")); err != nil {
		t.Fatal(err)
	}
	if len(svc.calls) != 0 {
		t.Fatalf("manager touched with --no-service: %v", svc.calls)
	}
}

func TestInstallLeavesExistingConfig(t *testing.T) {
	home := isolateInstallHome(t)
	cfg := filepath.Join(home, ".config", "nusashell", "config.json")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	body := []byte("{\"storage\":{\"dir\":\"./data\"}}\n")
	if err := os.WriteFile(cfg, body, 0o644); err != nil {
		t.Fatal(err)
	}
	svc := &fakeService{}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"install"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("install exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	got, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("config rewritten:\n%s", got)
	}
	if svc.registered.WorkingDir != home {
		t.Fatalf("spec.WorkingDir = %q, want home %q (relative storage.dir)", svc.registered.WorkingDir, home)
	}
}

func TestInstallLingerFailureStillSucceeds(t *testing.T) {
	isolateInstallHome(t)
	svc := &fakeService{lingerErr: errors.New("linger was not enabled: denied — sudo loginctl enable-linger $USER")}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"install", "--linger"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("install exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	if !strings.Contains(errs.String(), "sudo loginctl enable-linger") {
		t.Fatalf("stderr = %q", errs.String())
	}
	if !strings.Contains(out.String(), "http://127.0.0.1:10994") {
		t.Fatalf("stdout = %q", out.String())
	}
	if slices.Contains(svc.calls, "linger") {
		return
	}
	t.Fatalf("PersistAcrossLogout never called: %v", svc.calls)
}

func TestSyncShortcutRemovesEntryWhenDesktopInstalled(t *testing.T) {
	home := isolateInstallHome(t)
	shortcuts := []string{
		filepath.Join(home, ".local", "share", "applications", "nusashell.desktop"),
		filepath.Join(home, ".local", "share", "icons", "hicolor", "256x256", "apps", "nusashell.png"),
	}
	for _, path := range shortcuts {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := desktopInstalled
	desktopInstalled = func() bool { return true }
	t.Cleanup(func() { desktopInstalled = old })
	if err := syncShortcut("http://127.0.0.1:10994/"); err != nil {
		t.Fatal(err)
	}
	for _, path := range shortcuts {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s still present with Desktop installed: %v", path, err)
		}
	}
}

func TestSyncShortcutWritesEntryWithoutDesktop(t *testing.T) {
	home := isolateInstallHome(t)
	old := desktopInstalled
	desktopInstalled = func() bool { return false }
	t.Cleanup(func() { desktopInstalled = old })
	if err := syncShortcut("http://127.0.0.1:10994/"); err != nil {
		t.Fatal(err)
	}
	desktop := filepath.Join(home, ".local", "share", "applications", "nusashell.desktop")
	body, err := os.ReadFile(desktop)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "Exec=xdg-open http://127.0.0.1:10994/") {
		t.Fatalf("desktop entry = %q", body)
	}
}

func TestServeShortcutWritesEntry(t *testing.T) {
	home := isolateInstallHome(t)
	writeServeConfig(t, home, 1234)
	old := desktopInstalled
	desktopInstalled = func() bool { return false }
	t.Cleanup(func() { desktopInstalled = old })
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"shortcut"}, nil, &out, &errs, &fakeService{}); code != 0 {
		t.Fatalf("shortcut exit %d\n%s", code, errs.String())
	}
	desktop := filepath.Join(home, ".local", "share", "applications", "nusashell.desktop")
	body, err := os.ReadFile(desktop)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "Exec=xdg-open http://127.0.0.1:1234/") {
		t.Fatalf("desktop entry = %q, want the configured port", body)
	}
}

func TestServeShortcutRejectsExtraArgs(t *testing.T) {
	isolateInstallHome(t)
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"shortcut", "extra"}, nil, &out, &errs, &fakeService{}); code != 2 {
		t.Fatalf("shortcut extra-arg exit %d, want 2", code)
	}
}

func TestServeShortcutSurfacesError(t *testing.T) {
	isolateInstallHome(t)
	t.Setenv("HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"shortcut"}, nil, &out, &errs, &fakeService{}); code != 1 {
		t.Fatalf("shortcut exit %d, want 1", code)
	}
	if !strings.HasPrefix(errs.String(), CLIName+":") {
		t.Fatalf("stderr = %q, want the nusashell: prefix", errs.String())
	}
}

func TestUninstallKeepsConfigAndData(t *testing.T) {
	home := isolateInstallHome(t)
	cfg := filepath.Join(home, ".config", "nusashell", "config.json")
	data := filepath.Join(home, ".local", "share", "nusashell")
	bin := filepath.Join(home, ".local", "bin", "nusashell")
	for _, path := range []string{cfg, filepath.Join(data, "keep"), bin} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("marker"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	svc := &fakeService{}
	var out, errs bytes.Buffer
	if code := Uninstall(nil, &out, &errs, svc); code != 0 {
		t.Fatalf("uninstall exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	if svc.deregName != "nusashell" {
		t.Fatalf("deregister = %q, want the CLI name", svc.deregName)
	}
	if _, err := os.Stat(bin); !os.IsNotExist(err) {
		t.Fatalf("binary err = %v, want not exist", err)
	}
	if b, err := os.ReadFile(cfg); err != nil || string(b) != "marker" {
		t.Fatalf("config = %q, err %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(data, "keep")); err != nil || string(b) != "marker" {
		t.Fatalf("data = %q, err %v", b, err)
	}
	if !strings.Contains(out.String(), "kept config "+cfg) || !strings.Contains(out.String(), "kept data "+data) {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestUninstallSurfacesDeregisterError(t *testing.T) {
	isolateInstallHome(t)
	svc := &fakeService{deregErr: errors.New("systemctl --user disable --now: boom")}
	var out, errs bytes.Buffer
	if code := Uninstall(nil, &out, &errs, svc); code == 0 {
		t.Fatal("uninstall succeeded against a failing deregister")
	}
	if !strings.Contains(errs.String(), "boom") {
		t.Fatalf("stderr = %q", errs.String())
	}
}

func TestUninstallWithoutManagerSucceeds(t *testing.T) {
	home := isolateInstallHome(t)
	// A host with no service manager has no registration to remove; the
	// copied binary still goes and uninstall reports success.
	t.Setenv(system.BackendEnv, "bogus")
	bin := filepath.Join(home, ".local", "bin", "nusashell")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	if code := Uninstall(nil, &out, &errs, system.New()); code != 0 {
		t.Fatalf("uninstall exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	if _, err := os.Stat(bin); !os.IsNotExist(err) {
		t.Fatalf("binary err = %v, want not exist", err)
	}
	if !strings.Contains(errs.String(), "no service registration removed") {
		t.Fatalf("stderr = %q, want the no-manager note", errs.String())
	}
}

func TestServeInstallNoMigrateIsSilent(t *testing.T) {
	home := isolateInstallHome(t)
	source := filepath.Join(home, "nm-source")
	writeCandidate(t, source)
	t.Setenv("NUSAMATION_DATA_DIR", source)
	svc := &fakeService{availErr: errors.New("no manager")}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"install", "--no-migrate"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("install exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	if strings.Contains(out.String()+errs.String(), "NusaMation") {
		t.Fatalf("offer output despite --no-migrate:\n%s\n%s", out.String(), errs.String())
	}
}

func TestServeInstallNoServicePrintsFallbackNonInteractive(t *testing.T) {
	home := isolateInstallHome(t)
	source := filepath.Join(home, "nm-source")
	writeCandidate(t, source)
	t.Setenv("NUSAMATION_DATA_DIR", source)
	svc := &fakeService{}
	var out, errs bytes.Buffer
	// stdin nil means non-interactive: the hint line prints, no prompt,
	// no migration attempt, and the install exit code is unchanged.
	if code := ServeAdmin([]string{"install", "--no-service"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("install exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	if !strings.Contains(out.String(), "installed CLI at") {
		t.Fatalf("install message missing:\n%s", out.String())
	}
	if !strings.Contains(errs.String(), "NusaMation data found at "+source+"; migrate it with:") {
		t.Fatalf("fallback missing:\n%s", errs.String())
	}
	if !strings.Contains(errs.String(), "nusashell migrate nusamation --from '"+source+"' --into '") {
		t.Fatalf("CLI line missing:\n%s", errs.String())
	}
	if strings.Contains(errs.String(), "[Y/n]") {
		t.Fatalf("non-interactive install must never prompt:\n%s", errs.String())
	}
	for _, c := range svc.calls {
		if c == "register" {
			t.Fatalf("--no-service registered: %v", svc.calls)
		}
	}
}

// The install prints the host's workload diagnosis after the service step:
// the message, the administrator's commands, and what running them ends —
// the exit code stays 0, nothing is changed on the host.
func TestWriteWorkloadBlock(t *testing.T) {
	var buf bytes.Buffer
	writeWorkloadBlock(&buf, nil)
	if buf.Len() != 0 {
		t.Fatalf("a nil block must print nothing, got %q", buf.String())
	}
	writeWorkloadBlock(&buf, &dservice.WorkloadBlock{
		Code:     dservice.WorkloadBlockCPUNotDelegated,
		Message:  "systemd does not let nsaudit's services limit CPU use, so NusaShell will not start local commands.",
		Commands: []string{"sudo mkdir -p /etc/systemd/system/user@1000.service.d", "sudo systemctl restart user@1000.service"},
		Note:     "The last command restarts user@1000.service and ends everything nsaudit runs there, including a desktop session. Restarting the machine later works too.",
	})
	out := buf.String()
	for _, want := range []string{
		"nusashell: local commands (exec, sessions, the terminal) are unavailable: systemd does not let nsaudit's services limit CPU use, so NusaShell will not start local commands.",
		"  $ sudo mkdir -p /etc/systemd/system/user@1000.service.d",
		"  $ sudo systemctl restart user@1000.service",
		"The last command restarts user@1000.service and ends everything nsaudit runs there, including a desktop session. Restarting the machine later works too.",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

// --- OpenRC's root refusals: the CLI texts -------------------------------

func openrcInstallCommands() []string {
	return []string{
		"install -m 755 /home/u/.config/nusashell/nusashell.openrc /etc/init.d/nusashell",
		"rc-update add nusashell default",
		"rc-service nusashell restart",
	}
}

func TestInstallNeedsRootNotRestartedPrintsCommands(t *testing.T) {
	isolateInstallHome(t)
	svc := &fakeService{regErr: &system.NeedsRootError{
		Manager: "OpenRC", What: "install", Commands: openrcInstallCommands(),
	}}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"install"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("install exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	want := "nusashell: the service is not installed yet: OpenRC needs root for it. Run these commands, then open http://127.0.0.1:10994/:\n" +
		"  $ install -m 755 /home/u/.config/nusashell/nusashell.openrc /etc/init.d/nusashell\n" +
		"  $ rc-update add nusashell default\n" +
		"  $ rc-service nusashell restart\n"
	if !strings.HasSuffix(errs.String(), want) {
		t.Fatalf("stderr =\n%s\nwant the refusal block at the end:\n%s", errs.String(), want)
	}
	if strings.Contains(out.String(), "WebUI available") {
		t.Fatalf("a refused install must not claim the service runs:\n%s", out.String())
	}
}

func TestInstallNeedsRootRestartedPrintsCommands(t *testing.T) {
	isolateInstallHome(t)
	svc := &fakeService{regErr: &system.NeedsRootError{
		Manager: "OpenRC", What: "install", Commands: openrcInstallCommands(), Restarted: true,
	}}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"install"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("install exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	want := "nusashell: service restarted onto the new binary. Its OpenRC service file also changed, and that needs root. Run these commands:\n" +
		"  $ install -m 755 /home/u/.config/nusashell/nusashell.openrc /etc/init.d/nusashell\n" +
		"  $ rc-update add nusashell default\n" +
		"  $ rc-service nusashell restart\n"
	if !strings.HasSuffix(errs.String(), want) {
		t.Fatalf("stderr =\n%s\nwant the refusal block at the end:\n%s", errs.String(), want)
	}
	if strings.Contains(out.String(), "WebUI available") {
		t.Fatalf("a partly refused install must not claim the definition is in place:\n%s", out.String())
	}
}

func TestServeStartNeedsRootPrintsCommands(t *testing.T) {
	home := isolateInstallHome(t)
	writeServeConfig(t, home, freePort(t))
	svc := &fakeService{startErr: &system.NeedsRootError{
		Manager: "OpenRC", What: "start", Commands: []string{"rc-service nusashell start"},
	}}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"start"}, nil, &out, &errs, svc); code != 1 {
		t.Fatalf("start exit %d, want 1\n%s", code, errs.String())
	}
	want := "nusashell: OpenRC needs root to start the service. Run:\n  $ rc-service nusashell start\n"
	if errs.String() != want {
		t.Fatalf("stderr =\n%s\nwant\n%s", errs.String(), want)
	}
}

func TestServeStopNeedsRootPrintsCommands(t *testing.T) {
	isolateInstallHome(t)
	// RestartsOnExit sends stop straight to the manager: no HTTP stop, no
	// port to dial — the refusal is the manager's.
	svc := &fakeService{restartOn: true, stopErr: &system.NeedsRootError{
		Manager: "OpenRC", What: "stop", Commands: []string{"rc-service nusashell stop"},
	}}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"stop"}, nil, &out, &errs, svc); code != 1 {
		t.Fatalf("stop exit %d, want 1\n%s", code, errs.String())
	}
	want := "nusashell: OpenRC needs root to stop the service. Run:\n  $ rc-service nusashell stop\n"
	if errs.String() != want {
		t.Fatalf("stderr =\n%s\nwant\n%s", errs.String(), want)
	}
}

func TestUninstallNeedsRootRemovesNothing(t *testing.T) {
	home := isolateInstallHome(t)
	bin := filepath.Join(home, ".local", "bin", "nusashell")
	shortcut := filepath.Join(home, ".local", "share", "applications", "nusashell.desktop")
	for _, path := range []string{bin, shortcut} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	svc := &fakeService{deregErr: &system.NeedsRootError{
		Manager: "OpenRC", What: "remove",
		Commands: []string{"rc-service nusashell stop", "rc-update del nusashell default", "rm /etc/init.d/nusashell"},
	}}
	var out, errs bytes.Buffer
	if code := Uninstall(nil, &out, &errs, svc); code != 1 {
		t.Fatalf("uninstall exit %d, want 1\n%s", code, errs.String())
	}
	want := "nusashell: OpenRC needs root to remove the service. Run these commands, then run \"nusashell uninstall\" again:\n" +
		"  $ rc-service nusashell stop\n  $ rc-update del nusashell default\n  $ rm /etc/init.d/nusashell\n"
	if errs.String() != want {
		t.Fatalf("stderr =\n%s\nwant\n%s", errs.String(), want)
	}
	for _, path := range []string{bin, shortcut} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("%s went during a refused uninstall: %v", path, err)
		}
	}
	if strings.Contains(out.String(), "removed ") || strings.Contains(out.String(), "kept config") {
		t.Fatalf("a refused uninstall printed removal lines:\n%s", out.String())
	}
}

func TestInstallSaysStartsAtBoot(t *testing.T) {
	isolateInstallHome(t)
	svc := &fakeService{startsAt: "boot"}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"install"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("install exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	if !strings.Contains(out.String(), "(service started, starts at boot)") {
		t.Fatalf("stdout = %q, want starts at boot", out.String())
	}
}

// countingServer answers every request 401 and counts them — the HTTP stop
// path, observed from outside.
func countingServer(t *testing.T) (int, func() int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "no", http.StatusUnauthorized)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().(*net.TCPAddr).Port, func() int { return int(hits.Load()) }
}

// A manager that restarts the service after any exit turns an HTTP stop
// into a restart, so stop goes straight to the manager: the HTTP server is
// never asked.
func TestServeStopSkipsHTTPWhenManagerRestartsOnExit(t *testing.T) {
	home := isolateInstallHome(t)
	port, hits := countingServer(t)
	writeServeConfig(t, home, port)
	svc := &fakeService{restartOn: true}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"stop"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("stop exit %d\n%s", code, errs.String())
	}
	if hits() != 0 {
		t.Fatalf("the HTTP stop was attempted %d times under a restarting manager", hits())
	}
	if svc.stopCalls != 1 {
		t.Fatalf("manager stop calls = %d, want 1 (%v)", svc.stopCalls, svc.calls)
	}
}

func TestServeStopUsesHTTPWhenManagerDoesNotRestart(t *testing.T) {
	home := isolateInstallHome(t)
	port, hits := countingServer(t)
	writeServeConfig(t, home, port)
	svc := &fakeService{}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"stop"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("stop exit %d\n%s", code, errs.String())
	}
	if hits() == 0 {
		t.Fatal("the HTTP stop path was skipped for a manager that does not restart on exit")
	}
	if svc.stopCalls != 1 {
		t.Fatalf("manager stop calls = %d, want the fallback to still ask the manager", svc.stopCalls)
	}
}

// The diagnosis printed after install is the selected manager's own.
func TestInstallPrintsSelectedManagersWorkloadBlock(t *testing.T) {
	isolateInstallHome(t)
	svc := &fakeService{block: &dservice.WorkloadBlock{
		Code:    dservice.WorkloadBlockNoUserManager,
		Message: "the selected manager's diagnosis",
		Note:    "the selected manager's note",
	}}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"install"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("install exit %d\n%s\n%s", code, out.String(), errs.String())
	}
	for _, want := range []string{"the selected manager's diagnosis", "the selected manager's note"} {
		if !strings.Contains(errs.String(), want) {
			t.Fatalf("stderr = %q, want %q from the manager's own block", errs.String(), want)
		}
	}
}
