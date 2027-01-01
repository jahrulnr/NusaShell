package machine

import (
	"context"
	"testing"
)

func TestMachineReadsThisComputer(t *testing.T) {
	m := New(t.TempDir()).Machine(context.Background())
	if m.MemoryBytes < 1<<28 || m.Cores < 1 || m.DiskFreeBytes <= 0 || m.OS == "" {
		t.Fatalf("machine = %+v", m)
	}
}

func TestParseNvidia(t *testing.T) {
	got := parseNvidia("NVIDIA GeForce RTX 4060 Laptop GPU, 8188, 581.42\r\n[N/A], [N/A], [N/A]\n")
	if len(got) != 1 || got[0].MemoryBytes != 8188<<20 || got[0].Driver != "581.42" {
		t.Fatalf("cards = %+v", got)
	}
	for _, text := range []string{"| CUDA Version: 13.1  |", "| CUDA UMD Version: 13.1 |"} {
		if v := cudaVersion.FindStringSubmatch(text); v == nil || v[1] != "13.1" {
			t.Errorf("%q: %v", text, v)
		}
	}
}

func TestCleanName(t *testing.T) {
	if got := cleanName(" 13th Gen Intel(R) Core(TM) i5-1334U "); got != "13th Gen Intel Core i5-1334U" {
		t.Fatalf("name = %q", got)
	}
}
