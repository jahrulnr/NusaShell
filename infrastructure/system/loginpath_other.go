//go:build !windows

package system

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// LoginPath is the PATH a fresh user service or shell should be able to use,
// reconstructed at call time rather than copied from this process. A service
// keeps the environment it started with, while nvm and environment.d can both
// change underneath it. The process PATH remains one input — a foreground run
// or an existing unit may carry user entries — but it is sanitized, expanded,
// and merged instead of being trusted as the whole answer.
func LoginPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	return loginPath(home, os.Getenv("XDG_CONFIG_HOME"), os.Environ())
}

func loginPath(home, xdgConfig string, environ []string) string {
	return loginPathIn(home, xdgConfig, environ, unixEnvironmentDDirs)
}

// unixEnvironmentDDirs are the system directories an environment.d file is
// read from, least to most privileged. The user directory is appended per call.
var unixEnvironmentDDirs = []string{
	"/usr/lib/environment.d",
	"/usr/local/lib/environment.d",
	"/run/environment.d",
	"/etc/environment.d",
}

// loginPathIn is loginPath with the system environment.d directories given, so
// a test can state them instead of reading whatever this host has.
func loginPathIn(home, xdgConfig string, environ []string, envDirs []string) string {
	vars := unixEnvironmentMap(environ)
	if home != "" && vars["HOME"] == "" {
		vars["HOME"] = home
	}
	envd := unixEnvironmentDValues(envDirs, home, xdgConfig, vars)
	lists := []string{envd["PATH"]}
	if home != "" {
		lists = append(lists, strings.Join([]string{
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, "bin"),
			filepath.Join(home, "go", "bin"),
			filepath.Join(home, ".local", "go", "bin"),
			filepath.Join(home, ".cargo", "bin"),
			filepath.Join(home, ".bun", "bin"),
			filepath.Join(home, ".opencode", "bin"),
		}, ":"))
		if node := nodeDirIn(home); node != "" {
			lists = append(lists, node)
		}
	}
	lists = append(lists, platformPathLists(runtime.GOOS)...)
	lists = append(lists,
		vars["PATH"],
		"/usr/local/bin:/usr/bin:/bin:/usr/local/sbin:/usr/sbin:/sbin:/snap/bin",
	)
	return joinUnixPathLists(home, lists...)
}

// platformPathLists are the entries only a platform's own login environment
// provides. A macOS service gets launchd's bare PATH, so Homebrew's Apple
// silicon prefix and the path_helper files (/etc/paths and /etc/paths.d/*)
// are added here.
func platformPathLists(goos string) []string {
	if goos != "darwin" {
		return nil
	}
	return append([]string{"/opt/homebrew/bin:/opt/homebrew/sbin"}, pathFileLists("/etc/paths", "/etc/paths.d")...)
}

// pathFileLists reads a path_helper file and every file in its .d directory,
// one PATH list per file, in directory order. Blank lines and # comments are
// skipped.
func pathFileLists(file, dir string) []string {
	files := []string{file}
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	var out []string
	for _, name := range files {
		raw, err := os.ReadFile(name)
		if err != nil {
			continue
		}
		var entries []string
		for line := range strings.SplitSeq(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "#") {
				entries = append(entries, line)
			}
		}
		out = append(out, strings.Join(entries, ":"))
	}
	return out
}

// unixEnvironmentDValues evaluates environment.d assignments in filename
// order. Directory precedence follows systemd: /etc beats /run, which beats
// /usr/local/lib, which beats /usr/lib; the user directory beats them all.
func unixEnvironmentDValues(systemDirs []string, home, xdgConfig string, vars map[string]string) map[string]string {
	dirs := append([]string{}, systemDirs...)
	userDir := xdgConfig
	if userDir == "" && home != "" {
		userDir = filepath.Join(home, ".config")
	}
	if userDir != "" {
		dirs = append(dirs, filepath.Join(userDir, "environment.d"))
	}
	files := map[string]string{}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasSuffix(name, ".conf") {
				files[name] = filepath.Join(dir, name)
			}
		}
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make(map[string]string, len(vars))
	expansion := maps.Clone(vars)
	for _, name := range names {
		raw, err := os.ReadFile(files[name])
		if err != nil {
			continue
		}
		for line := range strings.SplitSeq(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			key, value, ok := strings.Cut(line, "=")
			if !ok || !validUnixEnvName(key) {
				continue
			}
			out[key] = expandUnixEnvironmentDValue(value, expansion)
			expansion[key] = out[key]
		}
	}
	return out
}

