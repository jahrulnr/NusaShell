package appllama

import (
	"context"
	"slices"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// GPUStatus is one graphics card on screen.
type GPUStatus struct {
	Name        string `json:"name"`
	MemoryBytes int64  `json:"memoryBytes"`
}

// MachineStatus is what this computer has.
type MachineStatus struct {
	OS            string      `json:"os"`
	Arch          string      `json:"arch"`
	CPU           string      `json:"cpu"`
	Cores         int         `json:"cores"`
	MemoryBytes   int64       `json:"memoryBytes"`
	DiskFreeBytes int64       `json:"diskFreeBytes"`
	GPUs          []GPUStatus `json:"gpus"`
	// Graphics reports one that is fast enough to answer a chat; the small
	// one inside a processor is not.
	Graphics bool `json:"graphics"`
}

// BuildStatus is one official build that can be chosen.
type BuildStatus struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Recommended bool   `json:"recommended"`
}

// VersionStatus is one llama.cpp on disk.
type VersionStatus struct {
	ID          string     `json:"id"`
	Build       string     `json:"build"`
	BuildLabel  string     `json:"buildLabel"`
	Version     string     `json:"version"`
	Tag         string     `json:"tag"`
	Commit      string     `json:"commit"`
	Active      bool       `json:"active"`
	Usable      bool       `json:"usable"`
	Reason      string     `json:"reason"`
	InstalledAt *time.Time `json:"installedAt"`
}

// LatestStatus is the current published version.
type LatestStatus struct {
	Version   string    `json:"version"`
	Tag       string    `json:"tag"`
	CheckedAt time.Time `json:"checkedAt"`
}

// ServerStatus is where the server stands.
type ServerStatus struct {
	State  string `json:"state"`
	Port   int    `json:"port"`
	Reason string `json:"reason"`
}

// RuntimeStatus is the engine's half of the status.
type RuntimeStatus struct {
	Installed       bool            `json:"installed"`
	Versions        []VersionStatus `json:"versions"`
	Builds          []BuildStatus   `json:"builds"`
	BuildReason     string          `json:"buildReason"`
	Latest          *LatestStatus   `json:"latest"`
	UpdateAvailable bool            `json:"updateAvailable"`
	Server          ServerStatus    `json:"server"`
	Enabled         bool            `json:"enabled"`
	IdleMinutes     int             `json:"idleMinutes"`
	MaxLoaded       int             `json:"maxLoaded"`
	MaxLoadedAuto   int             `json:"maxLoadedAuto"`
}

// ModelStatus is one installed model.
type ModelStatus struct {
	ID           string   `json:"id"`
	Kind         string   `json:"kind"`
	Label        string   `json:"label"`
	Repo         string   `json:"repo"`
	Path         string   `json:"path"` // a file the owner keeps elsewhere
	Licence      string   `json:"licence"`
	SizeBytes    int64    `json:"sizeBytes"`
	HaveBytes    int64    `json:"haveBytes"`
	State        string   `json:"state"` // "ready" | "partial" | "problem"
	Problem      string   `json:"problem"`
	Load         string   `json:"load"` // the server's word for it, "" when it does not run
	Roles        []string `json:"roles"`
	Context      int      `json:"context"`      // what it runs with here
	ContextSet   int      `json:"contextSet"`   // the owner's own figure, 0 for automatic
	ContextLimit int      `json:"contextLimit"` // the model's own limit
	// ContextBytes is the memory one token of context takes, 0 when unknown.
	ContextBytes int64 `json:"contextBytes"`
	Dimensions   int   `json:"dimensions"`
	Images       bool  `json:"images"` // it can look at pictures
}

// FitStatus is how a model would do here.
type FitStatus struct {
	Level  string `json:"level"`
	Reason string `json:"reason"`
}

// PickStatus is one recommended model.
type PickStatus struct {
	Kind        string    `json:"kind"`
	Repo        string    `json:"repo"`
	Page        string    `json:"page"` // the model's own page, owner/name
	Quant       string    `json:"quant"`
	Label       string    `json:"label"`
	SizeBytes   int64     `json:"sizeBytes"`
	Licence     string    `json:"licence"`
	Languages   string    `json:"languages"`
	Speaks      string    `json:"speaks"` // the one language it was made for
	Limit       string    `json:"limit"`
	Fit         FitStatus `json:"fit"`
	Recommended bool      `json:"recommended"`
	InstalledID string    `json:"installedId"`
}

// Status is the whole local-models surface for GET /api/llama.
type Status struct {
	ProviderID string        `json:"providerId"`
	Machine    MachineStatus `json:"machine"`
	Runtime    RuntimeStatus `json:"runtime"`
	Models     []ModelStatus `json:"models"`
	Picks      []PickStatus  `json:"picks"`
	Jobs       []Job         `json:"jobs"`
}

