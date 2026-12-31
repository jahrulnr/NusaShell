package system

import (
	"slices"
	"sort"
	"strings"
)

// MergeEnv overlays configured variables on an environment. PATH spellings
// are canonicalized because Windows environment names are case-insensitive
// and os.Environ commonly contains "Path" rather than "PATH"; without one
// canonical entry a configured PATH can reach the child beside an inherited
// spelling with platform-dependent precedence. Configured PATH variants are
// overlaid in sorted order, so duplicate spellings resolve deterministically.
func MergeEnv(environ []string, extra map[string]string) []string {
	env := make([]string, 0, len(environ)+len(extra))
	path := ""
	hasPath := false
	for _, entry := range environ {
		name, value, _ := strings.Cut(entry, "=")
		if strings.EqualFold(name, "PATH") {
			if !hasPath {
				path, hasPath = value, true
			}
			continue
		}
		env = append(env, entry)
	}
	keys := make([]string, 0, len(extra))
	for key := range extra {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if strings.EqualFold(key, "PATH") {
			path, hasPath = extra[key], true
			continue
		}
		env = append(env, key+"="+extra[key])
	}
	if hasPath {
		env = append(env, "PATH="+path)
	}
	return env
}

// LoginEnviron is environ with the login PATH reconstructed at call time.
// Other variables pass through unchanged, so a caller may still overlay its
// own configuration afterwards.
func LoginEnviron(environ []string) []string {
	return MergeEnv(environ, map[string]string{"PATH": LoginPath()})
}

// PathInEnv answers the effective PATH entry in env. Later entries win, the
// same order os/exec environment overlays use.
func PathInEnv(env []string) string {
	return envValue(env, "PATH")
}

func envValue(env []string, name string) string {
	for _, e := range slices.Backward(env) {
		key, value, _ := strings.Cut(e, "=")
		if strings.EqualFold(key, name) {
			return value
		}
	}
	return ""
}

// LookPathInEnv resolves file against the PATH carried by env rather than
// the server's process PATH. This must happen in the parent because
// exec.Command resolves a bare name before the child environment is applied.
func LookPathInEnv(file string, env []string) (string, error) {
	return LookPathIn(file, PathInEnv(env), envValue(env, "PATHEXT"))
}
