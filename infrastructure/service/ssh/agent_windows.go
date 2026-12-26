//go:build windows

package ssh

import (
	"io"
	"os"
)

// dialAgent opens Windows' OpenSSH agent, which listens on a named pipe.
func dialAgent() (io.ReadWriteCloser, error) {
	return os.OpenFile(`\\.\pipe\openssh-ssh-agent`, os.O_RDWR, 0)
}
