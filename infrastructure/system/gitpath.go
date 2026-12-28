package system

import "os/exec"

// LookPath uses the host PATH, with platform-specific Git discovery so a
// fresh installation can be used by the server that requested it.
func LookPath(name string) (string, error) {
	path, err := exec.LookPath(name)
	if name == "git" {
		return resolveGit(path, err)
	}
	return path, err
}
