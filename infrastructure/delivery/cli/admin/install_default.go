//go:build !windows

package admin

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// installedBinHint is where install puts the binary, for help text.
const installedBinHint = "~/.local/bin/" + CLIName

func userBinPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Abs(filepath.Join(home, ".local", "bin", CLIName))
}

func userConfigPath() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Abs(filepath.Join(dir, "nusashell", "config.json"))
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Abs(filepath.Join(home, ".config", "nusashell", "config.json"))
}

// userShareDir is the XDG data root the data dir and the desktop
// integration share — ~/.local/share unless XDG_DATA_HOME moves it.
func userShareDir() (string, error) {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return filepath.Abs(dir)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Abs(filepath.Join(home, ".local", "share"))
}

func userDataDir() (string, error) {
	share, err := userShareDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(share, "nusashell"), nil
}

// sessionPathLine is the shell line that reaches the installed binary in the
// current terminal.
func sessionPathLine(dir string) string {
	return fmt.Sprintf("export PATH=%q", "$PATH:"+dir)
}

// pathAdvice is the line a user adds to a shell startup file when install
// could not — the same one that works in the current terminal.
func pathAdvice(dir string) string { return sessionPathLine(dir) }

// pathInUse reports whether programs other than NusaShell's live in the
// install dir: ~/.local/bin is shared by every tool that installs for one
// user.
func pathInUse(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) > 0
}

// samePath compares PATH entries — case-sensitive where filesystems are.
func samePath(a, b string) bool { return a == b }

// serviceExec is the CLI itself off Windows — the launcher exists only to
// keep consoles windowless there.
func serviceExec(bin string) string { return bin }

// launcherSource names no launcher off Windows: the service runs the CLI.
func launcherSource(bin string) (src, dest string, err error) { return "", "", nil }

// prepareBinaryInstall is a no-op where a running binary keeps its old
// inode through a rename — only Windows needs the image freed first.
func prepareBinaryInstall(system.Service, string, io.Writer) error {
	return nil
}

// serviceEnv is the environment the unit bakes in. PATH is deliberately
// absent outside Windows: freezing the installer's shell PATH also freezes
// dead tilde entries and pre-install version-manager state, while agent
// launch and detection reconstruct the login PATH at call time. systemd's
// own default PATH remains available for service children that are not
// agent processes.
func serviceEnv(home, configPath string) map[string]string {
	return map[string]string{"CONFIG_PATH": configPath, EnvManaged: "1"}
}

func removeInstalledBinary(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !fi.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a regular file; left in place", path)
	}
	if err := os.Remove(path); err != nil {
		return false, err
	}
	return true, nil
}
