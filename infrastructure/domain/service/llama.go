package service

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// Local models run on llama.cpp: one llama-server process this app starts on
// loopback, serving every installed GGUF by name. The rest of the app meets
// it as an ordinary provider, LlamaProviderID.
const (
	LlamaProviderID   = "nusashell-llama"
	LlamaProviderName = "This computer (llama.cpp)"
)

// LlamaKind is the job a local model does. It is the tab a model sits on.
type LlamaKind string

const (
	LlamaEmbedding LlamaKind = "embedding"
	LlamaRerank    LlamaKind = "rerank"
	LlamaDecision  LlamaKind = "decision"
	LlamaTTS       LlamaKind = "tts"
	LlamaSTT       LlamaKind = "stt"
	LlamaLLM       LlamaKind = "llm"
)

// LlamaKinds lists the kinds in the order the tabs show them.
var LlamaKinds = []LlamaKind{LlamaEmbedding, LlamaRerank, LlamaDecision, LlamaTTS, LlamaSTT, LlamaLLM}

// ParseLlamaKind reads a kind from the wire.
func ParseLlamaKind(s string) (LlamaKind, bool) {
	k := LlamaKind(strings.ToLower(strings.TrimSpace(s)))
	return k, slices.Contains(LlamaKinds, k)
}

// ModelType is the catalog type a model of this kind carries, which decides
// the roles that offer it.
func (k LlamaKind) ModelType() enum.ModelType {
	switch k {
	case LlamaEmbedding:
		return enum.ModelTypeEmbedding
	case LlamaRerank:
		return enum.ModelTypeRerank
	case LlamaDecision:
		return enum.ModelTypeDecision
	case LlamaTTS:
		return enum.ModelTypeSpeech
	case LlamaSTT:
		return enum.ModelTypeTranscription
	}
	return enum.ModelTypeText
}

// Role is the settings role a model of this kind can take, as its key under
// "models.".
func (k LlamaKind) Role() string {
	switch k {
	case LlamaDecision:
		return "guard"
	case LlamaTTS:
		return "speech"
	case LlamaSTT:
		return "transcription"
	case LlamaLLM:
		return "threads"
	}
	return string(k)
}

// LlamaGPU is one graphics processor this computer has.
type LlamaGPU struct {
	Name        string
	Vendor      string // "nvidia" | "amd" | "intel" | "apple" | ""
	MemoryBytes int64  // dedicated memory; 0 when unknown or shared
	Driver      string // driver version when a vendor tool answered
	CUDA        string // highest CUDA version the driver supports, "" unless NVIDIA's tool answered
}

// Discrete reports a card with memory of its own, the one case where a
// graphics build clearly beats the processor for the models offered here.
func (g LlamaGPU) Discrete() bool { return g.MemoryBytes >= 2<<30 && g.Vendor != "apple" }

// LlamaMachine is what this computer has to run models with.
type LlamaMachine struct {
	OS, Arch    string
	CPU         string
	Cores       int
	MemoryBytes int64 // 0 when it could not be read
	// FreeMemoryBytes is what programs can take at this moment; 0 when
	// unknown. It explains a model that would not start. It never decides a
	// recommendation: a computer busy during setup is not a small computer.
	FreeMemoryBytes int64
	DiskFreeBytes   int64 // on the data directory's volume; 0 when unknown
	GPUs            []LlamaGPU
	Vulkan          bool // a Vulkan loader is installed
}

// BestGPU is the discrete card with the most memory.
func (m LlamaMachine) BestGPU() (LlamaGPU, bool) {
	var best LlamaGPU
	for _, g := range m.GPUs {
		if g.Discrete() && g.MemoryBytes > best.MemoryBytes {
			best = g
		}
	}
	return best, best.MemoryBytes > 0
}

// HasGraphics reports a graphics processor fast enough to answer a chat: a
// card of its own, or an Apple chip.
func (m LlamaMachine) HasGraphics() bool {
	_, ok := m.BestGPU()
	return ok || m.unified()
}

// unified reports memory shared between processor and graphics (Apple
// silicon), where a graphics build reaches most of the main memory.
func (m LlamaMachine) unified() bool { return m.OS == "darwin" && m.Arch == "arm64" }

// --- Runtime builds ---------------------------------------------------------

// LlamaBuild names one way to get llama-server: an official build for a kind
// of hardware, a build from source, or a program the owner already has.
type LlamaBuild string

