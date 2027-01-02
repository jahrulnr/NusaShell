package reporemoteworkspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/pkg/sftp"
)

// SSHConn is a live SSH connection.
type SSHConn interface {
	SFTP() (*sftp.Client, error)
	Home() string
	Windows() bool
	RealPath(name string) (string, error)
	Output(ctx context.Context, script string, stdin io.Reader) ([]byte, error)
}

// OverSSH is an SSH connection with its files over SFTP.
func OverSSH(conn SSHConn) Connection { return sshConnection{conn} }

type sshConnection struct{ SSHConn }

func (c sshConnection) Files() (Files, error) {
	client, err := c.SFTP()
	if err != nil {
		return nil, err
	}
	return sftpFiles{client}, nil
}

type sftpFiles struct{ c *sftp.Client }

// plain reads SFTP's bare failure, which is all a server says about a path
// that goes through a file, so a climb can go past it.
func plain(err error) error {
	if e, ok := errors.AsType[*sftp.StatusError](err); ok && e.FxCode() == sftp.ErrSSHFxFailure {
		return fmt.Errorf("%w: %w", ErrNotDir, err)
	}
	return err
}

func (f sftpFiles) Stat(name string) (fs.FileInfo, error) {
	info, err := f.c.Stat(name)
	return info, plain(err)
}

func (f sftpFiles) Lstat(name string) (fs.FileInfo, error) {
	info, err := f.c.Lstat(name)
	return info, plain(err)
}

func (f sftpFiles) ReadDir(name string) ([]fs.FileInfo, error) { return f.c.ReadDir(name) }

func (f sftpFiles) Open(name string) (io.ReadCloser, error) { return f.c.Open(name) }

func (f sftpFiles) Create(name string, mode fs.FileMode, setMode bool) (io.WriteCloser, error) {
	file, err := f.c.Create(name)
	if err != nil {
		return nil, err
	}
	if setMode {
		if err := file.Chmod(mode); err != nil {
			_ = file.Close()
			return nil, err
		}
	}
	return sftpFile{file}, nil
}

func (f sftpFiles) Mkdir(name string, mode fs.FileMode) error {
	if err := f.c.Mkdir(name); err != nil {
		return err
	}
	return f.c.Chmod(name, mode)
}

// sftpFile sends a large write in several requests at a time.
type sftpFile struct{ *sftp.File }

func (f sftpFile) Write(p []byte) (int, error) {
	n, err := f.File.ReadFrom(bytes.NewReader(p))
	return int(n), err
}
