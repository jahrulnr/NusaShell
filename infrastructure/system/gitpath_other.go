//go:build !windows && !darwin

package system

func resolveGit(path string, err error) (string, error) { return path, err }
