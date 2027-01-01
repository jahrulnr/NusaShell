package service

import (
	"strings"
	"testing"
)

func laptop(ram int64) LlamaMachine {
	return LlamaMachine{OS: "windows", Arch: "amd64", CPU: "i5-1334U", Cores: 12, MemoryBytes: ram * gib}
}

func withFree(m LlamaMachine, free int64) LlamaMachine {
	m.FreeMemoryBytes = free * gib
	return m
}

func recommended(t *testing.T, m LlamaMachine, kind LlamaKind) string {
	t.Helper()
	got := ""
	for _, p := range RankLlamaPicks(m) {
		if p.Kind == kind && p.Recommended {
			if got != "" {
				t.Fatalf("two %s picks recommended", kind)
			}
			got = p.Label
		}
	}
	return got
}

func TestRecommendedChatModelFollowsTheMachine(t *testing.T) {
	gpu := func(ram, vram int64) LlamaMachine {
		m := laptop(ram)
		m.GPUs = []LlamaGPU{{Name: "RTX", Vendor: "nvidia", MemoryBytes: vram * gib, CUDA: "13.1"}}
		return m
	}
	mac := LlamaMachine{OS: "darwin", Arch: "arm64", MemoryBytes: 16 * gib}
	for name, c := range map[string]struct {
		m    LlamaMachine
		want string
	}{
		"4 GB laptop":             {laptop(4), ""},
		"8 GB laptop":             {laptop(8), "OpenFrogNano 4B"},
		"16 GB laptop, no card":   {laptop(16), "OpenFrogNano 4B"},
		"32 GB laptop, no card":   {laptop(32), "Gemma 4 26B"},
		"32 GB, busy right now":   {withFree(laptop(32), 2), "Gemma 4 26B"},
		"16 GB Mac":               {mac, "Qwen3.5 9B"},
		"16 GB with an 8 GB card": {gpu(16, 8), "Qwen3.5 9B"},
		"16 GB with a 6 GB card":  {gpu(16, 6), "OpenFrogNano 4B"},
		"memory not readable":     {LlamaMachine{OS: "linux", Arch: "amd64"}, ""},
	} {
		if got := recommended(t, c.m, LlamaLLM); got != c.want {
			t.Errorf("%s: recommended %q, want %q", name, got, c.want)
		}
	}
	for _, kind := range []LlamaKind{LlamaEmbedding, LlamaRerank, LlamaDecision, LlamaSTT, LlamaTTS} {
		if recommended(t, laptop(8), kind) == "" {
			t.Errorf("an 8 GB laptop gets no %s recommendation", kind)
		}
	}
}

func TestFitSaysWhyAModelIsTooBig(t *testing.T) {
	fit := FitLlamaModel(laptop(8), LlamaLLM, 15*gib, 0)
	if fit.Level != LlamaFitTooBig || !strings.Contains(fit.Reason, "8 GB") {
		t.Fatalf("fit = %+v", fit)
	}
}

func TestRecommendBuild(t *testing.T) {
	nvidia := LlamaGPU{Name: "RTX 4060", Vendor: "nvidia", MemoryBytes: 8 * gib, CUDA: "13.1"}
	noDriver := LlamaGPU{Name: "RTX 4060", Vendor: "nvidia", MemoryBytes: 8 * gib}
	radeon := LlamaGPU{Name: "RX 7600", Vendor: "amd", MemoryBytes: 8 * gib}
	shared := LlamaGPU{Name: "Iris Xe", Vendor: "intel", MemoryBytes: 128 << 20}
	for name, c := range map[string]struct {
		m    LlamaMachine
		want LlamaBuild
	}{
		"integrated graphics":      {LlamaMachine{OS: "windows", Arch: "amd64", Vulkan: true, GPUs: []LlamaGPU{shared}}, LlamaBuildCPU},
		"nvidia with its driver":   {LlamaMachine{OS: "linux", Arch: "amd64", Vulkan: true, GPUs: []LlamaGPU{nvidia}}, LlamaBuildCUDA},
		"nvidia, driver silent":    {LlamaMachine{OS: "linux", Arch: "amd64", GPUs: []LlamaGPU{noDriver}}, LlamaBuildCPU},
		"amd card with Vulkan":     {LlamaMachine{OS: "windows", Arch: "amd64", Vulkan: true, GPUs: []LlamaGPU{radeon}}, LlamaBuildVulkan},
		"amd card, Vulkan missing": {LlamaMachine{OS: "windows", Arch: "amd64", GPUs: []LlamaGPU{radeon}}, LlamaBuildCPU},
		"apple silicon":            {LlamaMachine{OS: "darwin", Arch: "arm64"}, LlamaBuildMetal},
	} {
		got, reason, ok := RecommendLlamaBuild(c.m)
		if !ok || got != c.want || reason == "" {
			t.Errorf("%s: %s %q %v, want %s", name, got, reason, ok, c.want)
		}
	}
	if _, reason, ok := RecommendLlamaBuild(LlamaMachine{OS: "darwin", Arch: "amd64"}); ok || reason == "" {
		t.Error("an Intel Mac must be told there is no ready-made build")
	}
}

