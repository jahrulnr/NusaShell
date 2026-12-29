package browser

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// OpenWindow runs a profile's browser in a visible window with no automation
// attached, so the owner can sign in by hand: Google refuses sign-ins from
// automated browsers. It blocks until the window closes. The flags match the
// ones the server's launch uses for the same profile, so cookies stored here
// decrypt in the server's sessions. The caller holds the storage lease
// exclusively, so the server cannot run while the window is open.
func (m *Manager) OpenWindow(profile string, stdout io.Writer) error {
	if m.opts.ProfileDir == "" {
		return apperror.New(503, "no browser profile folder is configured", nil)
	}
	settings := m.settings(profile)
	if err := settings.Validate(); err != nil {
		return apperror.New(400, "profile "+profile+": "+err.Error(), err)
	}
	configured, source := m.opts.ExecPath, "browser.exec"
	if settings.Exec != "" {
		configured, source = settings.Exec, "profile "+profile+" exec"
	}
	path, _, err := resolveExec(configured, source, m.opts.InstallDir)
	if err != nil {
		return err
	}
	dir := filepath.Join(m.opts.ProfileDir, profile)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return apperror.New(503, "the browser profile folder could not be created", err)
	}
	// A stale lock from a crashed run is cleared; a live browser holding the
	// profile is never touched, and the window would only hand off to it.
	m.reapOrphan(dir, profile)
	if _, err := os.Lstat(filepath.Join(dir, "SingletonLock")); err == nil {
		return apperror.New(409, "profile "+profile+" is open in a browser that is still running; close that window first", nil)
	}
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return apperror.New(503, "a sign-in window needs a display (DISPLAY/WAYLAND_DISPLAY unset)", nil)
	}
	args := []string{
		"--user-data-dir=" + dir,
		"--no-first-run",
		"--no-default-browser-check",
		// The same keyring choice as the server's launch: cookies encrypted
		// under another store would not decrypt in its sessions.
		"--password-store=basic",
		"--use-mock-keychain",
	}
	if settings.Locale != "" {
		args = append(args, "--lang="+settings.Locale)
	}
	args = append(args, settings.Args...)
	if runtime.GOOS == "linux" && (os.Geteuid() == 0 || prootLike()) {
		args = append(args, "--no-sandbox")
	}
	cmd := exec.Command(path, args...)
	cmd.Env = system.LoginEnviron(os.Environ())
	if err := cmd.Start(); err != nil {
		return apperror.New(503, fmt.Sprintf("the browser %s did not start: %v", path, err), err)
	}
	fmt.Fprintf(stdout, "Opened profile %s in %s. Sign in, then close the window.\n", profile, path)
	if err := cmd.Wait(); err != nil {
		return apperror.New(503, "the browser window ended with an error", err)
	}
	return nil
}