const (
	LlamaBuildAuto   LlamaBuild = "auto"
	LlamaBuildCPU    LlamaBuild = "cpu"
	LlamaBuildMetal  LlamaBuild = "metal"
	LlamaBuildVulkan LlamaBuild = "vulkan"
	LlamaBuildCUDA   LlamaBuild = "cuda"
	LlamaBuildROCm   LlamaBuild = "rocm"
	LlamaBuildSource LlamaBuild = "source"
	// LlamaBuildSystem is a llama-server the owner installed themselves.
	LlamaBuildSystem LlamaBuild = "system"
)

// LlamaSystemRuntime is the id of the owner's own llama-server.
const LlamaSystemRuntime = "system"

// Label is the build's name on screen.
func (b LlamaBuild) Label() string {
	switch b {
	case LlamaBuildCPU:
		return "Processor (CPU)"
	case LlamaBuildMetal:
		return "Apple graphics (Metal)"
	case LlamaBuildVulkan:
		return "Graphics card (Vulkan)"
	case LlamaBuildCUDA:
		return "NVIDIA card (CUDA)"
	case LlamaBuildROCm:
		return "AMD card (ROCm)"
	case LlamaBuildSource:
		return "Built from source"
	case LlamaBuildSystem:
		return "Already on this computer"
	}
	return "Automatic"
}

// GPU reports a build that is pointless when it finds no graphics device.
func (b LlamaBuild) GPU() bool {
	return b == LlamaBuildVulkan || b == LlamaBuildCUDA || b == LlamaBuildROCm
}

// LlamaBuildsFor lists the official builds llama.cpp publishes for a
// platform, in the order they are offered. Empty means there is none: Intel
// Macs have had no official build since llama.cpp dropped that target.
func LlamaBuildsFor(goos, goarch string) []LlamaBuild {
	switch goos + "/" + goarch {
	case "darwin/arm64":
		return []LlamaBuild{LlamaBuildMetal}
	case "linux/amd64", "linux/arm64", "windows/arm64":
		return []LlamaBuild{LlamaBuildCPU, LlamaBuildVulkan, LlamaBuildCUDA}
	case "windows/amd64":
		return []LlamaBuild{LlamaBuildCPU, LlamaBuildVulkan, LlamaBuildCUDA, LlamaBuildROCm}
	}
	return nil
}

// RecommendLlamaBuild picks the official build for this computer and says
// why in one sentence. ok is false when none is published for it.
func RecommendLlamaBuild(m LlamaMachine) (build LlamaBuild, reason string, ok bool) {
	builds := LlamaBuildsFor(m.OS, m.Arch)
	if len(builds) == 0 {
		return "", "llama.cpp publishes no ready-made build for this computer.", false
	}
	if builds[0] == LlamaBuildMetal {
		return LlamaBuildMetal, "Uses the graphics built into this Mac.", true
	}
	for _, g := range m.GPUs {
		if g.Vendor == "nvidia" && g.Discrete() && cudaMajor(g.CUDA) >= 12 && slices.Contains(builds, LlamaBuildCUDA) {
			return LlamaBuildCUDA, "Runs models on the " + g.Name + ".", true
		}
	}
	if g, found := m.BestGPU(); found {
		if m.Vulkan && slices.Contains(builds, LlamaBuildVulkan) {
			return LlamaBuildVulkan, "Runs models on the " + g.Name + ".", true
		}
		return LlamaBuildCPU, "A " + g.Name + " is in this computer, but its driver did not answer, so models run on the processor. Install the card's current driver, then check again.", true
	}
	return LlamaBuildCPU, "No separate graphics card was found, so models run on the processor.", true
}

func cudaMajor(v string) int {
	major, _, _ := strings.Cut(v, ".")
	n, _ := strconv.Atoi(major)
	return n
}

// LlamaAsset is one file of a llama.cpp release.
type LlamaAsset struct {
	Name   string
	URL    string
	Size   int64
	SHA256 string
}

// LlamaRelease is one published llama.cpp build.
type LlamaRelease struct {
	Version string // the stable version, "1.3.0"; "" for a build outside one
	Tag     string // the build that carries the files, "b13865"
	Assets  []LlamaAsset
}

var cudaAssetVersion = regexp.MustCompile(`cuda-(\d+)\.(\d+)`)

