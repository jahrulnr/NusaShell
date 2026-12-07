//go:build windows

// Command nusashellw starts nusashell without a console window. It is the
// action of the Windows logon task. Linked as a GUI program (-H=windowsgui),
// it gets no console; it starts the nusashell.exe beside it with
// CREATE_NO_WINDOW, so the server — and every console program the server
// starts — shares one console that has no window, and there is no window to
// close. It waits and exits with the server's code, so Task Scheduler's
// restart-on-failure sees a failed server. The launcher owns a
// kill-on-close job object holding itself, so the server — and everything
// the server starts — ends with the launcher, however the launcher ends.
package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// exitNoServer is the code when nusashell.exe beside the launcher cannot be
// started at all — distinct from any code the server itself returns.
const exitNoServer = 127

func main() {
	self, err := os.Executable()
	if err != nil {
		os.Exit(exitNoServer)
	}
	// The launcher and everything it starts share one job that dies with
	// the launcher. Task Scheduler's /End kills the launcher, and without
	// this the server it started could outlive it and keep the port —
	// /End does not reliably reach a grandchild. The handle is never
	// closed: the kernel closes it when this process ends, however it
	// ends, and closing it terminates the job. The handle is not
	// inheritable, so the server cannot keep the job alive.
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		os.Exit(exitNoServer)
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		os.Exit(exitNoServer)
	}
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		os.Exit(exitNoServer)
	}
	cmd := exec.Command(filepath.Join(filepath.Dir(self), "nusashell.exe"), os.Args[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	if err := cmd.Run(); err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			os.Exit(exit.ExitCode())
		}
		os.Exit(exitNoServer)
	}
}
