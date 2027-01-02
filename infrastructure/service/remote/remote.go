// Package remote is what a command on another machine looks like, whether
// SSH or Docker carries it.
package remote

import (
	"context"
	"errors"
	"io"
	"time"
)

var (
	// ErrConnectionLost ends a command whose connection dropped: nobody
	// knows whether it is still running.
	ErrConnectionLost = errors.New("the connection was lost; the command may still be running on the other machine")
	// ErrStopUnconfirmed ends a command whose stop could not be confirmed:
	// the signal path itself failed.
	ErrStopUnconfirmed = errors.New("the remote process could not be confirmed stopped")
)

// Command is one process to start.
type Command struct {
	Script string
	// Dir is the working directory: absolute, "~", or under "~/"; "" is
	// the home directory.
	Dir string
	// Stdin feeds the process; nil reads end of file at once. A TTY command
	// is written to through Process.Write instead.
	Stdin io.Reader
	TTY   bool
	// Env adds variables to the process's environment.
	Env map[string]string
}

// Exit is how a process ended. Err means nobody knows: the connection was
// lost, or the process was killed here.
type Exit struct {
	Code   int
	Signal string
	Err    error
}

// Process is one running command. Read drains its merged output, Write
// types into a TTY command.
type Process interface {
	io.ReadWriter
	// Drain copies the output to w until the process has ended, and its
	// output with it, and answers how it ended.
	Drain(w io.Writer) Exit
	// Wait blocks until the process has ended.
	Wait() Exit
	// Interrupt sends Ctrl-C.
	Interrupt() error
	// Kill ends the process group and lets go of the stream, confirmed or
	// not.
	Kill()
	// Stop ends the process group and answers whether that is confirmed.
	// When it is not, the process is left alone for another try.
	Stop() error
}

// Starter starts a command on one machine.
type Starter func(ctx context.Context, cmd Command) (Process, error)

// DrainWait is how long output may keep coming once the command itself has
// exited: a child it left behind can hold the stream open.
const DrainWait = 2 * time.Second

// Drain is the copy loop behind Process.Drain. wait answers how the process
// ended, hangUp closes its stream, and drop closes what carries the stream,
// for a machine that does not answer the hang-up.
func Drain(r io.Reader, w io.Writer, wait func() Exit, hangUp, drop func()) Exit {
	copied := make(chan struct{})
	moved := make(chan struct{}, 1)
	go func() {
		defer close(copied)
		buf := make([]byte, 32<<10)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				_, _ = w.Write(buf[:n])
				select {
				case moved <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	exit := wait()
	// A confirmed exit may keep streaming — a child it left behind can
	// hold the stream open — so output still arriving earns another
	// quiet window. An end nobody confirmed gets an absolute bound:
	// output flowing does not extend it.
	confirmed := exit.Err == nil
	quiet := time.NewTimer(DrainWait)
	defer quiet.Stop()
	for {
		select {
		case <-copied:
			return exit
		case <-moved:
			if confirmed {
				quiet.Reset(DrainWait)
			}
			continue
		case <-quiet.C:
		}
		break
	}
	// The close frees the reader once the other side answers it.
	hangUp()
	select {
	case <-copied:
		return exit
	case <-time.After(DrainWait):
	}
	// One that never answers the close gets its carrier closed. That is
	// what finishes the reader, so it is waited for rather than abandoned.
	drop()
	<-copied
	return exit
}