// PickLlamaAssets chooses the files one build needs out of a release: the
// program archive, and for CUDA on Windows or Linux the runtime libraries
// beside it. The CUDA version is part of the file name and changes between
// releases, so the newest one the driver supports is matched by pattern.
func PickLlamaAssets(rel LlamaRelease, build LlamaBuild, goos, goarch, driverCUDA string) ([]LlamaAsset, error) {
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[goarch]
	prefix := "llama-" + rel.Tag + "-bin-"
	var stem, ext string
	switch goos {
	case "darwin":
		stem, ext = prefix+"macos-", ".tar.gz"
	case "linux":
		stem, ext = prefix+"ubuntu-", ".tar.gz"
	case "windows":
		stem, ext = prefix+"win-", ".zip"
	}
	missing := fmt.Errorf("llama.cpp %s has no %s build for this computer", rel.Tag, build.Label())
	if stem == "" || arch == "" {
		return nil, missing
	}
	find := func(name string) (LlamaAsset, bool) {
		for _, a := range rel.Assets {
			if a.Name == name {
				return a, true
			}
		}
		return LlamaAsset{}, false
	}
	switch build {
	case LlamaBuildMetal:
		if a, ok := find(stem + arch + ext); ok {
			return []LlamaAsset{a}, nil
		}
	case LlamaBuildCPU:
		for _, name := range []string{stem + arch + ext, stem + "cpu-" + arch + ext} {
			if a, ok := find(name); ok {
				return []LlamaAsset{a}, nil
			}
		}
	case LlamaBuildVulkan:
		if a, ok := find(stem + "vulkan-" + arch + ext); ok {
			return []LlamaAsset{a}, nil
		}
	case LlamaBuildROCm:
		for _, a := range rel.Assets {
			if strings.HasPrefix(a.Name, stem+"rocm-") && strings.HasSuffix(a.Name, "-"+arch+ext) {
				return []LlamaAsset{a}, nil
			}
		}
	case LlamaBuildCUDA:
		limit := cudaNumber(driverCUDA)
		var best LlamaAsset
		bestVer := -1
		for _, a := range rel.Assets {
			if !strings.HasPrefix(a.Name, stem+"cuda-") || !strings.HasSuffix(a.Name, "-"+arch+ext) {
				continue
			}
			ver := cudaNumber(strings.TrimPrefix(cudaAssetVersion.FindString(a.Name), "cuda-"))
			// Any build of the driver's own major version runs on it: a
			// minor version is compatible within its major.
			if limit > 0 && ver/100 > limit/100 {
				continue
			}
			if ver > bestVer {
				best, bestVer = a, ver
			}
		}
		if bestVer < 0 {
			return nil, missing
		}
		out := []LlamaAsset{best}
		version := cudaAssetVersion.FindString(best.Name)
		for _, a := range rel.Assets {
			if strings.HasPrefix(a.Name, "cudart-") && strings.HasSuffix(a.Name, ext) &&
				strings.Contains(a.Name, version+"-") && strings.Contains(a.Name, "-"+arch) {
				return append(out, a), nil
			}
		}
		return nil, fmt.Errorf("llama.cpp %s is missing the CUDA libraries for %s", rel.Tag, best.Name)
	}
	return nil, missing
}

// cudaNumber turns "12.8" into 1208; 0 when it names no version.
func cudaNumber(v string) int {
	major, minor, _ := strings.Cut(v, ".")
	a, err := strconv.Atoi(major)
	if err != nil {
		return 0
	}
	b, _ := strconv.Atoi(minor)
	return a*100 + b
}

// --- Will it run here? ------------------------------------------------------

// LlamaFitLevel says how a model would do on this computer.
type LlamaFitLevel string

const (
	LlamaFitGood    LlamaFitLevel = "good"
	LlamaFitSlow    LlamaFitLevel = "slow"
	LlamaFitTight   LlamaFitLevel = "tight"
	LlamaFitTooBig  LlamaFitLevel = "too_big"
	LlamaFitUnknown LlamaFitLevel = "unknown"
)

// LlamaFit is the level with its reason in one sentence.
type LlamaFit struct {
	Level  LlamaFitLevel
	Reason string
}

const gib = int64(1) << 30

// LlamaNeedBytes estimates the memory a model takes while it works: its
// weights, a tenth more for buffers, and what its context holds. It is an
// estimate; the real figure depends on the model's design.
func LlamaNeedBytes(kind LlamaKind, sizeBytes int64) int64 {
	need := sizeBytes + sizeBytes/10
	if kind == LlamaLLM {
		return need + gib
	}
	return need + 200<<20
}