// Status reads everything at once. It asks nothing of the internet.
func (a *App) Status(ctx context.Context) (Status, error) {
	m := a.d.Machine.Machine(ctx)
	settings := a.d.Settings()
	out := Status{
		ProviderID: dservice.LlamaProviderID,
		Machine: MachineStatus{
			OS: m.OS, Arch: m.Arch, CPU: m.CPU, Cores: m.Cores, MemoryBytes: m.MemoryBytes,
			DiskFreeBytes: m.DiskFreeBytes, GPUs: []GPUStatus{}, Graphics: m.HasGraphics(),
		},
		Models: []ModelStatus{}, Picks: []PickStatus{}, Jobs: a.jobs.snapshot(),
	}
	for _, g := range m.GPUs {
		out.Machine.GPUs = append(out.Machine.GPUs, GPUStatus{Name: g.Name, MemoryBytes: g.MemoryBytes})
	}
	out.Runtime = a.runtimeStatus(m, settings)

	lctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	loads, _ := a.d.Server.Loads(lctx)
	cancel()
	all, _ := a.d.Roles.All()
	installed := map[string]string{} // repository and quantization → id
	for _, model := range a.d.Models.List() {
		s := ModelStatus{
			ID: model.ID, Kind: string(model.Kind), Label: model.Label, Repo: model.Repo, Licence: model.Licence,
			SizeBytes: model.SizeBytes(), HaveBytes: model.HaveBytes, State: "ready", Problem: model.Problem,
			Load: loads[model.ID].State, Roles: []string{}, Dimensions: model.Dimensions, Images: model.Vision,
			Context: contextFor(m, model), ContextSet: model.Context, ContextLimit: model.TrainContext, ContextBytes: model.ContextBytes,
		}
		switch {
		case !model.Complete && model.Files[0].Path != "":
			s.State, s.Problem = "problem", "The file "+model.Files[0].Path+" is no longer there."
		case !model.Complete:
			s.State = "partial"
		case model.Problem != "":
			s.State = "problem"
		}
		for role, as := range all {
			if as.Provider == dservice.LlamaProviderID && as.Model == model.ID {
				s.Roles = append(s.Roles, role)
			}
		}
		slices.Sort(s.Roles)
		if len(model.Files) > 0 {
			s.Path = model.Files[0].Path
			installed[model.Repo+" "+dservice.LlamaQuant(model.Files[0].Name)] = model.ID
		}
		out.Models = append(out.Models, s)
	}
	for _, p := range dservice.RankLlamaPicks(m) {
		out.Picks = append(out.Picks, PickStatus{
			Kind: string(p.Kind), Repo: p.Repo, Quant: p.Quant, Label: p.Label, SizeBytes: p.SizeBytes,
			Licence: p.Licence, Languages: p.Languages, Speaks: p.Speaks, Page: p.Page, Limit: p.Limit,
			Fit:         FitStatus{Level: string(p.Fit.Level), Reason: p.Fit.Reason},
			Recommended: p.Recommended, InstalledID: installed[p.Repo+" "+p.Quant],
		})
	}
	return out, nil
}

func (a *App) runtimeStatus(m dservice.LlamaMachine, settings Settings) RuntimeStatus {
	st := a.d.Server.State()
	out := RuntimeStatus{
		Versions: []VersionStatus{}, Builds: []BuildStatus{},
		Server:  ServerStatus{State: st.State, Port: st.Port, Reason: st.Reason},
		Enabled: settings.Enabled, IdleMinutes: settings.IdleMinutes, MaxLoaded: settings.MaxLoaded,
		MaxLoadedAuto: maxLoaded(Settings{}, m),
	}
	best, reason, _ := dservice.RecommendLlamaBuild(m)
	out.BuildReason = reason
	for _, b := range dservice.LlamaBuildsFor(m.OS, m.Arch) {
		out.Builds = append(out.Builds, BuildStatus{ID: string(b), Label: b.Label(), Recommended: b == best})
	}
	active, _ := a.d.Runtimes.Active()
	for _, r := range a.d.Runtimes.Installed() {
		v := VersionStatus{
			ID: r.ID, Build: string(r.Build), BuildLabel: r.Build.Label(), Version: r.Version, Tag: r.Tag, Commit: r.Commit,
			Active: r.ID == active.ID, Usable: r.Usable(), Reason: r.Reason,
		}
		if !r.InstalledAt.IsZero() {
			at := r.InstalledAt
			v.InstalledAt = &at
		}
		out.Installed = out.Installed || v.Active && v.Usable
		out.Versions = append(out.Versions, v)
	}
	a.latestMu.Lock()
	latest, at := a.latest, a.latestAt
	a.latestMu.Unlock()
	if latest.Tag != "" {
		out.Latest = &LatestStatus{Version: latest.Version, Tag: latest.Tag, CheckedAt: at}
		// Only an official build is behind a release; the owner's own and a
		// build from git follow their own line.
		official := active.Build != dservice.LlamaBuildSource && active.Build != dservice.LlamaBuildSystem && active.ID != ""
		out.UpdateAvailable = official && newer(latest.Tag, active.Tag)
	}
	return out
}

