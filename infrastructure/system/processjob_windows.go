//go:build windows

package system

import (
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// StartProcessJob launches cmd suspended inside a private Job Object that
// only carries KILL_ON_JOB_CLOSE — the descendant lifecycle a local
// command keeps without the shared workload boundary: no CPU rate, no
// memory cap, no probe. start performs the launch itself, for a process
// os/exec cannot create: it must create the process suspended, with
// cmd's creation flags, and set cmd.Process. The job is assigned before
// the process resumes, so no descendant can escape it; the returned
// stop closes the job — the leader's exit closes it through the watcher
// — and is safe to call more than once.
func StartProcessJob(cmd *exec.Cmd, start func() error) (func(), error) {
	return startWindowsJob(cmd, start, 0)
}

// startWindowsJob is StartProcessJob with an optional shared job the
// process is enrolled in first — the workload group's CPU/memory parent.
func startWindowsJob(cmd *exec.Cmd, start func() error, shared windows.Handle) (func(), error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("create process job: %w", err)
	}
	stop := sync.OnceFunc(func() { _ = windows.CloseHandle(job) })
	started := false
	defer func() {
		if !started {
			stop()
		}
	}()
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return nil, fmt.Errorf("set process job lifetime: %w", err)
	}
	var attr syscall.SysProcAttr
	if cmd.SysProcAttr != nil {
		attr = *cmd.SysProcAttr
	}
	attr.CreationFlags |= windows.CREATE_SUSPENDED
	cmd.SysProcAttr = &attr
	if err := start(); err != nil {
		return nil, err
	}

	// os/exec retains the process handle but closes the primary thread handle.
	// Pin the real process handle for enrollment and duplicate a wait-only one
	// so the watcher remains valid even if cmd.Wait returns first. The handle
	// inside cmd.Process is not always up to the job calls: a ConPTY child is
	// started through os.FindProcess, whose SYNCHRONIZE|QUERY_INFORMATION
	// handle can neither assign a job nor be duplicated for the watcher. The
	// child's creator still holds its process handle — Console keeps the
	// CreateProcess handle until the process ends, os/exec until Wait — so
	// the pid cannot be recycled; open our own with the rights enrollment
	// needs.
	proc, err := windows.OpenProcess(windows.PROCESS_ALL_ACCESS, false, uint32(cmd.Process.Pid))
	var wait windows.Handle
	var assignErr error
	if err != nil {
		assignErr = fmt.Errorf("open process: %w", err)
	} else {
		process := windows.Handle(proc)
		if shared != 0 {
			if err := windows.AssignProcessToJobObject(shared, process); err != nil {
				assignErr = fmt.Errorf("assign shared job: %w", err)
			}
		}
		if assignErr == nil {
			if err := windows.AssignProcessToJobObject(job, process); err != nil {
				assignErr = fmt.Errorf("assign process job: %w", err)
			} else {
				assignErr = windows.DuplicateHandle(windows.CurrentProcess(), process, windows.CurrentProcess(), &wait, windows.SYNCHRONIZE, false, 0)
			}
		}
		_ = windows.CloseHandle(process)
	}
	if assignErr == nil {
		assignErr = resumeSuspendedProcess(uint32(cmd.Process.Pid))
	}
	if assignErr != nil {
		stop()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if wait != 0 {
			_ = windows.CloseHandle(wait)
		}
		return nil, fmt.Errorf("start job-object process: %w", assignErr)
	}
	go func() {
		defer windows.CloseHandle(wait)
		_, _ = windows.WaitForSingleObject(wait, windows.INFINITE)
		stop()
	}()
	started = true
	return stop, nil
}

// A newly suspended process has one primary thread. Refuse any ambiguous
// snapshot rather than resume a thread other than the expected one.
func resumeSuspendedProcess(pid uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("snapshot process threads: %w", err)
	}
	defer windows.CloseHandle(snapshot)
	var ent windows.ThreadEntry32
	ent.Size = uint32(unsafe.Sizeof(ent))
	var threadID uint32
	for err := windows.Thread32First(snapshot, &ent); !errors.Is(err, windows.ERROR_NO_MORE_FILES); err = windows.Thread32Next(snapshot, &ent) {
		if err != nil {
			return fmt.Errorf("enumerate process threads: %w", err)
		}
		if ent.OwnerProcessID != pid {
			continue
		}
		if threadID != 0 {
			return errors.New("suspended process has multiple threads")
		}
		threadID = ent.ThreadID
	}
	if threadID == 0 {
		return errors.New("suspended process has no primary thread")
	}
	thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME|windows.THREAD_QUERY_LIMITED_INFORMATION, false, threadID)
	if err != nil {
		return fmt.Errorf("open process thread: %w", err)
	}
	defer windows.CloseHandle(thread)
	owner, _, callErr := getProcessIDOfThread.Call(uintptr(thread))
	if owner == 0 {
		return fmt.Errorf("read process thread owner: %w", callErr)
	}
	if owner != uintptr(pid) {
		return errors.New("process thread owner changed before resume")
	}
	count, err := windows.ResumeThread(thread)
	if err != nil {
		return fmt.Errorf("resume process thread: %w", err)
	}
	if count != 1 {
		return fmt.Errorf("unexpected process thread suspend count: %d", count)
	}
	return nil
}

var getProcessIDOfThread = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessIdOfThread")
