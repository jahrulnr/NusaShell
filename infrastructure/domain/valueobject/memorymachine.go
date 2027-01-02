package valueobject

import (
	"errors"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// MemoryMachine is the machine a memory is about. It is separate from the
// scope: a scope says which threads may read a memory, the machine says
// where the fact holds. Its text form is "shared", "local", or
// "ssh:<target id>".
type MemoryMachine struct {
	kind string
	id   string
}

const (
	memoryMachineShared = "shared"
	memoryMachineLocal  = "local"
	memoryMachineSSH    = "ssh"
)

// SharedMemoryMachine is a memory that holds on every machine.
func SharedMemoryMachine() MemoryMachine { return MemoryMachine{kind: memoryMachineShared} }

// LocalMemoryMachine is the computer NusaShell runs on.
func LocalMemoryMachine() MemoryMachine { return MemoryMachine{kind: memoryMachineLocal} }

// SSHMemoryMachine is one saved SSH target, by its id: a renamed machine
// keeps its memories.
func SSHMemoryMachine(targetID string) (MemoryMachine, error) {
	if err := ValidID(targetID); err != nil {
		return MemoryMachine{}, err
	}
	return MemoryMachine{kind: memoryMachineSSH, id: targetID}, nil
}

// MemoryMachineOf is the machine a thread's tools run on.
func MemoryMachineOf(env enum.Environment, targetID string) (MemoryMachine, error) {
	switch env {
	case enum.EnvironmentLocal:
		return LocalMemoryMachine(), nil
	case enum.EnvironmentSSH:
		return SSHMemoryMachine(targetID)
	case enum.EnvironmentDocker:
		// A container is going to be deleted, so nothing is remembered
		// about it: what a thread there learns holds everywhere or nowhere.
		return SharedMemoryMachine(), nil
	}
	return MemoryMachine{}, errors.New("threads in the " + env.String() + " environment have no machine to remember")
}

// ParseMemoryMachine reads the text form.
func ParseMemoryMachine(v string) (MemoryMachine, error) {
	switch v {
	case memoryMachineShared:
		return SharedMemoryMachine(), nil
	case memoryMachineLocal:
		return LocalMemoryMachine(), nil
	}
	if id, ok := strings.CutPrefix(v, memoryMachineSSH+":"); ok {
		return SSHMemoryMachine(id)
	}
	return MemoryMachine{}, errors.New(`machine must be "shared", "local", or "ssh:<machine id>"`)
}

// DefaultMemoryMachine is where a memory of a type holds when its writer
// does not say: who the owner is and how they work hold everywhere, while
// the work and its pointers belong to the machine they were learned on.
func DefaultMemoryMachine(t enum.MemoryType, here MemoryMachine) MemoryMachine {
	if t == enum.MemoryTypeProject || t == enum.MemoryTypeReference {
		return here
	}
	return SharedMemoryMachine()
}

// MemoryMachines returns the machines whose memories a thread running on
// here sees, nearest first.
func MemoryMachines(here MemoryMachine) []MemoryMachine {
	if here.IsShared() {
		return []MemoryMachine{here}
	}
	return []MemoryMachine{here, SharedMemoryMachine()}
}

func (m MemoryMachine) IsZero() bool   { return m.kind == "" }
func (m MemoryMachine) IsShared() bool { return m.kind == memoryMachineShared }
func (m MemoryMachine) IsLocal() bool  { return m.kind == memoryMachineLocal }

func (m MemoryMachine) String() string {
	if m.id == "" {
		return m.kind
	}
	return m.kind + ":" + m.id
}