// llamaRoom is the memory models may take: a fixed share of what is
// installed, so the system and the owner's own apps keep theirs.
func llamaRoom(m LlamaMachine) int64 {
	return m.MemoryBytes - max(3*gib, m.MemoryBytes*3/8)
}

// slowOnCPU is the size of weights read per word above which a processor
// alone answers slower than people read.
const slowOnCPU = 4 * gib

// FitLlamaModel judges a model against this computer. sizeBytes is what it
// loads, and activeBytes the part read for each word, which is smaller for a
// mixture-of-experts model; 0 means all of it.
func FitLlamaModel(m LlamaMachine, kind LlamaKind, sizeBytes, activeBytes int64) LlamaFit {
	if sizeBytes <= 0 || m.MemoryBytes <= 0 {
		return LlamaFit{LlamaFitUnknown, "Its memory use could not be worked out for this computer."}
	}
	if activeBytes <= 0 {
		activeBytes = sizeBytes
	}
	need := LlamaNeedBytes(kind, sizeBytes)
	gpu, hasGPU := m.BestGPU()
	if hasGPU && need <= gpu.MemoryBytes {
		return LlamaFit{LlamaFitGood, "Fits in the memory of the " + gpu.Name + "."}
	}
	room := llamaRoom(m)
	if need > room {
		if need <= m.MemoryBytes-2*gib {
			return LlamaFit{LlamaFitTight, fmt.Sprintf("Needs about %s of this computer's %s of memory. Other apps may slow down or close.", SizeGB(need), SizeGB(m.MemoryBytes))}
		}
		return LlamaFit{LlamaFitTooBig, fmt.Sprintf("Needs about %s of memory. This computer has %s.", SizeGB(need), SizeGB(m.MemoryBytes))}
	}
	if kind == LlamaLLM && !m.unified() && activeBytes > slowOnCPU {
		if hasGPU {
			return LlamaFit{LlamaFitSlow, "Larger than the memory of the " + gpu.Name + ", so part of it runs on the processor. Answers come slowly."}
		}
		return LlamaFit{LlamaFitSlow, "Runs on the processor here, so answers come slowly."}
	}
	reason := fmt.Sprintf("Needs about %s of this computer's %s of memory.", SizeGB(need), SizeGB(m.MemoryBytes))
	if kind == LlamaLLM && !hasGPU && !m.unified() {
		// A processor reads the long opening of a turn word by word.
		reason += " Without a graphics card, the first answer in a thread can take minutes."
	}
	return LlamaFit{LlamaFitGood, reason}
}

// SizeGB writes a byte count the way memory is talked about: "600 MB",
// "4.5 GB", "16 GB".
func SizeGB(n int64) string {
	if n < gib {
		return fmt.Sprintf("%d MB", (n+(1<<19))>>20)
	}
	v := float64(n) / float64(gib)
	if v >= 10 {
		return fmt.Sprintf("%.0f GB", v)
	}
	return strings.TrimSuffix(strconv.FormatFloat(math.Round(v*10)/10, 'f', 1, 64), ".0") + " GB"
}

// llamaLeastContext is the smallest context a text model is started with. A
// turn opens with about 14,000 tokens of instructions and tools, so less
// leaves no room for the conversation itself.
const llamaLeastContext = 32768

// LlamaContextFor is the context a text model is started with here. Its own
// limit is often far above what the memory can hold, so the context grows
// only while the conversation fits beside the model: on the graphics card
// when the model fits there, else in half of what the model leaves free.
// perToken is the memory one token of context takes, 0 when unknown.
func LlamaContextFor(m LlamaMachine, trained int, sizeBytes, perToken int64) int {
	room := (llamaRoom(m) - sizeBytes) / 2
	if g, ok := m.BestGPU(); ok && !m.unified() && g.MemoryBytes >= sizeBytes+gib {
		room = g.MemoryBytes - sizeBytes - gib
	}
	want := llamaLeastContext
	for _, step := range []int{131072, 65536} {
		if perToken > 0 && int64(step)*perToken <= room {
			want = step
			break
		}
	}
	if trained > 0 {
		want = min(want, trained)
	}
	return want
}

// --- Ports ------------------------------------------------------------------

