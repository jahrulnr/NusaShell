//go:build windows

package system

import (
	"errors"
	"fmt"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// WindowsWorkloadGroup owns a Job Object for the daemon's lifetime —
// the shared parent every workload enrolls in, carrying the CPU rate
// bound and the total memory cap all workloads share. The daemon itself
// is never assigned to the job.
type WindowsWorkloadGroup struct{ job windows.Handle }

// NewWindowsWorkloadGroup builds the shared job with the total memory
// limit and half the available CPU. Its non-inheritable handle keeps the
// group alive until the daemon exits.
func NewWindowsWorkloadGroup(memoryMax int64) (*WindowsWorkloadGroup, error) {
	if memoryMax <= 0 || int64(uintptr(memoryMax)) != memoryMax {
		return nil, fmt.Errorf("invalid Windows job memory limit: %d", memoryMax)
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("create workload CPU job: %w", err)
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{JobMemoryLimit: uintptr(memoryMax)}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_JOB_MEMORY
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("configure workload job lifetime and memory: %w", err)
	}
	// JOBOBJECT_CPU_RATE_CONTROL_INFORMATION uses 1/100 of a percent.
	const enableHardCap = 0x1 | 0x4
	rate := struct{ Flags, Rate uint32 }{enableHardCap, 5000}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectCpuRateControlInformation, uintptr(unsafe.Pointer(&rate)), uint32(unsafe.Sizeof(rate))); err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("set workload CPU rate: %w", err)
	}
	return &WindowsWorkloadGroup{job: job}, nil
}

// Start enrolls a suspended command in the shared CPU job and a private
// job that only carries KILL_ON_JOB_CLOSE — the memory limit lives on
// the shared parent, so the kernel bounds their total — then resumes it.
// start performs the launch itself, for a process os/exec cannot create:
// it must create the process suspended, with cmd's creation flags, and set
// cmd.Process. The returned stop function closes the private job, killing
// its descendants; the leader's exit also closes it, including when the
// caller is waiting on output pipes inherited by a child.
func (g *WindowsWorkloadGroup) Start(cmd *exec.Cmd, start func() error) (func(), error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("create workload process job: %w", err)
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
		return nil, fmt.Errorf("set workload process job lifetime: %w", err)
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
		assignErr = fmt.Errorf("open workload process: %w", err)
	} else {
		process := windows.Handle(proc)
		if err := windows.AssignProcessToJobObject(g.job, process); err != nil {
			assignErr = fmt.Errorf("assign workload CPU job: %w", err)
		} else if err := windows.AssignProcessToJobObject(job, process); err != nil {
			assignErr = fmt.Errorf("assign workload process job: %w", err)
		} else {
			assignErr = windows.DuplicateHandle(windows.CurrentProcess(), process, windows.CurrentProcess(), &wait, windows.SYNCHRONIZE, false, 0)
		}
		_ = windows.CloseHandle(process)
	}
	if assignErr == nil {
		assignErr = resumeWindowsWorkload(uint32(cmd.Process.Pid))
	}
	if assignErr != nil {
		stop()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if wait != 0 {
			_ = windows.CloseHandle(wait)
		}
		return nil, fmt.Errorf("start isolated Windows workload: %w", assignErr)
	}
	go func() {
		defer windows.CloseHandle(wait)
		_, _ = windows.WaitForSingleObject(wait, windows.INFINITE)
		stop()
	}()
	started = true
	return stop, nil
}

// A newly suspended workload has one primary thread. Refuse any ambiguous
// snapshot rather than resume a thread other than the expected one.
func resumeWindowsWorkload(pid uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("snapshot workload threads: %w", err)
	}
	defer windows.CloseHandle(snapshot)
	var ent windows.ThreadEntry32
	ent.Size = uint32(unsafe.Sizeof(ent))
	var threadID uint32
	for err := windows.Thread32First(snapshot, &ent); !errors.Is(err, windows.ERROR_NO_MORE_FILES); err = windows.Thread32Next(snapshot, &ent) {
		if err != nil {
			return fmt.Errorf("enumerate workload threads: %w", err)
		}
		if ent.OwnerProcessID != pid {
			continue
		}
		if threadID != 0 {
			return errors.New("suspended workload has multiple threads")
		}
		threadID = ent.ThreadID
	}
	if threadID == 0 {
		return errors.New("suspended workload has no primary thread")
	}
	thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME|windows.THREAD_QUERY_LIMITED_INFORMATION, false, threadID)
	if err != nil {
		return fmt.Errorf("open workload thread: %w", err)
	}
	defer windows.CloseHandle(thread)
	owner, _, callErr := getProcessIDOfThread.Call(uintptr(thread))
	if owner == 0 {
		return fmt.Errorf("read workload thread owner: %w", callErr)
	}
	if owner != uintptr(pid) {
		return errors.New("workload thread owner changed before resume")
	}
	count, err := windows.ResumeThread(thread)
	if err != nil {
		return fmt.Errorf("resume workload thread: %w", err)
	}
	if count != 1 {
		return fmt.Errorf("unexpected workload thread suspend count: %d", count)
	}
	return nil
}

var (
	globalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")
	getProcessIDOfThread = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessIdOfThread")
)

// WorkloadBlock answers no delegation diagnosis on Windows: the workload
// boundary is a Job Object, not systemd's controller delegation.
func WorkloadBlock() *dservice.WorkloadBlock { return nil }

// RunWorkloadExec is the own-cgroup boundary's helper, which exists only
// on linux: here the hidden `workload-exec` command refuses.
func RunWorkloadExec([]string) error {
	return errors.New("workload-exec is available on linux only")
}

// WindowsHostMemoryBytes returns total physical memory or zero on a failed probe.
func WindowsHostMemoryBytes() int64 {
	var status struct {
		Length, MemoryLoad           uint32
		TotalPhys, AvailPhys         uint64
		TotalPageFile, AvailPageFile uint64
		TotalVirtual, AvailVirtual   uint64
		AvailExtendedVirtual         uint64
	}
	status.Length = uint32(unsafe.Sizeof(status))
	ok, _, _ := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&status)))
	if ok == 0 {
		return 0
	}
	return int64(status.TotalPhys)
}
