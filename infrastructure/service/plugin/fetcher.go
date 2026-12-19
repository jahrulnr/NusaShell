// Package serviceplugin materializes plugin sources. Git, npm, and tar work is
// delegated to the host binaries without a shell so arguments remain data.
package serviceplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Fetcher fetches plugin sources.
type Fetcher struct{}

func NewFetcher() *Fetcher { return &Fetcher{} }

// Fetch materializes src. Path sources are returned in place; git and npm sources are
// materialized into a fresh temporary directory whose cleanup removes it.
func (f *Fetcher) Fetch(ctx context.Context, src valueobject.PluginSource) (dir, revision string, cleanup func(), err error) {
	if err := src.Validate(); err != nil {
		return "", "", func() {}, err
	}
	if src.Kind == enum.PluginSourcePath {
		dir = filepath.Clean(src.Path)
		if src.Subdir != "" {
			dir = filepath.Join(dir, filepath.FromSlash(src.Subdir))
		}
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			if err == nil {
				err = fmt.Errorf("%s is not a directory", dir)
			}
			return "", "", func() {}, err
		}
		return dir, "", func() {}, nil
	}
	tmp, err := os.MkdirTemp("", "nusashell-plugin-fetch-")
	if err != nil {
		return "", "", func() {}, err
	}
	cleanup = func() { _ = os.RemoveAll(tmp) }
	fail := func(err error) (string, string, func(), error) {
		cleanup()
		return "", "", func() {}, err
	}
	if src.Kind == enum.PluginSourceNPM {
		dir, err = fetchNPM(ctx, tmp, src)
		if err != nil {
			return fail(err)
		}
		return dir, "", cleanup, nil
	}
	checkout := filepath.Join(tmp, "repo")
	args := []string{"clone", "--quiet"}
	if src.SHA == "" {
		args = append(args, "--depth", "1")
	}
	if src.Ref != "" {
		args = append(args, "--branch", src.Ref)
	}
	args = append(args, src.URL, checkout)
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fail(fmt.Errorf("git clone: %w: %s", err, strings.TrimSpace(string(out))))
	}
	if src.SHA != "" {
		cmd = exec.CommandContext(ctx, "git", "-C", checkout, "checkout", "--quiet", "--detach", src.SHA)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			return fail(fmt.Errorf("git checkout %s: %w: %s", src.SHA, err, strings.TrimSpace(string(out))))
		}
	}
	cmd = exec.CommandContext(ctx, "git", "-C", checkout, "rev-parse", "HEAD")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	if err != nil {
		return fail(fmt.Errorf("git rev-parse HEAD: %w", err))
	}
	revision = strings.TrimSpace(string(out))
	dir = checkout
	if src.Subdir != "" {
		dir = filepath.Join(checkout, filepath.FromSlash(src.Subdir))
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		if err == nil {
			err = fmt.Errorf("subdir %s is not a directory", src.Subdir)
		}
		return fail(err)
	}
	return dir, revision, cleanup, nil
}

func fetchNPM(ctx context.Context, tmp string, src valueobject.PluginSource) (string, error) {
	pack := exec.CommandContext(ctx, "npm", "pack", src.Package+"@"+src.Version, "--json")
	pack.Dir = tmp
	pack.Env = append(os.Environ(), "npm_config_update_notifier=false")
	var stdout, stderr bytes.Buffer
	pack.Stdout, pack.Stderr = &stdout, &stderr
	if err := pack.Run(); err != nil {
		return "", fmt.Errorf("npm pack %s@%s: %w: %s", src.Package, src.Version, err, strings.TrimSpace(stderr.String()))
	}
	var packed []struct {
		Filename string `json:"filename"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &packed); err != nil || len(packed) != 1 || packed[0].Filename == "" {
		return "", fmt.Errorf("npm pack %s@%s printed no tarball", src.Package, src.Version)
	}
	dir := filepath.Join(tmp, filepath.Base(src.Package))
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", err
	}
	untar := exec.CommandContext(ctx, "tar", "-xzf", filepath.Join(tmp, filepath.Base(packed[0].Filename)), "-C", dir, "--strip-components=1", "--no-same-owner")
	if out, err := untar.CombinedOutput(); err != nil {
		return "", fmt.Errorf("unpack %s@%s: %w: %s", src.Package, src.Version, err, strings.TrimSpace(string(out)))
	}
	return dir, nil
}