// LlamaInstalledRuntime is one llama.cpp on disk.
type LlamaInstalledRuntime struct {
	ID          string // folder name, unique on disk
	Build       LlamaBuild
	Version     string
	Tag         string // "b13865", or the git ref a source build came from
	Commit      string
	Path        string // the llama-server program
	InstalledAt time.Time
	// Reason is "" when it starts here, else why it does not.
	Reason string
}

// Usable reports a runtime that started here.
func (r LlamaInstalledRuntime) Usable() bool { return r.Path != "" && r.Reason == "" }

// LlamaProgress is one step of a long job.
type LlamaProgress struct {
	Phase   string
	Done    int64
	Total   int64
	Message string
}

// Job phases, in the order they occur.
const (
	LlamaPhaseQueued   = "queued"
	LlamaPhasePrepare  = "prepare"
	LlamaPhaseDownload = "download"
	LlamaPhaseVerify   = "verify"
	LlamaPhaseExtract  = "extract"
	LlamaPhaseCheck    = "check"
	LlamaPhaseFetch    = "fetch"
	LlamaPhaseBuild    = "build"
	LlamaPhaseDone     = "done"
	LlamaPhaseFailed   = "failed"
	LlamaPhaseStopped  = "stopped"
)

// LlamaToolchain is what a build from source finds on this computer.
type LlamaToolchain struct {
	Ready bool
	Found []string
	// Missing names each tool that is not there, with how to get it.
	Missing []LlamaMissingTool
}

// LlamaMissingTool is one tool a source build needs.
type LlamaMissingTool struct {
	Name string
	Hint string
}

// LlamaRuntimes manages the llama.cpp programs on disk.
type LlamaRuntimes interface {
	// Latest asks which build is current.
	Latest(ctx context.Context) (LlamaRelease, error)
	// Installed lists what is on disk, newest first.
	Installed() []LlamaInstalledRuntime
	// Active is the one in use; ok is false when there is none.
	Active() (LlamaInstalledRuntime, bool)
	// Install downloads, verifies, and starts one official build once before
	// making it active. tag "" means the latest.
	Install(ctx context.Context, build LlamaBuild, tag, driverCUDA string, report func(LlamaProgress)) (LlamaInstalledRuntime, error)
	// Toolchain reports whether a source build can run here.
	Toolchain(ctx context.Context) LlamaToolchain
	// BuildFromGit builds ref of the official repository.
	BuildFromGit(ctx context.Context, ref string, build LlamaBuild, report func(LlamaProgress)) (LlamaInstalledRuntime, error)
	Use(id string) error
	Remove(id string) error
}

// LlamaServerSpec is how the server is started.
type LlamaServerSpec struct {
	Program     string
	Preset      string // the model list; the server runs in its folder
	APIKey      string
	IdleSeconds int // 0 keeps models loaded
	MaxLoaded   int // 0 means no limit
	Port        int // taken when it is free, else another one
}

// Server states.
const (
	LlamaServerOff      = "off"
	LlamaServerStarting = "starting"
	LlamaServerRunning  = "running"
	LlamaServerFailed   = "failed"
)

// LlamaServerState is where the server process stands.
type LlamaServerState struct {
	State  string // one of the LlamaServer… states
	Port   int
	Reason string
}

// LlamaLoad is one model's state inside the running server.
type LlamaLoad struct {
	State string // "unloaded" | "loading" | "loaded" | "sleeping" | "failed"
}

// LlamaServer runs the one llama-server process.
type LlamaServer interface {
	// Start starts or restarts the server with spec and keeps it running.
	Start(spec LlamaServerSpec) error
	Stop()
	State() LlamaServerState
	// Loads reads each model's state from the running server.
	Loads(ctx context.Context) (map[string]LlamaLoad, error)
	// Watch sets who hears about each change of state.
	Watch(func(LlamaServerState))
	// Load starts one model and waits until it answers. The error says why
	// it did not, in the engine's own words.
	Load(ctx context.Context, id string) error
	// Reload makes the server read its preset again without a restart.
	Reload(ctx context.Context) error
	// Unload frees one model's memory and waits for its files to be closed.
	Unload(ctx context.Context, id string) error
	// Log is the end of the server's own output.
	Log(maxBytes int) string
}

// LlamaModelFile is one file of an installed model.
type LlamaModelFile struct {
	Name   string // path inside the repository
	Path   string // where it already is, for a file the owner keeps elsewhere
	Role   string // "model" | "projector"
	Size   int64
	SHA256 string
}

