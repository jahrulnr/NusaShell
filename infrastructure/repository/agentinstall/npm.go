// Package agentinstall recognizes how an agent CLI was installed on the
// host. It matches the layouts package managers produce for the ACP
// agents NusaShell supports and reports the recognized npm global layout
// behind a command path — layout recognition, not proof of who created
// it. Every check is read-only: no package manager runs, no network is
// touched, and nothing on disk changes.
package agentinstall

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// NPM recognizes npm's global-install layout. It is an
// repository.AgentInstallations.
type NPM struct{}

var _ drepo.AgentInstallations = NPM{}

// npmGlobalPackages maps the executable name npm links into
// <prefix>/bin to the scoped package that provides it.
var npmGlobalPackages = map[string]string{
	"claude-agent-acp": "@agentclientprotocol/claude-agent-acp",
	"codex-acp":        "@agentclientprotocol/codex-acp",
}

// Inspect reports whether command matches the bin symlink of npm's
// global-install layout for a recognized ACP agent package. found is true
// only for an absolute path of the shape <prefix>/bin/<package> that is a
// symlink
// to a regular file inside <prefix>/lib/node_modules/@agentclientprotocol/
// <package>, where package.json declares the exact scoped name, a nonempty
// version, and a bin entry for that executable which resolves to the same
// file. Anything else — a copy, a project-local node_modules, a relative
// path, a symlink escaping the package, missing files, invalid metadata —
// is unknown, not an error; only other filesystem failures return one.
//
// A recognized layout is not proof npm created it, and not a safety
// verdict: whether the resolved executable may be replaced is a later
// chapter's decision.
func (NPM) Inspect(command string) (drepo.AgentInstallation, bool, error) {
	var none drepo.AgentInstallation
	// npm's global bin layout is a Unix convention; Windows installs shim
	// through cmd/ps1 wrappers this inspector does not recognize.
	if runtime.GOOS == "windows" {
		return none, false, nil
	}
	command = filepath.Clean(command)
	if !filepath.IsAbs(command) {
		return none, false, nil
	}
	// The command must have the shape <prefix>/bin/<package>: a
	// recognized executable name sitting directly in a bin directory.
	exe := filepath.Base(command)
	pkgName, ok := npmGlobalPackages[exe]
	if !ok || filepath.Base(filepath.Dir(command)) != "bin" {
		return none, false, nil
	}
	binDir := filepath.Dir(command)
	prefix := filepath.Dir(binDir)
	packageDir := filepath.Join(prefix, "lib", "node_modules", "@agentclientprotocol", exe)

	info, err := os.Lstat(command)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return none, false, nil
	case err != nil:
		return none, false, err
	case info.Mode()&os.ModeSymlink == 0:
		return none, false, nil
	}
	link, err := os.Readlink(command)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return none, false, nil
	case err != nil:
		return none, false, err
	}
	target := link
	if !filepath.IsAbs(target) {
		target = filepath.Join(binDir, target)
	}
	target = filepath.Clean(target)
	if !within(packageDir, target) {
		return none, false, nil
	}
	resolved, err := filepath.EvalSymlinks(target)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return none, false, nil
	case err != nil:
		return none, false, err
	}
	st, err := os.Stat(resolved)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return none, false, nil
	case err != nil:
		return none, false, err
	case !st.Mode().IsRegular():
		return none, false, nil
	}
	// The file must stay inside the package once every symlink is
	// resolved; a bin entry that escapes is not npm's file.
	realPkgDir, err := filepath.EvalSymlinks(packageDir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return none, false, nil
	case err != nil:
		return none, false, err
	case !within(realPkgDir, resolved):
		return none, false, nil
	}
	raw, err := os.ReadFile(filepath.Join(packageDir, "package.json"))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return none, false, nil
	case err != nil:
		return none, false, err
	}
	var doc struct {
		Name    string          `json:"name"`
		Version string          `json:"version"`
		Bin     json.RawMessage `json:"bin"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return none, false, nil
	}
	if doc.Name != pkgName || strings.TrimSpace(doc.Version) == "" {
		return none, false, nil
	}
	// npm accepts "bin" as a string — shorthand for a map keyed by the
	// package's unscoped name, which is exe here — or as a name→path map.
	var entry string
	var single string
	if err := json.Unmarshal(doc.Bin, &single); err == nil {
		entry = single
	} else {
		var byName map[string]string
		if err := json.Unmarshal(doc.Bin, &byName); err != nil {
			return none, false, nil
		}
		entry = byName[exe]
	}
	if strings.TrimSpace(entry) == "" {
		return none, false, nil
	}
	want, err := filepath.EvalSymlinks(filepath.Join(packageDir, entry))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return none, false, nil
	case err != nil:
		return none, false, err
	}
	if want != resolved {
		return none, false, nil
	}
	return drepo.AgentInstallation{
		Package:    doc.Name,
		Version:    doc.Version,
		Prefix:     prefix,
		Executable: resolved,
	}, true, nil
}

// within reports whether p lies strictly inside dir.
func within(dir, p string) bool {
	return strings.HasPrefix(p, dir+string(filepath.Separator))
}