func release(names ...string) LlamaRelease {
	rel := LlamaRelease{Tag: "b13865"}
	for _, n := range names {
		rel.Assets = append(rel.Assets, LlamaAsset{Name: n})
	}
	return rel
}

func TestPickAssets(t *testing.T) {
	rel := release(
		"llama-b13865-bin-macos-arm64.tar.gz",
		"llama-b13865-bin-ubuntu-x64.tar.gz",
		"llama-b13865-bin-ubuntu-arm64.tar.gz",
		"llama-b13865-bin-ubuntu-vulkan-x64.tar.gz",
		"llama-b13865-bin-ubuntu-cuda-12.8-x64.tar.gz",
		"llama-b13865-bin-ubuntu-cuda-13.5-x64.tar.gz",
		"llama-b13865-bin-ubuntu-cuda-13.5-arm64.tar.gz",
		"cudart-llama-b13865-bin-ubuntu-cuda-12.8-x64.tar.gz",
		"cudart-llama-b13865-bin-ubuntu-cuda-13.5-x64.tar.gz",
		"cudart-llama-b13865-bin-ubuntu-cuda-13.5-arm64.tar.gz",
		"llama-b13865-bin-win-cpu-x64.zip",
		"llama-b13865-bin-win-cuda-12.4-x64.zip",
		"llama-b13865-bin-win-cuda-13.5-x64.zip",
		"llama-b13865-bin-win-rocm-10.0-x64.zip",
		"cudart-llama-bin-win-cuda-12.4-x64.zip",
		"cudart-llama-bin-win-cuda-13.5-x64.zip",
	)
	for _, c := range []struct {
		build            LlamaBuild
		goos, arch, cuda string
		want             string
	}{
		{LlamaBuildMetal, "darwin", "arm64", "", "llama-b13865-bin-macos-arm64.tar.gz"},
		{LlamaBuildCPU, "linux", "amd64", "", "llama-b13865-bin-ubuntu-x64.tar.gz"},
		{LlamaBuildCPU, "windows", "amd64", "", "llama-b13865-bin-win-cpu-x64.zip"},
		{LlamaBuildROCm, "windows", "amd64", "", "llama-b13865-bin-win-rocm-10.0-x64.zip"},
		{LlamaBuildCUDA, "linux", "amd64", "12.4", "llama-b13865-bin-ubuntu-cuda-12.8-x64.tar.gz cudart-llama-b13865-bin-ubuntu-cuda-12.8-x64.tar.gz"},
		{LlamaBuildCUDA, "linux", "amd64", "13.1", "llama-b13865-bin-ubuntu-cuda-13.5-x64.tar.gz cudart-llama-b13865-bin-ubuntu-cuda-13.5-x64.tar.gz"},
		{LlamaBuildCUDA, "windows", "amd64", "12.9", "llama-b13865-bin-win-cuda-12.4-x64.zip cudart-llama-bin-win-cuda-12.4-x64.zip"},
		{LlamaBuildVulkan, "windows", "amd64", "", ""},
		{LlamaBuildCUDA, "linux", "amd64", "11.8", ""},
	} {
		got, err := PickLlamaAssets(rel, c.build, c.goos, c.arch, c.cuda)
		var names []string
		for _, a := range got {
			names = append(names, a.Name)
		}
		if strings.Join(names, " ") != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%s %s/%s cuda %q: %v, %v", c.build, c.goos, c.arch, c.cuda, names, err)
		}
	}
}

func TestKindFromGGUF(t *testing.T) {
	for name, c := range map[string]struct {
		g    LlamaGGUF
		p    *LlamaGGUF
		want LlamaKind
		ok   bool
	}{
		"chat":                 {LlamaGGUF{Pooling: -1}, nil, LlamaLLM, true},
		"embedding":            {LlamaGGUF{Pooling: 1}, nil, LlamaEmbedding, true},
		"rerank":               {LlamaGGUF{Pooling: 4}, nil, LlamaRerank, true},
		"rerank, unsaid":       {LlamaGGUF{Pooling: 1, Scores: true}, nil, LlamaRerank, true},
		"decision with a head": {LlamaGGUF{Pooling: -1, Decision: true, Scores: true}, nil, LlamaDecision, true},
		"decision":             {LlamaGGUF{Pooling: 1, Decision: true}, nil, LlamaDecision, true},
		"listener":             {LlamaGGUF{Pooling: -1}, &LlamaGGUF{Projector: true, AudioInput: true}, LlamaSTT, true},
		"chat that also hears": {LlamaGGUF{Pooling: -1}, &LlamaGGUF{Projector: true, AudioInput: true, VisionInput: true}, LlamaLLM, true},
		"voice":                {LlamaGGUF{Pooling: -1}, &LlamaGGUF{Projector: true, AudioOutput: true}, LlamaTTS, true},
		"a companion alone":    {LlamaGGUF{Projector: true}, nil, "", false},
	} {
		if got, ok := c.g.Kind(c.p); got != c.want || ok != c.ok {
			t.Errorf("%s: %q %v", name, got, ok)
		}
	}
}

