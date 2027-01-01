// Package machine reads what this computer has to run models with: memory,
// processor, and graphics cards. Anything it cannot read stays empty, and
// the rules built on it fall back to the processor.
package machine

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// Probe answers the machine, remembering it briefly: hardware does not
// change while the app runs. Free memory and disk space are read every time.
type Probe struct {
	dataDir string

	mu   sync.Mutex
	got  dservice.LlamaMachine
	read time.Time
}

var _ dservice.LlamaMachineProbe = (*Probe)(nil)

// New builds a probe that reports the free space of dataDir's disk.
func New(dataDir string) *Probe { return &Probe{dataDir: dataDir} }

const lifetime = 2 * time.Minute

// Machine reads this computer.
func (p *Probe) Machine(ctx context.Context) dservice.LlamaMachine {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.read.IsZero() || time.Since(p.read) > lifetime {
		m := dservice.LlamaMachine{OS: runtime.GOOS, Arch: runtime.GOARCH, Cores: runtime.NumCPU()}
		readHost(ctx, &m)
		addNvidia(ctx, &m)
		p.got, p.read = m, time.Now()
	}
	out := p.got
	out.FreeMemoryBytes = system.AvailableMemoryBytes()
	if free, _, err := system.DiskSpace(p.dataDir); err == nil {
		out.DiskFreeBytes = int64(free)
	}
	return out
}

// toolTimeout bounds a vendor tool. nvidia-smi can take seconds to wake a
// sleeping laptop card.
const toolTimeout = 8 * time.Second

func run(ctx context.Context, name string, args ...string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, toolTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = system.LoginEnviron(os.Environ())
	cmd.WaitDelay = time.Second
	hideWindow(cmd)
	out, err := cmd.Output()
	return string(out), err == nil
}

var cudaVersion = regexp.MustCompile(`CUDA(?: UMD)? Version\s*:\s*(\d+\.\d+)`)

// addNvidia asks NVIDIA's own tool, which answers only when the driver
// works: that is what a CUDA build needs, and a card found another way does
// not prove it.
func addNvidia(ctx context.Context, m *dservice.LlamaMachine) {
	if m.OS == "darwin" {
		return
	}
	program := nvidiaSMI()
	if program == "" {
		return
	}
	rows, ok := run(ctx, program, "--query-gpu=name,memory.total,driver_version", "--format=csv,noheader,nounits")
	if !ok {
		return
	}
	cards := parseNvidia(rows)
	if len(cards) == 0 {
		return
	}
	if text, ok := run(ctx, program); ok {
		if v := cudaVersion.FindStringSubmatch(text); v != nil {
			for i := range cards {
				cards[i].CUDA = v[1]
			}
		}
	}
	// The tool's answer replaces what the system listed for the same cards.
	kept := cards
	for _, g := range m.GPUs {
		if g.Vendor != "nvidia" {
			kept = append(kept, g)
		}
	}
	m.GPUs = kept
}

func parseNvidia(rows string) []dservice.LlamaGPU {
	var out []dservice.LlamaGPU
	for line := range strings.Lines(rows) {
		f := strings.Split(strings.TrimSpace(line), ",")
		if len(f) != 3 {
			continue
		}
		mib, err := strconv.ParseInt(strings.TrimSpace(f[1]), 10, 64)
		if err != nil {
			continue
		}
		out = append(out, dservice.LlamaGPU{
			Name: cleanName(f[0]), Vendor: "nvidia", MemoryBytes: mib << 20, Driver: strings.TrimSpace(f[2]),
		})
	}
	return out
}

var trademark = regexp.MustCompile(`\((?:R|TM|C|r|tm|c)\)|®|™`)

// cleanName drops the trademark signs vendors put in device names.
func cleanName(s string) string {
	return strings.Join(strings.Fields(trademark.ReplaceAllString(s, " ")), " ")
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
