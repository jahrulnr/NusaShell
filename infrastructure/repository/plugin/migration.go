package repoplugin

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/repository/filemigration"
)

// FileMigrationSteps is the plugin cache's owed file steps. Versions are one
// sequence across every store, so wire.go appends these after the
// conversation store's and the leaderboard cache's.
func FileMigrationSteps() []filemigration.Step {
	return []filemigration.Step{
		{Version: 9, Name: "plugin_script_modes", Apply: migrateScriptModes},
	}
}

// migrateScriptModes gives the executable bit back to the installed scripts
// that lost it (ADR-0023 §9): installs before the fix wrote every file 0600,
// so a hook script a plugin ships could not start. Every regular file under
// plugins/cache whose first two bytes are "#!" gets its owner's execute bit.
// Symlinks are never followed and no content is touched — nothing needs a
// copy — so the backup is the list of the files changed, written to
// backupDir/plugin-script-modes.txt. Rerunning the step finds nothing left to
// change; a missing cache folder is nothing to do and an unreadable file is
// logged and skipped.
func migrateScriptModes(ctx context.Context, storageDir, backupDir string) error {
	root := filepath.Join(storageDir, "plugins", "cache")
	if _, err := os.Stat(root); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var changed []string
	var walk func(dir string) error
	walk = func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			slog.Warn("plugin script mode migration could not read a folder", "dir", dir, "error", err)
			return nil
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			info, err := os.Lstat(path)
			if err != nil {
				slog.Warn("plugin script mode migration could not read a file", "path", path, "error", err)
				continue
			}
			switch {
			case info.Mode()&os.ModeSymlink != 0:
				// A symlink is never followed and never chmodded: it would
				// change whatever it points at.
				continue
			case info.IsDir():
				if err := walk(path); err != nil {
					return err
				}
			case info.Mode().IsRegular():
				if info.Mode().Perm()&0o100 != 0 {
					continue
				}
				shebang, err := startsWithShebang(path)
				if err != nil {
					slog.Warn("plugin script mode migration skipped an unreadable file", "path", path, "error", err)
					continue
				}
				if !shebang {
					continue
				}
				if err := os.Chmod(path, info.Mode().Perm()|0o100); err != nil {
					slog.Warn("plugin script mode migration could not mark a script executable", "path", path, "error", err)
					continue
				}
				rel, relErr := filepath.Rel(storageDir, path)
				if relErr != nil {
					rel = path
				}
				changed = append(changed, filepath.ToSlash(rel))
			}
		}
		return nil
	}
	if err := walk(root); err != nil {
		return err
	}
	if len(changed) == 0 {
		return nil
	}
	sort.Strings(changed)
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(backupDir, "plugin-script-modes.txt"), []byte(strings.Join(changed, "\n")+"\n"), 0o600)
}

// startsWithShebang reports whether the file's first two bytes are "#!".
func startsWithShebang(path string) (bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer file.Close()
	var head [2]byte
	n, err := io.ReadFull(file, head[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return false, err
	}
	return n == 2 && head[0] == '#' && head[1] == '!', nil
}
