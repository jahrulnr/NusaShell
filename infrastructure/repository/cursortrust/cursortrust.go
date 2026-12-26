// Package cursortrust writes the workspace-trust marker the Cursor agent CLI
// reads before ACP session/open calls.
//
// Storage shape: files and folders the record is — one marker file per
// trusted folder under the Cursor data directory.
package cursortrust

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

var slugNonAlnum = regexp.MustCompile(`[^0-9A-Za-z]+`)

type local struct {
	dataDir func() string
}

// New returns the host filesystem implementation.
func New() drepo.AgentWorkspaceTrust { return local{dataDir: cursorDataDir} }

// WithDataDir returns an implementation that stores markers under dir instead
// of the live Cursor data directory. Tests only.
func WithDataDir(dir string) drepo.AgentWorkspaceTrust {
	return local{dataDir: func() string { return dir }}
}

func (l local) Ensure(ctx context.Context, agentCommand, agentResolved, workspaceDir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !IsCursorAgent(agentCommand, agentResolved) {
		return nil
	}
	_, err := Write(l.dataDir(), workspaceDir)
	return err
}

// IsCursorAgent reports whether command names the Cursor agent CLI, including
// a generic launcher that resolves to cursor-agent.
func IsCursorAgent(command, resolved string) bool {
	if cliBase(command) == "cursor-agent" {
		return true
	}
	path := strings.TrimSpace(resolved)
	if path == "" {
		path = command
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	return cliBase(path) == "cursor-agent"
}

func cliBase(command string) string {
	base := filepath.Base(command)
	for _, suffix := range []string{".exe", ".cmd", ".bat"} {
		base = strings.TrimSuffix(base, suffix)
	}
	return base
}

// Slug maps an absolute workspace path to Cursor's projects folder name.
func Slug(absPath string) string {
	s := slugNonAlnum.ReplaceAllString(absPath, "-")
	return strings.Trim(s, "-")
}

// Write records Cursor's workspace-trust marker for workspaceDir when needed.
// It returns the marker path and an error; ErrRefused marks a deliberate no-op.
var ErrRefused = errors.New("workspace trust marker refused")

func Write(dataRoot, workspaceDir string) (markerPath string, err error) {
	if strings.TrimSpace(workspaceDir) == "" {
		return "", fmt.Errorf("%w: empty path", ErrRefused)
	}
	real, err := filepath.EvalSymlinks(workspaceDir)
	if err != nil {
		return "", err
	}
	real, err = filepath.Abs(real)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: not a directory", ErrRefused)
	}
	if isFilesystemRoot(real) {
		return "", fmt.Errorf("%w: filesystem root", ErrRefused)
	}
	slug := Slug(real)
	projectDir := filepath.Join(dataRoot, "projects", slug)
	markerPath = filepath.Join(projectDir, ".workspace-trusted")
	if fi, err := os.Lstat(markerPath); err == nil {
		if fi.Mode()&fs.ModeSymlink != 0 {
			return markerPath, fmt.Errorf("%w: marker is a symlink", ErrRefused)
		}
		return markerPath, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return markerPath, err
	}
	if err := os.MkdirAll(projectDir, 0o700); err != nil {
		return markerPath, err
	}
	payload := trustFile{
		TrustedAt:     time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		WorkspacePath: real,
		TrustMethod:   "cli-flag",
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return markerPath, err
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(projectDir, ".workspace-trusted-*")
	if err != nil {
		return markerPath, err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return markerPath, err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return markerPath, err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return markerPath, err
	}
	if err := os.Rename(tmpPath, markerPath); err != nil {
		os.Remove(tmpPath)
		return markerPath, err
	}
	return markerPath, nil
}

type trustFile struct {
	TrustedAt     string `json:"trustedAt"`
	WorkspacePath string `json:"workspacePath"`
	TrustMethod   string `json:"trustMethod"`
}

func cursorDataDir() string {
	if d := strings.TrimSpace(os.Getenv("CURSOR_DATA_DIR")); d != "" {
		return d
	}
	home := ""
	if runtime.GOOS == "windows" {
		home = os.Getenv("USERPROFILE")
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return filepath.Join(home, ".cursor")
}

func isFilesystemRoot(path string) bool {
	path = filepath.Clean(path)
	if path == string(filepath.Separator) {
		return true
	}
	if vol := filepath.VolumeName(path); vol != "" {
		rest := strings.TrimPrefix(path, vol)
		rest = strings.Trim(rest, string(filepath.Separator))
		return rest == ""
	}
	return false
}
