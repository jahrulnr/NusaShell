package valueobject

import (
	"slices"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestMemoryMachineText(t *testing.T) {
	for _, v := range []string{"shared", "local", "ssh:st_a"} {
		m, err := ParseMemoryMachine(v)
		if err != nil || m.String() != v || m.IsZero() {
			t.Fatalf("%q read as %q, %v", v, m, err)
		}
	}
	for _, v := range []string{"", "ssh", "ssh:", "ssh:../x", "docker:x", "st_a", "Local"} {
		if m, err := ParseMemoryMachine(v); err == nil {
			t.Fatalf("%q read as %q", v, m)
		}
	}
}

func TestMemoryMachineOfAThread(t *testing.T) {
	local, err := MemoryMachineOf(enum.EnvironmentLocal, "")
	if err != nil || !local.IsLocal() {
		t.Fatalf("local thread: %v %v", local, err)
	}
	ssh, err := MemoryMachineOf(enum.EnvironmentSSH, "st_a")
	if err != nil || ssh.String() != "ssh:st_a" {
		t.Fatalf("ssh thread: %v %v", ssh, err)
	}
	if _, err := MemoryMachineOf(enum.EnvironmentSSH, ""); err == nil {
		t.Fatal("an SSH thread without a target has a machine")
	}
	box, err := MemoryMachineOf(enum.EnvironmentDocker, "dkr_1")
	if err != nil || !box.IsShared() || !slices.Equal(MemoryMachines(box), []MemoryMachine{SharedMemoryMachine()}) {
		t.Fatalf("thread in a container: %v %v", box, err)
	}
	for typ, want := range map[enum.MemoryType]MemoryMachine{
		enum.MemoryTypeUser: SharedMemoryMachine(), enum.MemoryTypeFeedback: SharedMemoryMachine(),
		enum.MemoryTypeProject: ssh, enum.MemoryTypeReference: ssh,
	} {
		if got := DefaultMemoryMachine(typ, ssh); got != want {
			t.Errorf("%s defaults to %q, want %q", typ, got, want)
		}
	}
}
