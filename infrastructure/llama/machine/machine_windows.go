//go:build windows

package machine

import (
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// hideWindow keeps a console tool from flashing a window over the app.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

func nvidiaSMI() string {
	if path, err := exec.LookPath("nvidia-smi.exe"); err == nil {
		return path
	}
	path := filepath.Join(os.Getenv("SystemRoot"), "System32", "nvidia-smi.exe")
	if _, err := os.Stat(path); err == nil {
		return path
	}
	return ""
}

// displayClass is the registry home of every installed display adapter.
const displayClass = `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`

func readHost(_ context.Context, m *dservice.LlamaMachine) {
	m.MemoryBytes = system.WindowsHostMemoryBytes()
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE); err == nil {
		if s, _, err := k.GetStringValue("ProcessorNameString"); err == nil {
			m.CPU = cleanName(s)
		}
		k.Close()
	}
	m.GPUs = adapters()
	_, err := os.Stat(filepath.Join(os.Getenv("SystemRoot"), "System32", "vulkan-1.dll"))
	m.Vulkan = err == nil
}

func adapters() []dservice.LlamaGPU {
	class, err := registry.OpenKey(registry.LOCAL_MACHINE, displayClass, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil
	}
	defer class.Close()
	names, _ := class.ReadSubKeyNames(-1)
	var out []dservice.LlamaGPU
	for _, name := range names {
		k, err := registry.OpenKey(class, name, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		desc, _, err := k.GetStringValue("DriverDesc")
		if err == nil {
			g := dservice.LlamaGPU{Name: cleanName(desc), Vendor: vendorOf(desc)}
			if n, _, err := k.GetIntegerValue("HardwareInformation.qwMemorySize"); err == nil {
				g.MemoryBytes = int64(n)
			} else if raw, _, err := k.GetBinaryValue("HardwareInformation.qwMemorySize"); err == nil && len(raw) >= 8 {
				g.MemoryBytes = int64(binary.LittleEndian.Uint64(raw))
			}
			// Remote-desktop and virtual adapters name no known vendor.
			if g.Vendor != "" {
				out = append(out, g)
			}
		}
		k.Close()
	}
	return out
}

func vendorOf(name string) string {
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "nvidia"), strings.Contains(n, "geforce"), strings.Contains(n, "quadro"), strings.Contains(n, "rtx"):
		return "nvidia"
	case strings.Contains(n, "amd"), strings.Contains(n, "radeon"):
		return "amd"
	case strings.Contains(n, "intel"):
		return "intel"
	}
	return ""
}
