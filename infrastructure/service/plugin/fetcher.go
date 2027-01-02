// Package serviceplugin materializes plugin sources. Git, npm, and tar work is
// delegated to the host binaries without a shell so arguments remain data.
package serviceplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// Fetcher fetches plugin sources. embedded is the marketplace compiled into
// the binary; builtin sources materialize from it without network or host
// tools.
type Fetcher struct {
	embedded fs.FS
	http     *http.Client
	catalogs []catalogReader
	hub      hub
}

func NewFetcher(embedded fs.FS) *Fetcher {
	// Every check of one catalog goes to one host, so its connections are kept.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = hermesChecks
	f := &Fetcher{embedded: embedded, http: &http.Client{Transport: transport, Timeout: 20 * time.Second}}
	f.catalogs = []catalogReader{f.hermesCatalog}
	return f
}

// Fetch materializes src. Path sources are returned in place; builtin sources
// are copied out of the embedded marketplace; git and npm sources are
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
	if src.Kind == enum.PluginSourceBuiltin {
		return f.fetchBuiltin(src)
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
	if src.Kind == enum.PluginSourceClawHub {
		dir, err = f.fetchClawHub(ctx, tmp, src)
		if err != nil {
			return fail(hubError(err))
		}
		return dir, "", cleanup, nil
	}
	git, err := system.LookPath("git")
	if err != nil {
		return fail(&dservice.GitUnavailable{Reason: dservice.GitMissingBinary, Detail: err.Error()})
	}
	checkout := filepath.Join(tmp, "repo")
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, git, args...)
		cmd.Env = append(system.LoginEnviron(os.Environ()), "GIT_TERMINAL_PROMPT=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			if args[0] == "-C" {
				args = args[2:]
			}
			return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if err := clone(run, src, checkout); err != nil {
		return fail(err)
	}
	cmd := exec.CommandContext(ctx, git, "-C", checkout, "rev-parse", "HEAD")
	cmd.Env = append(system.LoginEnviron(os.Environ()), "GIT_TERMINAL_PROMPT=0")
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

// clone checks src out at checkout with as little download as the server
// allows: one commit, and for a subdirectory only that directory's files. A
// full commit id is asked for by itself, which hosts such as GitHub answer; a
// short id, or a host that refuses, needs the whole history.
func clone(run func(args ...string) error, src valueobject.PluginSource, checkout string) error {
	sparse := func() error {
		if src.Subdir == "" {
			return nil
		}
		return run("-C", checkout, "sparse-checkout", "set", "--", filepath.ToSlash(filepath.Clean(filepath.FromSlash(src.Subdir))))
	}
	slim := []string{"--depth", "1"}
	if src.Subdir != "" {
		slim = append(slim, "--filter=blob:none")
	}
	if src.SHA == "" {
		args := append([]string{"clone", "--quiet", "--no-checkout"}, slim...)
		if src.Ref != "" {
			args = append(args, "--branch", src.Ref)
		}
		if err := run(append(args, "--", src.URL, checkout)...); err != nil {
			return err
		}
		if err := sparse(); err != nil {
			return err
		}
		return run("-C", checkout, "checkout", "--quiet")
	}
	if src.Pinned() {
		err := run("init", "--quiet", checkout)
		if err == nil {
			err = run("-C", checkout, "remote", "add", "--", "origin", src.URL)
		}
		if err == nil {
			err = run(append(append([]string{"-C", checkout, "fetch", "--quiet"}, slim...), "origin", src.SHA)...)
		}
		if err == nil {
			err = sparse()
		}
		if err == nil {
			err = run("-C", checkout, "checkout", "--quiet", "--detach", src.SHA)
		}
		if err == nil {
			return nil
		}
		if err := os.RemoveAll(checkout); err != nil {
			return err
		}
	}
	args := []string{"clone", "--quiet"}
	if src.Ref != "" {
		args = append(args, "--branch", src.Ref)
	}
	if err := run(append(args, "--", src.URL, checkout)...); err != nil {
		return err
	}
	return run("-C", checkout, "checkout", "--quiet", "--detach", src.SHA)
}

// fetchBuiltin copies one package folder out of the embedded marketplace into
// a fresh temporary directory. There is no revision: the package ships with
// the binary, so its manifest version is the identity.
func (f *Fetcher) fetchBuiltin(src valueobject.PluginSource) (dir, revision string, cleanup func(), err error) {
	if f.embedded == nil {
		return "", "", func() {}, fmt.Errorf("builtin plugin %s has no embedded marketplace in this build", src.Path)
	}
	sub, err := fs.Sub(f.embedded, src.Path)
	if err != nil {
		return "", "", func() {}, fmt.Errorf("builtin plugin %s: %w", src.Path, err)
	}
	if _, err := fs.Stat(sub, "."); err != nil {
		return "", "", func() {}, fmt.Errorf("builtin plugin %s is not in the embedded marketplace", src.Path)
	}
	tmp, err := os.MkdirTemp("", "nusashell-plugin-builtin-")
	if err != nil {
		return "", "", func() {}, err
	}
	cleanup = func() { _ = os.RemoveAll(tmp) }
	fail := func(err error) (string, string, func(), error) {
		cleanup()
		return "", "", func() {}, err
	}
	err = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(tmp, filepath.FromSlash(p))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		body, err := fs.ReadFile(sub, p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, body, 0o644)
	})
	if err != nil {
		return fail(fmt.Errorf("builtin plugin %s: %w", src.Path, err))
	}
	return tmp, "", cleanup, nil
}

func fetchNPM(ctx context.Context, tmp string, src valueobject.PluginSource) (string, error) {
	npm, err := system.LookPath("npm")
	if err != nil {
		return "", fmt.Errorf("npm was not found on the login PATH: %w", err)
	}
	pack := exec.CommandContext(ctx, npm, "pack", src.Package+"@"+src.Version, "--json")
	pack.Dir = tmp
	pack.Env = append(system.LoginEnviron(os.Environ()), "npm_config_update_notifier=false")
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
	tar, err := system.LookPath("tar")
	if err != nil {
		return "", fmt.Errorf("tar was not found on the login PATH: %w", err)
	}
	untar := exec.CommandContext(ctx, tar, "-xzf", filepath.Join(tmp, filepath.Base(packed[0].Filename)), "-C", dir, "--strip-components=1", "--no-same-owner")
	untar.Env = system.LoginEnviron(os.Environ())
	if out, err := untar.CombinedOutput(); err != nil {
		return "", fmt.Errorf("unpack %s@%s: %w: %s", src.Package, src.Version, err, strings.TrimSpace(string(out)))
	}
	return dir, nil
}