// LlamaModel is one model on this computer.
type LlamaModel struct {
	ID           string
	Kind         LlamaKind
	Label        string
	Repo         string
	Revision     string
	Files        []LlamaModelFile
	Licence      string
	Architecture string
	TrainContext int
	// ContextBytes is the memory one token of context takes, 0 when the file
	// does not say.
	ContextBytes  int64
	Context       int // 0 means decided by this computer's memory
	Dimensions    int
	QueryPrefix   string
	PassagePrefix string
	Vision        bool
	AddedAt       time.Time
	// Complete is false while files are still missing.
	Complete bool
	// HaveBytes is what is on disk so far.
	HaveBytes int64
	// Problem says why a complete model cannot be used, "" when it can.
	Problem string
}

// SizeBytes is the model's whole size.
func (m LlamaModel) SizeBytes() int64 {
	var n int64
	for _, f := range m.Files {
		n += f.Size
	}
	return n
}

// LlamaModels keeps the model files on disk.
type LlamaModels interface {
	List() []LlamaModel
	Get(id string) (LlamaModel, bool)
	// Save writes the model's record.
	Save(m LlamaModel) error
	// Fetch downloads what is missing, resuming a partial file, and verifies
	// each file. url answers a file's address.
	Fetch(ctx context.Context, id string, url func(LlamaModelFile) string, report func(LlamaProgress)) (LlamaModel, error)
	// Inspect reads what a model's files say and saves it.
	Inspect(id string) (LlamaModel, error)
	Remove(id string) error
	// WritePreset writes the server's model list and answers its path.
	WritePreset(models []LlamaPresetModel) (string, error)
}

// LlamaPresetModel is one model as the server is told about it.
type LlamaPresetModel struct {
	Model   LlamaModel
	Context int
}

// LlamaGGUF is what a model file says about itself.
type LlamaGGUF struct {
	Architecture string
	Name         string
	Context      int
	Dimensions   int
	ContextBytes int64 // memory for one token of context, 0 when unknown
	Pooling      int   // -1 when the file names none
	Decision     bool
	Scores       bool // it has the head that scores a text
	Projector    bool
	AudioInput   bool
	AudioOutput  bool
	VisionInput  bool
	ChatTemplate bool
}

// GGUF pooling types, as llama.cpp numbers them.
const (
	poolingNone = 0
	poolingRank = 4
)

// Kind works out what the model is for. projector is what its companion file
// says, nil when it has none. ok is false when the file is no model to run.
func (g LlamaGGUF) Kind(projector *LlamaGGUF) (LlamaKind, bool) {
	switch {
	case g.Projector:
		return "", false
	case g.Decision:
		return LlamaDecision, true
	case g.Pooling == poolingRank, g.Scores:
		return LlamaRerank, true
	case g.Pooling > poolingNone:
		return LlamaEmbedding, true
	case projector != nil && projector.AudioOutput:
		return LlamaTTS, true
	// An audio-only projector is a listener. One that also sees belongs to a
	// chat model that can take sound as well.
	case projector != nil && projector.AudioInput && !projector.VisionInput:
		return LlamaSTT, true
	}
	return LlamaLLM, true
}

// LlamaRepoFile is one file of a Hugging Face repository.
type LlamaRepoFile struct {
	Name   string
	Size   int64
	SHA256 string
}

// LlamaRepo is a Hugging Face repository that may hold GGUF models.
type LlamaRepo struct {
	ID           string
	Revision     string
	Licence      string
	Gated        bool
	Pipeline     string
	Tags         []string
	Downloads    int64
	Likes        int64
	UpdatedAt    time.Time
	Architecture string
	Context      int
	Parameters   int64
	Files        []LlamaRepoFile // nil in a search answer
}

// LlamaSearch is one page of a catalog search.
type LlamaSearch struct {
	Kind   LlamaKind
	Query  string
	Cursor string
}

// LlamaHub reads the Hugging Face catalog.
type LlamaHub interface {
	Search(ctx context.Context, s LlamaSearch) (repos []LlamaRepo, next string, err error)
	Repo(ctx context.Context, id string) (LlamaRepo, error)
	FileURL(repo, revision, name string) string
}

// LlamaMachineProbe reads what this computer has.
type LlamaMachineProbe interface {
	Machine(ctx context.Context) LlamaMachine
}

// LlamaNeighbour is a llama-server someone else started on this computer.
type LlamaNeighbour struct {
	Endpoint string
	Models   int
}
