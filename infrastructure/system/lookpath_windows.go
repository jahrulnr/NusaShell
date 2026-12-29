//go:build windows

package system

import "os/exec"

// LookPathIn searches file through an explicit PATH value using this
// platform's executable rules.
func LookPathIn(file, pathValue, pathExt string) (string, error) {
	path, err := WindowsLookPathIn(file, pathValue, pathExt)
	if err != nil {
		return "", &exec.Error{Name: file, Err: err}
	}
	return path, nil
}