func TestVariantsGroupFiles(t *testing.T) {
	got := LlamaVariants([]LlamaRepoFile{
		{Name: "README.md", Size: 1},
		{Name: "Qwen3.5-9B-Q4_K_M.gguf", Size: 50},
		{Name: "Qwen3.5-9B-UD-Q4_K_XL.gguf", Size: 60},
		{Name: "mmproj-F16.gguf", Size: 5},
		{Name: "mmproj-BF16.gguf", Size: 5},
		{Name: "MTP/Qwen3.5-9B-MTP-Q8_0.gguf", Size: 2},
		{Name: "big/Qwen3.5-9B-BF16-00002-of-00002.gguf", Size: 100},
		{Name: "big/Qwen3.5-9B-BF16-00001-of-00002.gguf", Size: 100},
		{Name: "big/Qwen3.5-9B-F32-00001-of-00003.gguf", Size: 100},
	})
	var desc []string
	for _, v := range got {
		var names []string
		for _, f := range v.Files {
			names = append(names, f.Name)
		}
		desc = append(desc, v.Quant+"="+strings.Join(names, "+"))
	}
	want := "Q4_K_M=Qwen3.5-9B-Q4_K_M.gguf+mmproj-F16.gguf | UD-Q4_K_XL=Qwen3.5-9B-UD-Q4_K_XL.gguf+mmproj-F16.gguf | " +
		"BF16=big/Qwen3.5-9B-BF16-00001-of-00002.gguf+big/Qwen3.5-9B-BF16-00002-of-00002.gguf+mmproj-BF16.gguf"
	if s := strings.Join(desc, " | "); s != want {
		t.Fatalf("variants:\n%s\nwant\n%s", s, want)
	}
}

func TestModelIDAndRepo(t *testing.T) {
	for in, want := range map[string]string{
		"akal-embed-indo-q8_0.gguf":               "akal-embed-indo-q8_0",
		"big/Qwen3.5-9B-BF16-00001-of-00002.gguf": "qwen3.5-9b-bf16",
		"Model (final) [v2].gguf":                 "model-final-v2",
		"con.gguf":                                "model-con",
		"../../../etc/passwd.gguf":                "passwd",
		"///.gguf":                                "model",
	} {
		if got := LlamaModelID(in); got != want {
			t.Errorf("LlamaModelID(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"ggml-org/Julia-1-GGUF": "ggml-org/Julia-1-GGUF",
		"https://huggingface.co/ggml-org/Julia-1-GGUF/tree/main?x=1": "ggml-org/Julia-1-GGUF",
		"julia":                    "",
		"a/../b":                   "",
		"https://evil.example/x/y": "",
	} {
		got, ok := ParseLlamaRepo(in)
		if got != want || ok != (want != "") {
			t.Errorf("ParseLlamaRepo(%q) = %q %v", in, got, ok)
		}
	}
}

func TestContextGrowsWithTheRoomBesideTheModel(t *testing.T) {
	card := laptop(16)
	card.GPUs = []LlamaGPU{{Name: "RTX", Vendor: "nvidia", MemoryBytes: 6 * gib}}
	const model, hybrid, dense = 27 * gib / 10, 32 << 10, 144 << 10
	for name, c := range map[string]struct {
		m        LlamaMachine
		trained  int
		perToken int64
		want     int
	}{
		"room for more on 16 GB":      {laptop(16), 262144, hybrid, 65536},
		"a hungry model on 16 GB":     {laptop(16), 262144, dense, 32768},
		"plenty of memory":            {laptop(64), 262144, hybrid, 131072},
		"stays on a 6 GB card":        {card, 262144, hybrid, 65536},
		"never past the model's own":  {laptop(64), 8192, hybrid, 8192},
		"a file that does not say":    {laptop(64), 262144, 0, 32768},
		"never less than a turn asks": {laptop(8), 262144, dense, 32768},
	} {
		if got := LlamaContextFor(c.m, c.trained, model, c.perToken); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}
