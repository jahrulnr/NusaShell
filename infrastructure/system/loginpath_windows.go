//go:build windows

package system

import (
	"os"

	"golang.org/x/sys/windows/registry"
)

// LoginPath is the PATH a new shell in this user's session would receive:
// the current machine and user registry values, with this process's entries
// appended for a foreground run whose environment did not come from the
// registry. A running service otherwise keeps the PATH snapshot from its own
// start, so an agent installed later remains invisible to detection and
// launch until the next service restart even though every new shell can
// already reach it.
func LoginPath() string {
	machine := registryEnvironmentValues(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`)
	user := registryEnvironmentValues(registry.CURRENT_USER, `Environment`)
	vars := windowsEnvironmentMap(os.Environ(), machine, user)
	return mergeWindowsPathLists(
		expandWindowsEnvVars(windowsRawEnvValue(machine, "Path"), vars),
		expandWindowsEnvVars(windowsRawEnvValue(user, "Path"), vars),
		os.Getenv("PATH"),
	)
}

// registryEnvironmentValues reads the string values of one Environment key.
// Non-string values are not expandable environment strings and are ignored.
func registryEnvironmentValues(root registry.Key, keyPath string) map[string]windowsEnvValue {
	key, err := registry.OpenKey(root, keyPath, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer key.Close()
	names, err := key.ReadValueNames(-1)
	if err != nil {
		return nil
	}
	out := make(map[string]windowsEnvValue, len(names))
	for _, name := range names {
		value, typ, err := key.GetStringValue(name)
		if err != nil {
			continue
		}
		out[name] = windowsEnvValue{value: value, expand: typ == registry.EXPAND_SZ}
	}
	return out
}

// LoginVars are the named variables as a new shell would receive them: an
// installer that ran a moment ago wrote them to the registry, not to this
// process.
func LoginVars(names ...string) map[string]string {
	machine := registryEnvironmentValues(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`)
	user := registryEnvironmentValues(registry.CURRENT_USER, `Environment`)
	vars := windowsEnvironmentMap(os.Environ(), machine, user)
	out := map[string]string{}
	for _, name := range names {
		if value := vars[name]; value != "" {
			out[name] = value
		}
	}
	return out
}
