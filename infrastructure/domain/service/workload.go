package service

import (
	"errors"
	"strings"
)

// WorkloadMode is the effective memory-isolation mode local workloads run
// under. "hard" means every launch was enrolled in a memory boundary the
// kernel enforces; "unavailable" means the host cannot provide one and
// launches must be refused rather than run unprotected.
type WorkloadMode string

const (
	WorkloadHard        WorkloadMode = "hard"
	WorkloadUnavailable WorkloadMode = "unavailable"
)

var (
	// ErrWorkloadUnavailable refuses a launch because the host cannot
	// enforce a memory boundary — the error text names the cause.
	ErrWorkloadUnavailable = errors.New("workload memory isolation unavailable")
)

// WorkloadBlockCode names why a host cannot bound its local workloads.
type WorkloadBlockCode string

const (
	// WorkloadBlockNoUserManager: no systemd user manager answers for this
	// uid and NusaShell may not manage cgroups itself here, so no boundary
	// can be created at all (#503).
	WorkloadBlockNoUserManager WorkloadBlockCode = "no_user_manager"
	// WorkloadBlockContainerCgroup: the process runs inside a container
	// whose cgroup setup does not let NusaShell bound local commands — the
	// fix is on the container's side, not the host's (#503).
	WorkloadBlockContainerCgroup WorkloadBlockCode = "container_cgroup"
	// WorkloadBlockCPUNotDelegated: the user manager was not delegated the
	// cpu controller, so no CPU limit takes effect (CentOS Stream 9 stock).
	WorkloadBlockCPUNotDelegated WorkloadBlockCode = "cpu_not_delegated"
	// WorkloadBlockMemoryNotDelegated: the user manager was not delegated
	// the memory controller, so no memory limit takes effect.
	WorkloadBlockMemoryNotDelegated WorkloadBlockCode = "memory_not_delegated"
	// WorkloadBlockOther: any other probe failure, carried as its own text.
	WorkloadBlockOther WorkloadBlockCode = "other"
)

// WorkloadBlock is the host's diagnosis of a missing workload boundary: one
// plain sentence a person — or a model relaying it — can act on and, where
// a verified fix exists, the administrator's commands, with a warning about
// what running them ends.
type WorkloadBlock struct {
	Code     WorkloadBlockCode `json:"code"`
	Message  string            `json:"message"`
	Commands []string          `json:"commands,omitempty"`
	Note     string            `json:"note,omitempty"`
}

// WorkloadBlockError is the refusal a blocked host answers with. It carries
// the diagnosis for the API and the WebUI, and its Error() text is what a
// model relays: the sentence, plus where the commands are when there are
// any, or the note when the diagnosis is a fix on someone else's side. It
// unwraps to ErrWorkloadUnavailable, so every existing
// errors.Is(err, ErrWorkloadUnavailable) check keeps working.
type WorkloadBlockError struct {
	Block WorkloadBlock
	// Cause is the host error behind the diagnosis — for the log line,
	// never the API body.
	Cause error `json:"-"`
}

func (e *WorkloadBlockError) Error() string {
	if len(e.Block.Commands) > 0 {
		return strings.TrimSpace(e.Block.Message + " An administrator can fix this; the Terminal tab shows the commands.")
	}
	if note := strings.TrimSpace(e.Block.Note); note != "" {
		return strings.TrimSpace(e.Block.Message + " " + note)
	}
	return e.Block.Message
}

func (e *WorkloadBlockError) Unwrap() error { return ErrWorkloadUnavailable }

// BlockedBy answers the diagnosis an error carries, or nil when it carries
// none (not a workload refusal, or a refusal from an older path).
func BlockedBy(err error) *WorkloadBlock {
	if be, ok := errors.AsType[*WorkloadBlockError](err); ok {
		block := be.Block
		return &block
	}
	return nil
}

// WorkloadOOM says how much of a workload ends when the kernel runs out of
// memory and picks a process inside it.
type WorkloadOOM string

const (
	// WorkloadEndsWhole ends every process of the workload: one command is
	// one unit of work, and half of it left running is worth nothing.
	WorkloadEndsWhole WorkloadOOM = "whole"
	// WorkloadSurvives ends only the process the kernel picked. It is for a
	// workload that hosts other work: an agent process serving several
	// rooms, or the owner's shell.
	WorkloadSurvives WorkloadOOM = "survives"
)
