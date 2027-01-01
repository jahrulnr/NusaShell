//go:build darwin

package machine

import (
	"context"
	"os/exec"

	"golang.org/x/sys/unix"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func hideWindow(*exec.Cmd) {}

func nvidiaSMI() string { return "" }

func readHost(_ context.Context, m *dservice.LlamaMachine) {
	if n, err := unix.SysctlUint64("hw.memsize"); err == nil {
		m.MemoryBytes = int64(n)
	}
	if s, err := unix.Sysctl("machdep.cpu.brand_string"); err == nil {
		m.CPU = cleanName(s)
	}
	if m.Arch == "arm64" {
		m.GPUs = []dservice.LlamaGPU{{Name: m.CPU, Vendor: "apple"}}
	}
}