func unixEnvironmentMap(environ []string) map[string]string {
	out := make(map[string]string, len(environ))
	for _, entry := range environ {
		key, value, _ := strings.Cut(entry, "=")
		if key != "" {
			out[key] = value
		}
	}
	return out
}

func validUnixEnvName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

// expandUnixEnvironmentDValue implements the environment.d expansion forms:
// $NAME, ${NAME}, ${NAME:-default}, and ${NAME:+alternate}. It is not shell
// expansion; other characters remain literal.
func expandUnixEnvironmentDValue(value string, vars map[string]string) string {
	var b strings.Builder
	for i := 0; i < len(value); {
		if value[i] != '$' {
			b.WriteByte(value[i])
			i++
			continue
		}
		if i+1 >= len(value) {
			b.WriteByte(value[i])
			break
		}
		if value[i+1] == '{' {
			end := strings.IndexByte(value[i+2:], '}')
			if end < 0 {
				b.WriteString(value[i:])
				break
			}
			body := value[i+2 : i+2+end]
			name, op, operand := body, "", ""
			if before, after, ok := strings.Cut(body, ":-"); ok {
				name, op, operand = before, ":-", after
			} else if before, after, ok := strings.Cut(body, ":+"); ok {
				name, op, operand = before, ":+", after
			}
			if !validUnixEnvName(name) {
				b.WriteString(value[i : i+3+end])
			} else {
				current := vars[name]
				switch op {
				case ":-":
					if current == "" {
						current = operand
					}
				case ":+":
					if current != "" {
						current = operand
					} else {
						current = ""
					}
				}
				b.WriteString(current)
			}
			i += end + 3
			continue
		}
		j := i + 1
		for j < len(value) && (value[j] == '_' || value[j] >= 'A' && value[j] <= 'Z' || value[j] >= 'a' && value[j] <= 'z' || j > i+1 && value[j] >= '0' && value[j] <= '9') {
			j++
		}
		if j == i+1 {
			b.WriteByte(value[i])
			i++
			continue
		}
		b.WriteString(vars[value[i+1:j]])
		i = j
	}
	return b.String()
}

// joinUnixPathLists merges colon-separated PATH lists, expanding a user's
// own leading tilde and dropping duplicates. A literal ~/. entry in a frozen
// service environment is otherwise a dead entry because exec never performs
// shell tilde expansion. Entries that resolve to the process working
// directory are dropped: a service cwd is not a login-shell PATH component.
func joinUnixPathLists(home string, lists ...string) string {
	seen := map[string]bool{}
	cwd := unixCurrentWorkDir()
	var out []string
	for _, list := range lists {
		for entry := range strings.SplitSeq(list, ":") {
			if entry == "" {
				continue
			}
			if home != "" {
				if entry == "~" {
					entry = home
				} else if strings.HasPrefix(entry, "~/") {
					entry = filepath.Join(home, entry[2:])
				}
			}
			entry = filepath.Clean(entry)
			if unixPathIsCurrentWorkDir(entry, cwd) {
				continue
			}
			if seen[entry] {
				continue
			}
			seen[entry] = true
			out = append(out, entry)
		}
	}
	return strings.Join(out, ":")
}

// LoginVars are the named variables as a new shell would receive them. Only
// Windows keeps those apart from this process's environment.
func LoginVars(names ...string) map[string]string {
	out := map[string]string{}
	for _, name := range names {
		if value := os.Getenv(name); value != "" {
			out[name] = value
		}
	}
	return out
}
