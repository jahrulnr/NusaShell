//go:build linux

package machine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

var (
	cpuInfo = "/proc/cpuinfo"
	drmDir  = "/sys/class/drm"
)

func hideWindow(*exec.Cmd) {}

func nvidiaSMI() string {
	path, err := exec.LookPath("nvidia-smi")
	if err != nil {
		// Windows Subsystem for Linux keeps it outside PATH.
		if _, err := os.Stat("/usr/lib/wsl/lib/nvidia-smi"); err == nil {
			return "/usr/lib/wsl/lib/nvidia-smi"
		}
		return ""
	}
	return path
}

func readHost(ctx context.Context, m *dservice.LlamaMachine) {
	m.MemoryBytes = system.HostMemoryBytes()
	m.CPU = cpuName()
	m.GPUs = drmCards()
	names := pciNames(ctx)
	for i := range m.GPUs {
		if name := names[m.GPUs[i].Driver]; name != "" {
			m.GPUs[i].Name = name
		}
		m.GPUs[i].Driver = ""
	}
	for _, lib := range []string{
		"/usr/lib/x86_64-linux-gnu/libvulkan.so.1", "/usr/lib/aarch64-linux-gnu/libvulkan.so.1",
		"/usr/lib64/libvulkan.so.1", "/usr/lib/libvulkan.so.1", "/run/current-system/sw/lib/libvulkan.so.1",
	} {
		if _, err := os.Stat(lib); err == nil {
			m.Vulkan = true
		}
	}
}

func cpuName() string {
	raw, err := os.ReadFile(cpuInfo)
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(raw)) {
		key, value, ok := strings.Cut(line, ":")
		switch strings.TrimSpace(key) {
		case "model name", "Model", "Hardware":
			if ok && strings.TrimSpace(value) != "" {
				return cleanName(value)
			}
		}
	}
	return ""
}

// drmCards lists the cards the kernel drives. Driver holds the PCI address
// until the name lookup is done.
func drmCards() []dservice.LlamaGPU {
	dirs, _ := filepath.Glob(filepath.Join(drmDir, "card[0-9]*"))
	var out []dservice.LlamaGPU
	for _, dir := range dirs {
		if strings.Contains(filepath.Base(dir), "-") {
			continue // a connector, not a card
		}
		read := func(name string) string {
			raw, _ := os.ReadFile(filepath.Join(dir, "device", name))
			return strings.TrimSpace(string(raw))
		}
		g := dservice.LlamaGPU{}
		switch read("vendor") {
		case "0x10de":
			g.Vendor, g.Name = "nvidia", "NVIDIA graphics card"
		case "0x1002":
			g.Vendor, g.Name = "amd", "AMD graphics"
		case "0x8086":
			g.Vendor, g.Name = "intel", "Intel graphics"
		default:
			continue
		}
		if n, err := strconv.ParseInt(read("mem_info_vram_total"), 10, 64); err == nil {
			g.MemoryBytes = n
		}
		if target, err := os.Readlink(filepath.Join(dir, "device")); err == nil {
			g.Driver = strings.TrimPrefix(filepath.Base(target), "0000:")
		}
		out = append(out, g)
	}
	return out
}

// pciNames reads the cards' names where lspci is installed.
func pciNames(ctx context.Context) map[string]string {
	path, err := exec.LookPath("lspci")
	if err != nil {
		return nil
	}
	text, ok := run(ctx, path)
	if !ok {
		return nil
	}
	out := map[string]string{}
	for line := range strings.Lines(text) {
		addr, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		class, name, ok := strings.Cut(rest, ": ")
		if !ok || (!strings.Contains(class, "VGA") && !strings.Contains(class, "3D") && !strings.Contains(class, "Display")) {
			continue
		}
		name, _, _ = strings.Cut(name, " (rev")
		// "Advanced Micro Devices, Inc. [AMD/ATI] Navi 33 [Radeon RX 7600]":
		// the last bracket holds the name on the box.
		if i, j := strings.LastIndex(name, "["), strings.LastIndex(name, "]"); i > 0 && j > i && !strings.HasPrefix(name[i+1:], "AMD/ATI") {
			name = name[i+1 : j]
		}
		out[strings.TrimPrefix(addr, "0000:")] = cleanName(name)
	}
	return out
}
