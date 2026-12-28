//go:build windows

package pty

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ErrNoConsole: this Windows has no pseudo consoles.
var ErrNoConsole = errors.New("the terminal needs Windows 10 version 1809 or newer")

// Console is a Windows pseudo console (ConPTY) and the owner's end of its
// two pipes.
type Console struct {
	pc     windows.Handle
	in     *os.File
	out    *os.File
	once   sync.Once
	pcOn   sync.Once
	mu     sync.Mutex
	closed bool
}

// createPseudoConsoleProc is resolved lazily: x/sys's generated binding
// panics when the procedure is missing, which is exactly the Windows that
// needs ErrNoConsole instead.
var createPseudoConsoleProc = windows.NewLazySystemDLL("kernel32.dll").NewProc("CreatePseudoConsole")

// NewConsole allocates a pseudo console at cols x rows.
func NewConsole(cols, rows int) (*Console, error) {
	if err := createPseudoConsoleProc.Find(); err != nil {
		return nil, ErrNoConsole
	}
	// The pipes are not inheritable: the console server takes its ends at
	// CreatePseudoConsole, and nothing else may inherit ours.
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{}))}
	var inRead, inWrite, outRead, outWrite windows.Handle
	cleanup := func() {
		for _, h := range []windows.Handle{inRead, inWrite, outRead, outWrite} {
			if h != 0 {
				_ = windows.CloseHandle(h)
			}
		}
	}
	if err := windows.CreatePipe(&inRead, &inWrite, &sa, 0); err != nil {
		return nil, err
	}
	if err := windows.CreatePipe(&outRead, &outWrite, &sa, 0); err != nil {
		cleanup()
		return nil, err
	}
	var pc windows.Handle
	if err := windows.CreatePseudoConsole(consoleCoord(cols, rows), inRead, outWrite, 0, &pc); err != nil {
		cleanup()
		return nil, err
	}
	// The console's ends stay open inside the pseudo console's server; our
	// copies would keep the output pipe from ever ending.
	_ = windows.CloseHandle(inRead)
	_ = windows.CloseHandle(outWrite)
	return &Console{
		pc:  pc,
		in:  os.NewFile(uintptr(inWrite), "nusashell-console-in"),
		out: os.NewFile(uintptr(outRead), "nusashell-console-out"),
	}, nil
}

// Start launches cmd on the console and sets cmd.Process, so cmd.Wait works
// as after cmd.Start. os/exec cannot attach a pseudo console itself.
func (c *Console) Start(cmd *exec.Cmd) error {
	if cmd.Err != nil {
		return cmd.Err
	}
	cmdLine := ""
	if cmd.SysProcAttr != nil {
		cmdLine = cmd.SysProcAttr.CmdLine
	}
	if cmdLine == "" {
		cmdLine = windows.ComposeCommandLine(cmd.Args)
	}
	env := cmd.Environ()
	envBlock := make([]uint16, 0, len(env)*8)
	for _, kv := range env {
		u, err := windows.UTF16FromString(kv)
		if err != nil {
			return err
		}
		envBlock = append(envBlock, u...)
	}
	// UTF16FromString ends each entry with NUL; the block ends with an
	// empty string — one more NUL, or two when env is empty.
	envBlock = append(envBlock, 0)
	if len(env) == 0 {
		envBlock = append(envBlock, 0)
	}
	attr, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return fmt.Errorf("pseudo console attribute list: %w", err)
	}
	defer attr.Delete()
	// The attribute value is the console handle itself, not its address.
	if err := attr.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&c.pc)), unsafe.Sizeof(c.pc)); err != nil {
		return fmt.Errorf("pseudo console attribute: %w", err)
	}
	siEx := &windows.StartupInfoEx{}
	siEx.StartupInfo.Cb = uint32(unsafe.Sizeof(*siEx))
	// STARTF_USESTDHANDLES with the zero handles keeps a server whose own
	// output is redirected from leaking those handles into the shell.
	siEx.StartupInfo.Flags = windows.STARTF_USESTDHANDLES
	siEx.ProcThreadAttributeList = attr.List()
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT)
	if cmd.SysProcAttr != nil {
		flags |= cmd.SysProcAttr.CreationFlags
	}
	var appName *uint16
	if cmd.Path != "" {
		if appName, err = windows.UTF16PtrFromString(cmd.Path); err != nil {
			return err
		}
	}
	linePtr, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		return err
	}
	var dirPtr *uint16
	if cmd.Dir != "" {
		if dirPtr, err = windows.UTF16PtrFromString(cmd.Dir); err != nil {
			return err
		}
	}
	var pi windows.ProcessInformation
	err = windows.CreateProcess(appName, linePtr, nil, nil, false, flags,
		(*uint16)(unsafe.Pointer(&envBlock[0])), dirPtr,
		(*windows.StartupInfo)(unsafe.Pointer(siEx)), &pi)
	if err != nil {
		return err
	}
	_ = windows.CloseHandle(pi.Thread)
	// FindProcess opens its own handle; it must run while ours is still
	// open so the pid cannot be reused in between.
	proc, err := os.FindProcess(int(pi.ProcessId))
	if err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Process)
		return err
	}
	cmd.Process = proc
	// The process handle signals on exit; closing the pseudo console then
	// lets the remaining output drain before reads end.
	go func() {
		_, _ = windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		_ = windows.CloseHandle(pi.Process)
		c.closePC()
	}()
	return nil
}

// Read reads what the shell printed.
func (c *Console) Read(p []byte) (int, error) { return c.out.Read(p) }

// Write sends the owner's keystrokes to the shell.
func (c *Console) Write(p []byte) (int, error) { return c.in.Write(p) }

// Resize sets the console's size; the shell gets a resize event. It
// refuses once the console is closed, so a viewer resizing as the shell
// exits never resizes freed memory.
func (c *Console) Resize(cols, rows int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return os.ErrClosed
	}
	return windows.ResizePseudoConsole(c.pc, consoleCoord(cols, rows))
}

// Close ends the console: once, safe to call more than once and while a
// Read is blocked. The pseudo console starts closing first in the
// background — closing the output file can wait for a Read blocked on it,
// and that Read ends only when the console's side of the pipe closes.
// Then the input pipe, the output pipe, and the console close itself are
// awaited, in that order.
func (c *Console) Close() error {
	c.once.Do(func() {
		done := make(chan struct{})
		go func() {
			c.closePC()
			close(done)
		}()
		_ = c.in.Close()
		_ = c.out.Close()
		<-done
	})
	return nil
}

func (c *Console) closePC() {
	c.pcOn.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		windows.ClosePseudoConsole(c.pc)
	})
}

func consoleCoord(cols, rows int) windows.Coord {
	return windows.Coord{X: int16(clampDim(cols)), Y: int16(clampDim(rows))}
}

func clampDim(n int) int {
	if n < 1 {
		return 1
	}
	if n > 32767 {
		return 32767
	}
	return n
}
