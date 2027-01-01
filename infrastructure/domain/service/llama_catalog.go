package service

import (
	"cmp"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// LlamaPick is one model this app recommends trying first. The list is
// short on purpose: each entry is a public repository without a sign-in,
// with a licence that allows everyday use. Sizes are for choosing; the exact
// files, sizes, and checksums come from Hugging Face when it is installed.
type LlamaPick struct {
	Kind  LlamaKind
	Repo  string // where the GGUF files are
	Page  string // the model's own page on Hugging Face, where its maker describes it
	Quant string // which of the repository's files, by its quantization
	Label string
	// SizeBytes is the whole download. ActiveBytes is the part read for each
	// word, smaller for a mixture-of-experts model; 0 means all of it.
	SizeBytes     int64
	ActiveBytes   int64
	Licence       string
	Languages     string
	Limit         string // a fact that rules a use out, "" when there is none
	QueryPrefix   string // put before a search, for models trained with one
	PassagePrefix string // put before a stored text, same reason
	// Speaks is the language code this model was made for, "" for a model
	// that is not about one language.
	Speaks string
}

const mib = int64(1) << 20

// LlamaPicks is the suggested list. It states facts and judges no model:
// what one can do is for its own page on Hugging Face to say. Within a kind
// the order decides between models that fit equally well: the lightest first
// for the small jobs around a chat, the largest first for chat itself.
var LlamaPicks = []LlamaPick{
	{
		Kind: LlamaEmbedding, Repo: "hotchpotch/bekko-embedding-v1-a8m-GGUF", Page: "hotchpotch/bekko-embedding-v1-a8m", Quant: "Q8_0",
		Label: "Bekko Embedding", SizeBytes: 119 * 1000 * 1000, Licence: "MIT", Languages: "100+ languages",
	},
	{
		Kind: LlamaEmbedding, Repo: "akal-lm/Akal-Embed-GGUF", Page: "akal-lm/Akal-Embed-GGUF", Speaks: "id", Quant: "Q8_0",
		Label: "Akal Embed", SizeBytes: 132 * 1000 * 1000, Licence: "Apache 2.0", Languages: "Indonesian, English",
		Limit:       "Reads only the first 512 tokens of each text, about a page. The rest is left out.",
		QueryPrefix: "query: ", PassagePrefix: "passage: ",
	},
	{
		Kind: LlamaEmbedding, Repo: "gpustack/bge-m3-GGUF", Page: "BAAI/bge-m3", Quant: "Q8_0",
		Label: "BGE-M3", SizeBytes: 635 * 1000 * 1000, Licence: "MIT", Languages: "100+ languages",
	},
	{
		Kind: LlamaRerank, Repo: "Q-P1NG/multilingual-reranker-small-GGUF", Page: "Horizon-Labs/multilingual-reranker-small", Quant: "Q8_0",
		Label: "Multilingual Reranker small", SizeBytes: 164358208, Licence: "Apache 2.0", Languages: "7 languages",
	},
	{
		Kind: LlamaRerank, Repo: "akal-lm/Akal-Rerank-GGUF", Page: "akal-lm/Akal-Rerank-GGUF", Speaks: "id", Quant: "Q8_0",
		Label: "Akal Rerank", SizeBytes: 133 * 1000 * 1000, Licence: "Apache 2.0", Languages: "Indonesian, English",
		Limit: "Reads only the first 512 tokens of a question together with one text. The rest of that text is left out.",
	},
	{
		Kind: LlamaDecision, Repo: "ggml-org/Julia-1-GGUF", Page: "SupersonicLabs/Julia-1", Quant: "Q8_0",
		Label: "Julia 1", SizeBytes: 168 * 1000 * 1000, Licence: "Apache 2.0", Languages: "Multilingual",
	},
	{
		Kind: LlamaSTT, Repo: "ggml-org/Qwen3-ASR-0.6B-GGUF", Page: "Qwen/Qwen3-ASR-0.6B", Quant: "Q8_0",
		Label: "Qwen3 ASR 0.6B", SizeBytes: 1010 * 1000 * 1000, Licence: "Apache 2.0", Languages: "30 languages",
	},
	{
		Kind: LlamaTTS, Repo: "ggml-org/Kokoro-82M-GGUF", Page: "hexgrad/Kokoro-82M", Quant: "F32",
		Label: "Kokoro 82M", SizeBytes: 330 * 1000 * 1000, Licence: "Apache 2.0", Languages: "English",
		Limit: "Speaks English only here. For Indonesian, use an offline voice in Settings → Models → Audio.",
	},
	{
		Kind: LlamaLLM, Repo: "ggml-org/gemma-4-26B-A4B-it-GGUF", Page: "google/gemma-4-26B-A4B-it", Quant: "Q4_0",
		Label: "Gemma 4 26B", SizeBytes: 14600 * 1000 * 1000, ActiveBytes: 3 * gib, Licence: "Apache 2.0", Languages: "35+ languages",
	},
	{
		Kind: LlamaLLM, Repo: "unsloth/Qwen3.5-9B-GGUF", Page: "Qwen/Qwen3.5-9B", Quant: "Q4_K_M",
		Label: "Qwen3.5 9B", SizeBytes: 6600 * 1000 * 1000, Licence: "Apache 2.0", Languages: "201 languages",
	},
	{
		Kind: LlamaLLM, Repo: "bartowski/Tiiny_OpenFrogNano-4B-GGUF", Page: "Tiiny/OpenFrogNano-4B", Quant: "Q4_K_M",
		Label: "OpenFrogNano 4B", SizeBytes: 3420 * 1000 * 1000, Licence: "Apache 2.0", Languages: "English",
	},
	{
		Kind: LlamaLLM, Repo: "XHToken/Spark-X2.6-4B-GGUF", Page: "XHToken/Spark-X2.6-4B", Quant: "Q4_K_M",
		Label: "Spark X2.6 4B", SizeBytes: 3540 * 1000 * 1000, Licence: "Apache 2.0", Languages: "English, Chinese",
	},
	{
		Kind: LlamaLLM, Repo: "unsloth/Qwen3.5-4B-GGUF", Page: "Qwen/Qwen3.5-4B", Quant: "Q4_K_M",
		Label: "Qwen3.5 4B", SizeBytes: 3420 * 1000 * 1000, Licence: "Apache 2.0", Languages: "201 languages",
	},
}

// LlamaRankedPick is a pick judged against this computer.
type LlamaRankedPick struct {
	LlamaPick
	Fit         LlamaFit
	Recommended bool
}

// fitOrder sorts levels from the best to the worst.
var fitOrder = map[LlamaFitLevel]int{
	LlamaFitGood: 0, LlamaFitUnknown: 1, LlamaFitSlow: 2, LlamaFitTight: 3, LlamaFitTooBig: 4,
}

// RankLlamaPicks judges every pick for this computer and marks at most one
// per kind as recommended: the first that does well here. Where none does,
// nothing is recommended, so a small computer is not sent to a model that
// would stall it.
func RankLlamaPicks(m LlamaMachine) []LlamaRankedPick {
	out := make([]LlamaRankedPick, 0, len(LlamaPicks))
	for _, kind := range LlamaKinds {
		var of []LlamaRankedPick
		for _, p := range LlamaPicks {
			if p.Kind == kind {
				of = append(of, LlamaRankedPick{LlamaPick: p, Fit: FitLlamaModel(m, p.Kind, p.SizeBytes, p.ActiveBytes)})
			}
		}
		slices.SortStableFunc(of, func(a, b LlamaRankedPick) int {
			return cmp.Compare(fitOrder[a.Fit.Level], fitOrder[b.Fit.Level])
		})
		if len(of) > 0 && (of[0].Fit.Level == LlamaFitGood || (of[0].Fit.Level == LlamaFitUnknown && kind != LlamaLLM)) {
			of[0].Recommended = true
		}
		out = append(out, of...)
	}
	return out
}

// LlamaPickFor finds the pick a repository and quantization belong to.
func LlamaPickFor(repo, quant string) (LlamaPick, bool) {
	for _, p := range LlamaPicks {
		if strings.EqualFold(p.Repo, repo) && (quant == "" || strings.EqualFold(p.Quant, quant)) {
			return p, true
		}
	}
	return LlamaPick{}, false
}

// --- A repository's files ---------------------------------------------------

// LlamaVariant is one installable choice in a repository: one quantization,
// with every file it needs.
type LlamaVariant struct {
	Quant string // "Q4_K_M"; the file name when it names none
	Files []LlamaModelFile
}

// SizeBytes is the whole download.
func (v LlamaVariant) SizeBytes() int64 {
	var n int64
	for _, f := range v.Files {
		n += f.Size
	}
	return n
}

var (
	quantPattern = regexp.MustCompile(`(?i)(?:^|[-_.])((?:UD-)?(?:IQ\d(?:_[A-Z0-9]+)*|Q\d(?:_[A-Z0-9]+)*|BF16|F16|F32|TQ\d_\d|MXFP4(?:_MOE)?))(?:$|[-_.])`)
	shardPattern = regexp.MustCompile(`(?i)-(\d{5})-of-(\d{5})\.gguf$`)
	// helperPattern marks files that only speed another model up.
	helperPattern = regexp.MustCompile(`(?i)(^|[-_.])(mtp|dflash|eagle\d?|draft|imatrix)([-_.]|$)`)
)

// LlamaQuant reads the quantization out of a file name, "" when it has none.
func LlamaQuant(name string) string {
	base := strings.TrimSuffix(path.Base(name), path.Ext(name))
	base = shardPattern.ReplaceAllString(base+".gguf", "")
	base = strings.TrimSuffix(base, ".gguf")
	m := quantPattern.FindAllStringSubmatch(base, -1)
	if len(m) == 0 {
		return ""
	}
	return strings.ToUpper(m[len(m)-1][1])
}

// LlamaVariants groups a repository's files into what can be installed: the
// parts of a split model together, and with each the companion file it needs
// for pictures or sound. A split model with a part missing is left out.
func LlamaVariants(files []LlamaRepoFile) []LlamaVariant {
	var projectors []LlamaRepoFile
	type group struct {
		files []LlamaRepoFile
		parts int
	}
	groups := map[string]*group{}
	var order []string
	for _, f := range files {
		base := path.Base(f.Name)
		if !strings.EqualFold(path.Ext(base), ".gguf") {
			continue
		}
		if strings.Contains(strings.ToLower(base), "mmproj") {
			projectors = append(projectors, f)
			continue
		}
		if helperPattern.MatchString(strings.TrimSuffix(base, path.Ext(base))) {
			continue
		}
		key, parts := f.Name, 1
		if m := shardPattern.FindStringSubmatch(f.Name); m != nil {
			key = shardPattern.ReplaceAllString(f.Name, "")
			parts, _ = strconv.Atoi(m[2])
		}
		g := groups[key]
		if g == nil {
			g = &group{parts: parts}
			groups[key] = g
			order = append(order, key)
		}
		g.files = append(g.files, f)
	}
	var out []LlamaVariant
	for _, key := range order {
		g := groups[key]
		if len(g.files) != g.parts {
			continue
		}
		slices.SortFunc(g.files, func(a, b LlamaRepoFile) int { return strings.Compare(a.Name, b.Name) })
		v := LlamaVariant{Quant: LlamaQuant(g.files[0].Name)}
		if v.Quant == "" {
			v.Quant = strings.TrimSuffix(path.Base(key), ".gguf")
		}
		for _, f := range g.files {
			v.Files = append(v.Files, LlamaModelFile{Name: f.Name, Role: "model", Size: f.Size, SHA256: f.SHA256})
		}
		if p, ok := projectorFor(projectors, v.Quant); ok {
			v.Files = append(v.Files, LlamaModelFile{Name: p.Name, Role: "projector", Size: p.Size, SHA256: p.SHA256})
		}
		out = append(out, v)
	}
	slices.SortStableFunc(out, func(a, b LlamaVariant) int { return cmp.Compare(a.SizeBytes(), b.SizeBytes()) })
	return out
}

// projectorFor picks the companion file: the one of the same quantization,
// else the smallest that keeps its quality, else any.
func projectorFor(list []LlamaRepoFile, quant string) (LlamaRepoFile, bool) {
	for _, want := range []string{quant, "Q8_0", "F16", "BF16", "F32"} {
		for _, p := range list {
			if want != "" && LlamaQuant(p.Name) == want {
				return p, true
			}
		}
	}
	if len(list) > 0 {
		return list[0], true
	}
	return LlamaRepoFile{}, false
}

// DefaultLlamaVariant is the one preselected for a repository: the usual
// balance for its kind that does well here, else the smallest.
func DefaultLlamaVariant(m LlamaMachine, kind LlamaKind, variants []LlamaVariant) int {
	prefer := []string{"Q8_0", "F16", "BF16", "Q4_K_M"}
	if kind == LlamaLLM {
		prefer = []string{"Q4_K_M", "UD-Q4_K_XL", "Q4_0", "Q4_K_S", "Q5_K_M", "Q8_0"}
	}
	for _, q := range prefer {
		for i, v := range variants {
			if v.Quant == q && FitLlamaModel(m, kind, v.SizeBytes(), 0).Level != LlamaFitTooBig {
				return i
			}
		}
	}
	return 0
}

// --- Names ------------------------------------------------------------------

var unsafeID = regexp.MustCompile(`[^a-z0-9._-]+`)

// LlamaModelID is the name a model is served under: its file name, made safe
// for a folder on every system and for the server's own list.
func LlamaModelID(fileName string) string {
	base := strings.ToLower(path.Base(fileName))
	base = shardPattern.ReplaceAllString(base, "")
	base = strings.TrimSuffix(base, ".gguf")
	base = strings.Trim(unsafeID.ReplaceAllString(base, "-"), "-.")
	if len(base) > 96 {
		base = strings.Trim(base[:96], "-.")
	}
	if base == "" {
		base = "model"
	}
	// Windows keeps a few names for devices, whatever their extension.
	stem, _, _ := strings.Cut(base, ".")
	if slices.Contains([]string{"con", "prn", "aux", "nul", "com1", "com2", "com3", "com4", "lpt1", "lpt2", "lpt3"}, stem) {
		base = "model-" + base
	}
	return base
}

// LlamaModelLabel is a readable name for a repository without a pick.
func LlamaModelLabel(repo, quant string) string {
	name := repo[strings.LastIndex(repo, "/")+1:]
	for _, suffix := range []string{"-GGUF", "-gguf", "_GGUF", ".GGUF"} {
		name = strings.TrimSuffix(name, suffix)
	}
	name = strings.ReplaceAll(strings.ReplaceAll(name, "_", " "), "-", " ")
	if quant != "" {
		name += " " + quant
	}
	return name
}

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,95}/[A-Za-z0-9][A-Za-z0-9._-]{0,95}$`)

// ParseLlamaRepo reads a repository out of what the owner typed: its id, or
// the address of any of its pages.
func ParseLlamaRepo(s string) (string, bool) {
	s = strings.TrimSpace(s)
	rest, https := strings.CutPrefix(s, "https://")
	rest, http := strings.CutPrefix(rest, "http://")
	known := false
	for _, host := range []string{"huggingface.co/", "www.huggingface.co/", "hf.co/"} {
		if after, ok := strings.CutPrefix(rest, host); ok {
			rest, known = after, true
			break
		}
	}
	if (https || http) && !known {
		return "", false
	}
	s = rest
	parts := strings.Split(strings.Trim(s, "/"), "/")
	if len(parts) < 2 {
		return "", false
	}
	id := parts[0] + "/" + parts[1]
	id, _, _ = strings.Cut(id, "?")
	id, _, _ = strings.Cut(id, "#")
	if !repoPattern.MatchString(id) || strings.Contains(id, "..") {
		return "", false
	}
	return id, true
}

// LlamaNonCommercial reports a licence that forbids some everyday uses, so
// the screen can say so before the download.
func LlamaNonCommercial(licence string) bool {
	l := strings.ToLower(licence)
	return strings.Contains(l, "-nc") || strings.Contains(l, "noncommercial") || strings.Contains(l, "non-commercial") || strings.Contains(l, "research")
}
