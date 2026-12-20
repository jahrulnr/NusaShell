//go:build !windows

package toolchain

import "path/filepath"

// managerDirs is the Unix half of the version-manager directory list: a
// Root inside Home is honored only under one of these (ADR-0019 §7). The
// env-backed entries use the variable's value when it points inside Home.
func managerDirs(h Host) []string {
	env := func(key, def string) string {
		if h.Getenv != nil {
			if v := h.Getenv(key); v != "" {
				return v
			}
		}
		return def
	}
	inside := func(dir string) bool {
		return h.Home != "" && pathContains(h.Home, dir)
	}
	dirs := []string{
		filepath.Join(h.Home, ".local", "share", "uv", "python"),
		filepath.Join(h.Home, ".asdf", "installs"),
		filepath.Join(h.Home, "miniconda3"),
		filepath.Join(h.Home, "anaconda3"),
		filepath.Join(h.Home, "miniforge3"),
		filepath.Join(h.Home, ".local", "share", "fnm"),
		filepath.Join(h.Home, ".fnm"),
		filepath.Join(h.Home, ".volta", "tools"),
	}
	pyenv := env("PYENV_ROOT", filepath.Join(h.Home, ".pyenv"))
	if inside(pyenv) {
		dirs = append(dirs, pyenv)
	} else {
		dirs = append(dirs, filepath.Join(h.Home, ".pyenv"))
	}
	nvm := env("NVM_DIR", filepath.Join(h.Home, ".nvm"))
	if inside(nvm) {
		dirs = append(dirs, nvm)
	} else {
		dirs = append(dirs, filepath.Join(h.Home, ".nvm"))
	}
	fnm := env("FNM_DIR", filepath.Join(h.Home, ".local", "share", "fnm"))
	if inside(fnm) {
		dirs = append(dirs, fnm)
	}
	return dirs
}

// platformCandidates lists where Python and Node.js installs live on
// Linux and macOS, in ADR-0019 §7 order: the version managers first, then
// the system directories. Environment-backed roots use the variable when
// set.
func platformCandidates(h Host, name string) []candidate {
	env := func(key, def string) string {
		if h.Getenv != nil {
			if v := h.Getenv(key); v != "" {
				return v
			}
		}
		return def
	}
	switch name {
	case "python":
		return []candidate{
			{dir: filepath.Join(env("PYENV_ROOT", filepath.Join(h.Home, ".pyenv")), "versions", "*"), suf: "bin/python3"},
			{dir: filepath.Join(h.Home, ".local", "share", "uv", "python", "*"), suf: "bin/python3"},
			{dir: filepath.Join(h.Home, ".asdf", "installs", "python", "*"), suf: "bin/python3"},
			{exe: filepath.Join(h.Home, "miniconda3", "bin", "python3")},
			{exe: filepath.Join(h.Home, "anaconda3", "bin", "python3")},
			{exe: filepath.Join(h.Home, "miniforge3", "bin", "python3")},
			{exe: "/opt/homebrew/bin/python3"},
			{exe: "/usr/local/bin/python3"},
			{exe: "/usr/bin/python3"},
		}
	case "node":
		var c []candidate
		c = append(c, candidate{dir: filepath.Join(env("NVM_DIR", filepath.Join(h.Home, ".nvm")), "versions", "node", "*"), suf: "bin/node"})
		fnmSeen := map[string]bool{}
		for _, dir := range []string{
			env("FNM_DIR", ""),
			filepath.Join(h.Home, ".local", "share", "fnm"),
			filepath.Join(h.Home, ".fnm"),
		} {
			if dir == "" || fnmSeen[dir] {
				continue
			}
			fnmSeen[dir] = true
			c = append(c, candidate{dir: filepath.Join(dir, "node-versions", "*"), suf: "installation/bin/node"})
		}
		return append(c,
			candidate{dir: filepath.Join(h.Home, ".volta", "tools", "image", "node", "*"), suf: "bin/node"},
			candidate{dir: filepath.Join(h.Home, ".asdf", "installs", "nodejs", "*"), suf: "bin/node"},
			candidate{exe: "/opt/homebrew/bin/node"},
			candidate{exe: "/usr/local/bin/node"},
			candidate{exe: "/usr/bin/node"},
		)
	}
	return nil
}
