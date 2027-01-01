package system

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// bundleSwap is the sequence that puts a staged Desktop archive in place of
// the installed app bundle: unpack beside it, quit a running app, swap the
// bundles, reopen. Its fields are seams — the platform file wires the real
// commands and waits, tests wire fakes.
type bundleSwap struct {
	unpack func(zipPath, dir string) error
	// running answers an error when it cannot tell, which is never the same
	// as "not running": the swap would pull the bundle from under the app.
	running  func() (bool, error)
	quit     func()
	kill     func()
	open     func() error
	poll     time.Duration
	quitWait time.Duration
	killWait time.Duration
}

// replace installs the app bundle inside zipPath at appPath. The old bundle
// is removed only once the new one is in place; a failure before the swap
// leaves the installed app as it was.
func (s bundleSwap) replace(zipPath, appPath string) error {
	parent := filepath.Dir(appPath)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, ".nusashell-desktop-update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := s.unpack(zipPath, tmp); err != nil {
		return fmt.Errorf("unpack the Desktop archive: %w", err)
	}
	fresh := filepath.Join(tmp, filepath.Base(appPath))
	if info, err := os.Stat(fresh); err != nil || !info.IsDir() {
		return fmt.Errorf("the Desktop archive has no %s", filepath.Base(appPath))
	}
	wasRunning, err := s.running()
	if err != nil {
		return fmt.Errorf("NusaShell Desktop was not replaced, because it may be running: %w", err)
	}
	if wasRunning {
		s.quit()
		gone, err := s.waitExit(s.quitWait)
		if err == nil && !gone {
			s.kill()
			gone, err = s.waitExit(s.killWait)
		}
		if err != nil {
			return fmt.Errorf("NusaShell Desktop was not replaced, because it may still be running: %w", err)
		}
		if !gone {
			return errors.New("NusaShell Desktop did not quit, so it was not replaced")
		}
	}
	old := appPath + ".old"
	if err := os.RemoveAll(old); err != nil {
		return err
	}
	if _, err := os.Stat(appPath); err == nil {
		if err := os.Rename(appPath, old); err != nil {
			return fmt.Errorf("move the old Desktop aside: %w", err)
		}
	}
	if err := os.Rename(fresh, appPath); err != nil {
		if _, statErr := os.Stat(old); statErr == nil {
			_ = os.Rename(old, appPath)
		}
		return fmt.Errorf("put the new Desktop in place: %w", err)
	}
	if err := os.RemoveAll(old); err != nil {
		return err
	}
	if wasRunning {
		if err := s.open(); err != nil {
			return fmt.Errorf("installed the new Desktop, but reopening it failed: %w", err)
		}
	}
	return nil
}

// waitExit polls running every poll until the app is gone or wait passes.
func (s bundleSwap) waitExit(wait time.Duration) (gone bool, err error) {
	deadline := time.Now().Add(wait)
	for {
		running, err := s.running()
		if err != nil || !running {
			return err == nil, err
		}
		if !time.Now().Before(deadline) {
			return false, nil
		}
		time.Sleep(s.poll)
	}
}