// newer compares build numbers such as b13865.
func newer(a, b string) bool { return len(a) > len(b) || (len(a) == len(b) && a > b) }

// --- The catalog ------------------------------------------------------------------

// RepoStatus is one repository found on Hugging Face.
type RepoStatus struct {
	ID            string    `json:"id"`
	Licence       string    `json:"licence"`
	NonCommercial bool      `json:"nonCommercial"`
	Gated         bool      `json:"gated"`
	Downloads     int64     `json:"downloads"`
	Likes         int64     `json:"likes"`
	UpdatedAt     time.Time `json:"updatedAt"`
	Parameters    int64     `json:"parameters"`
	Context       int       `json:"context"`
	Architecture  string    `json:"architecture"`
}

// VariantStatus is one version of a model that can be installed.
type VariantStatus struct {
	Quant       string    `json:"quant"`
	SizeBytes   int64     `json:"sizeBytes"`
	Files       int       `json:"files"`
	Fit         FitStatus `json:"fit"`
	Default     bool      `json:"default"`
	InstalledID string    `json:"installedId"`
}

// SearchResult is one page of the catalog.
type SearchResult struct {
	Items []RepoStatus `json:"items"`
	Next  string       `json:"next"`
}

// RepoDetail is one repository with its versions.
type RepoDetail struct {
	RepoStatus
	Variants []VariantStatus `json:"variants"`
}

func repoStatus(r dservice.LlamaRepo) RepoStatus {
	return RepoStatus{
		ID: r.ID, Licence: r.Licence, NonCommercial: dservice.LlamaNonCommercial(r.Licence), Gated: r.Gated,
		Downloads: r.Downloads, Likes: r.Likes, UpdatedAt: r.UpdatedAt, Parameters: r.Parameters, Context: r.Context, Architecture: r.Architecture,
	}
}

// Search reads one page of Hugging Face for a tab. Typing a repository's
// name or pasting its address finds that one.
func (a *App) Search(ctx context.Context, kind, query, cursor string) (SearchResult, error) {
	k, ok := dservice.ParseLlamaKind(kind)
	if !ok {
		return SearchResult{}, apperror.New(400, "unknown kind of model", nil)
	}
	out := SearchResult{Items: []RepoStatus{}}
	if id, ok := dservice.ParseLlamaRepo(query); ok && cursor == "" {
		r, err := a.d.Hub.Repo(ctx, id)
		if err == nil {
			out.Items = append(out.Items, repoStatus(r))
			return out, nil
		}
		if apperror.As(err).StatusCode() != apperror.StatusNotFound {
			return out, err
		}
	}
	repos, next, err := a.d.Hub.Search(ctx, dservice.LlamaSearch{Kind: k, Query: query, Cursor: cursor})
	if err != nil {
		return out, err
	}
	for _, r := range repos {
		out.Items = append(out.Items, repoStatus(r))
	}
	out.Next = next
	return out, nil
}

// Repo reads one repository's versions, judged for this computer.
func (a *App) Repo(ctx context.Context, id, kind string) (RepoDetail, error) {
	repoID, ok := dservice.ParseLlamaRepo(id)
	if !ok {
		return RepoDetail{}, apperror.New(400, "Enter a Hugging Face model as owner/name.", nil)
	}
	k, ok := dservice.ParseLlamaKind(kind)
	if !ok {
		k = dservice.LlamaLLM
	}
	r, err := a.d.Hub.Repo(ctx, repoID)
	if err != nil {
		return RepoDetail{}, err
	}
	m := a.d.Machine.Machine(ctx)
	out := RepoDetail{RepoStatus: repoStatus(r), Variants: []VariantStatus{}}
	variants := dservice.LlamaVariants(r.Files)
	def := dservice.DefaultLlamaVariant(m, k, variants)
	for i, v := range variants {
		pick, _ := dservice.LlamaPickFor(r.ID, v.Quant)
		fit := dservice.FitLlamaModel(m, k, v.SizeBytes(), pick.ActiveBytes)
		s := VariantStatus{
			Quant: v.Quant, SizeBytes: v.SizeBytes(), Files: len(v.Files), Default: i == def,
			Fit: FitStatus{Level: string(fit.Level), Reason: fit.Reason},
		}
		for _, have := range a.d.Models.List() {
			if have.Repo == r.ID && len(have.Files) > 0 && have.Files[0].Name == v.Files[0].Name {
				s.InstalledID = have.ID
			}
		}
		out.Variants = append(out.Variants, s)
	}
	return out, nil
}

// Neighbour is a llama-server someone else runs on this computer.
type Neighbour struct {
	Endpoint string `json:"endpoint"`
	Models   int    `json:"models"`
}

// Neighbours looks for other llama-servers here.
func (a *App) Neighbours(ctx context.Context) []Neighbour {
	out := []Neighbour{}
	if a.d.Neighbours == nil {
		return out
	}
	for _, n := range a.d.Neighbours(ctx, a.d.Server.State().Port) {
		out = append(out, Neighbour(n))
	}
	return out
}
