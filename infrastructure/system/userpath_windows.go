//go:build windows

package system

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// userPathPlace names what AddUserPath and RemoveUserPath change on Windows.
const userPathPlace = "your account's environment variables"

// userEnvironmentKey holds the user's environment variables.
const userEnvironmentKey = `Environment`

var sendMessageTimeout = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")

// AddUserPath makes new terminals of this user find the programs in dir: it
// puts dir last in the user's own PATH, in the registry, unless it is there
// already. Every other entry keeps its exact text, %NAME% references
// included. It returns what it changed, for a message.
func AddUserPath(dir string) ([]string, error) {
	if strings.ContainsAny(dir, `;%"`) {
		return nil, fmt.Errorf("%s cannot be written in PATH", dir)
	}
	return editUserPath(userEnvironmentKey, func(list string, vars map[string]string) string {
		if windowsPathHas(list, dir, vars) {
			return list
		}
		return windowsPathWith(list, dir)
	})
}

// RemoveUserPath takes dir out of the user's own PATH again.
func RemoveUserPath(dir string) ([]string, error) {
	return editUserPath(userEnvironmentKey, func(list string, vars map[string]string) string {
		return windowsPathWithout(list, dir, vars)
	})
}

// editUserPath rewrites the Path value of one Environment key under the
// current user and tells running programs, so a terminal opened next has it.
// A Path that is not text is an error and stays as it is.
func editUserPath(keyPath string, edit func(list string, vars map[string]string) string) ([]string, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, keyPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return nil, fmt.Errorf("open the user environment: %w", err)
	}
	defer key.Close()
	list, kind, err := key.GetStringValue("Path")
	if errors.Is(err, registry.ErrNotExist) {
		kind = registry.EXPAND_SZ
	} else if err != nil {
		return nil, fmt.Errorf("read the user PATH: %w", err)
	}
	next := edit(list, windowsEnvironmentMap(os.Environ(), nil, nil))
	if next == list {
		return nil, nil
	}
	switch {
	case next == "":
		err = key.DeleteValue("Path")
	case kind == registry.SZ:
		err = key.SetStringValue("Path", next)
	default:
		err = key.SetExpandStringValue("Path", next)
	}
	if err != nil {
		return nil, fmt.Errorf("write the user PATH: %w", err)
	}
	const (
		hwndBroadcast   = 0xffff
		wmSettingChange = 0x001a
		smtoAbortIfHung = 0x0002
	)
	// Explorer reads the environment again on this message. Without it the
	// change would wait for the next sign-in. No answer is not a failure.
	if name, err := windows.UTF16PtrFromString("Environment"); err == nil {
		_, _, _ = sendMessageTimeout.Call(hwndBroadcast, wmSettingChange, 0,
			uintptr(unsafe.Pointer(name)), smtoAbortIfHung, 2000, 0)
	}
	return []string{userPathPlace}, nil
}
