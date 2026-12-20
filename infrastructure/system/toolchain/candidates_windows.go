//go:build windows

package toolchain

import (
	"path/filepath"
	"sort"

	"golang.org/x/sys/windows/registry"
)

// platformCandidates lists where Python and Node.js installs live on
// Windows, in ADR-0019 §7 order: the PEP 514 and Node.js registry keys
// first, then the per-user and machine directories.
func platformCandidates(h Host, name string) []candidate {
	switch name {
	case "python":
		var c []candidate
		c = append(c, pythonRegistry(h)...)
		localAppData := envOf(h, "LOCALAPPDATA")
		programFiles := envOf(h, "ProgramFiles")
		systemDrive := envOf(h, "SystemDrive")
		c = append(c,
			candidate{dir: filepath.Join(localAppData, "Programs", "Python", "Python3*"), suf: "python.exe"},
			candidate{dir: filepath.Join(programFiles, "Python3*"), suf: "python.exe"},
			candidate{dir: systemDrive + `\Python3*`, suf: "python.exe"},
			candidate{exe: filepath.Join(h.Home, "miniconda3", "python.exe")},
			candidate{exe: filepath.Join(h.Home, "anaconda3", "python.exe")},
			candidate{exe: filepath.Join(h.Home, "miniforge3", "python.exe")},
			candidate{dir: filepath.Join(h.Home, ".pyenv", "pyenv-win", "versions", "*"), suf: "python.exe"},
		)
		return c
	case "node":
		var c []candidate
		c = append(c, nodeRegistry(h)...)
		appData := envOf(h, "APPDATA")
		localAppData := envOf(h, "LOCALAPPDATA")
		if v := envOf(h, "NVM_SYMLINK"); v != "" {
			c = append(c, candidate{exe: filepath.Join(v, "node.exe")})
		}
		if v := envOf(h, "NVM_HOME"); v != "" {
			c = append(c, candidate{dir: filepath.Join(v, "v*"), suf: "node.exe"})
		}
		return append(c,
			candidate{exe: filepath.Join(envOf(h, "ProgramFiles"), "nodejs", "node.exe")},
			candidate{dir: filepath.Join(appData, "fnm", "node-versions", "*"), suf: filepath.Join("installation", "node.exe")},
			candidate{dir: filepath.Join(localAppData, "Volta", "tools", "image", "node", "*"), suf: "node.exe"},
		)
	}
	return nil
}

func envOf(h Host, key string) string {
	if h.Getenv == nil {
		return ""
	}
	return h.Getenv(key)
}

// pythonRegistry reads the PEP 514 keys — Software\Python\PythonCore\
// <tag>\InstallPath under the current user, then the machine — newest
// tag first, preferring each key's ExecutablePath value (ADR-0019 §7).
func pythonRegistry(h Host) []candidate {
	var c []candidate
	for _, root := range []struct {
		hive registry.Key
		path string
	}{
		{registry.CURRENT_USER, `Software\Python\PythonCore`},
		{registry.LOCAL_MACHINE, `SOFTWARE\Python\PythonCore`},
	} {
		core, err := registry.OpenKey(root.hive, root.path, registry.READ)
		if err != nil {
			continue
		}
		tags, err := core.ReadSubKeyNames(-1)
		core.Close()
		if err != nil {
			continue
		}
		sort.Slice(tags, func(i, j int) bool { return compareVersions(tags[i], tags[j]) > 0 })
		for _, tag := range tags {
			key, err := registry.OpenKey(root.hive, root.path+`\`+tag+`\InstallPath`, registry.READ)
			if err != nil {
				continue
			}
			dir, _, dirErr := key.GetStringValue("")
			exe, _, exeErr := key.GetStringValue("ExecutablePath")
			key.Close()
			switch {
			case exeErr == nil && exe != "":
				c = append(c, candidate{exe: exe})
			case dirErr == nil && dir != "":
				c = append(c, candidate{exe: filepath.Join(dir, "python.exe")})
			}
		}
	}
	return c
}

// nodeRegistry reads the Node.js InstallPath value under the current user,
// then the machine (ADR-0019 §7).
func nodeRegistry(h Host) []candidate {
	var c []candidate
	for _, root := range []struct {
		hive registry.Key
		path string
	}{
		{registry.CURRENT_USER, `Software\Node.js`},
		{registry.LOCAL_MACHINE, `SOFTWARE\Node.js`},
	} {
		key, err := registry.OpenKey(root.hive, root.path, registry.READ)
		if err != nil {
			continue
		}
		dir, _, err := key.GetStringValue("InstallPath")
		key.Close()
		if err == nil && dir != "" {
			c = append(c, candidate{exe: filepath.Join(dir, "node.exe")})
		}
	}
	return c
}

// managerDirs is the Windows half of the version-manager directory list:
// the per-user install locations plus NVM_HOME and NVM_SYMLINK when they
// point inside Home (ADR-0019 §7).
func managerDirs(h Host) []string {
	var dirs []string
	add := func(dir string) {
		if filepath.IsAbs(dir) {
			dirs = append(dirs, dir)
		}
	}
	add(filepath.Join(envOf(h, "LOCALAPPDATA"), "Programs", "Python"))
	add(filepath.Join(h.Home, "miniconda3"))
	add(filepath.Join(h.Home, "anaconda3"))
	add(filepath.Join(h.Home, "miniforge3"))
	add(filepath.Join(h.Home, ".pyenv", "pyenv-win", "versions"))
	add(filepath.Join(envOf(h, "APPDATA"), "fnm", "node-versions"))
	add(filepath.Join(envOf(h, "LOCALAPPDATA"), "Volta", "tools"))
	for _, key := range []string{"NVM_HOME", "NVM_SYMLINK"} {
		if v := envOf(h, key); v != "" && pathContains(h.Home, v) {
			dirs = append(dirs, v)
		}
	}
	return dirs
}
