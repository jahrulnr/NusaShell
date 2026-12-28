//go:build windows

package pty

import (
	"errors"
	"os"
)

// ErrUnsupported: pseudo-terminals for tool exec sessions are allocated on
// Unix only; the owner's terminal uses a ConPTY Console instead.
var ErrUnsupported = errors.New("terminals of this kind are unsupported on Windows")

func Open() (master, slave *os.File, err error) { return nil, nil, ErrUnsupported }

func Resize(*os.File, int, int) error { return ErrUnsupported }
