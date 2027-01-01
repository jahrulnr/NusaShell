//go:build windows

package system

import (
	"errors"
	"fmt"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"os/exec"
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
	return startWindowsJob(cmd, start, g.job)
}

var globalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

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
	total, _ := windowsMemory()
	return total
}

// AvailableMemoryBytes returns the physical memory programs can take right
// now, or zero on a failed probe.
func AvailableMemoryBytes() int64 {
	_, free := windowsMemory()
	return free
}

func windowsMemory() (total, available int64) {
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
		return 0, 0
	}
	return int64(status.TotalPhys), int64(status.AvailPhys)
}
