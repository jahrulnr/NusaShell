//go:build darwin

package system

import (
	"errors"
	"fmt"
	"os/exec"
	"time"
)

// ReplaceAppBundle installs the app bundle inside zipPath at appPath: it
// unpacks the archive beside appPath, quits the running app (bundleID) and
// waits for it to exit, swaps the new bundle in, and reopens it when it was
// running. The old bundle is removed only once the new one is in place; a
// failure before the swap leaves the installed app as it was.
func ReplaceAppBundle(zipPath, appPath, bundleID string) error {
	return bundleSwap{
		unpack: func(zipPath, dir string) error {
			out, err := exec.Command("ditto", "-x", "-k", zipPath, dir).CombinedOutput()
			if err != nil {
				return fmt.Errorf("ditto -x -k %s %s: %w: %s", zipPath, dir, err, out)
			}
			return nil
		},
		running: func() (bool, error) {
			// pgrep exits 1 when nothing matches; anything else is pgrep
			// itself failing.
			err := exec.Command("pgrep", "-f", appPath+"/Contents/MacOS/").Run()
			if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 {
				return false, nil
			}
			if err != nil {
				return false, fmt.Errorf("pgrep: %w", err)
			}
			return true, nil
		},
		quit: func() {
			_ = exec.Command("osascript", "-e", `quit app id "`+bundleID+`"`).Run()
		},
		kill: func() {
			_ = exec.Command("pkill", "-f", appPath+"/Contents/MacOS/").Run()
		},
		open: func() error {
			return exec.Command("open", appPath).Run()
		},
		poll:     250 * time.Millisecond,
		quitWait: 15 * time.Second,
		killWait: 5 * time.Second,
	}.replace(zipPath, appPath)
}
