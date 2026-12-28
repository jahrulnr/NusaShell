package system

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func resolveGit(path string, err error) (string, error) {
	if err == nil && path != "/usr/bin/git" {
		return path, nil
	}
	if err == nil {
		// macOS ships a git shim even without the developer tools. Check the
		// selected developer directory without running the shim's installer UI.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		dir, e := exec.CommandContext(ctx, "/usr/bin/xcode-select", "-p").Output()
		if e == nil {
			if p, e := exec.LookPath(filepath.Join(strings.TrimSpace(string(dir)), "usr/bin/git")); e == nil {
				return p, nil
			}
		}
		err = &exec.Error{Name: "git", Err: exec.ErrNotFound}
	}
	for _, p := range []string{"/opt/homebrew/bin/git", "/usr/local/bin/git"} {
		if st, e := os.Stat(p); e == nil && st.Mode().IsRegular() && st.Mode()&0111 != 0 {
			return p, nil
		}
	}
	return "", err
}
