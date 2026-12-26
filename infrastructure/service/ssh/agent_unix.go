//go:build !windows

package ssh

import (
	"errors"
	"io"
	"net"
	"os"
)

// dialAgent opens the ssh-agent the environment names.
func dialAgent() (io.ReadWriteCloser, error) {
	path := os.Getenv("SSH_AUTH_SOCK")
	if path == "" {
		return nil, errors.New("no ssh-agent")
	}
	return net.DialTimeout("unix", path, dialTimeout)
}
