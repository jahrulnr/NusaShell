package system

import "os"

// LookPath uses the login PATH reconstructed at call time, with
// platform-specific Git discovery so a fresh installation can be used by the
// server that requested it.
func LookPath(name string) (string, error) {
	path, err := LookPathIn(name, LoginPath(), os.Getenv("PATHEXT"))
	if name == "git" {
		return resolveGit(path, err)
	}
	return path, err
}
