package appllama

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// world is everything the app works with, kept in memory.
type world struct {
	mu sync.Mutex

	installed  []dservice.LlamaInstalledRuntime
	active     string
	installErr map[dservice.LlamaBuild]error

	models   map[string]dservice.LlamaModel
	fetchErr error
	gate     chan struct{} // downloads wait here when set
	kind     dservice.LlamaKind

	state    dservice.LlamaServerState
	watch    func(dservice.LlamaServerState)
	startErr map[string]error // by program
	loadErr  error
	starts   int

	repos map[string]dservice.LlamaRepo

	endpoint string
	synced   []ProviderModel
	syncs    int
	roles    map[string]Assignment
	settings Settings
}

func (w *world) Latest(context.Context) (dservice.LlamaRelease, error) {
	return dservice.LlamaRelease{Version: "1.3.0", Tag: "b2"}, nil
}
func (w *world) Installed() []dservice.LlamaInstalledRuntime {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.installed)
}
func (w *world) Active() (dservice.LlamaInstalledRuntime, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, r := range w.installed {
		if r.ID == w.active {
			return r, true
		}
	}
	return dservice.LlamaInstalledRuntime{}, false
}
func (w *world) Install(_ context.Context, build dservice.LlamaBuild, tag, _ string, _ func(dservice.LlamaProgress)) (dservice.LlamaInstalledRuntime, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.installErr[build]; err != nil {
		return dservice.LlamaInstalledRuntime{}, err
	}
	if tag == "" {
		tag = "b2"
	}
	r := dservice.LlamaInstalledRuntime{ID: tag + "-" + string(build), Build: build, Tag: tag, Path: "/bin/" + tag}
	w.installed = append(slices.DeleteFunc(w.installed, func(x dservice.LlamaInstalledRuntime) bool { return x.ID == r.ID }), r)
	w.active = r.ID
	return r, nil
}
func (w *world) Toolchain(context.Context) dservice.LlamaToolchain {
	return dservice.LlamaToolchain{Ready: true}
}
func (w *world) BuildFromGit(ctx context.Context, ref string, _ dservice.LlamaBuild, report func(dservice.LlamaProgress)) (dservice.LlamaInstalledRuntime, error) {
	return w.Install(ctx, dservice.LlamaBuildSource, ref, "", report)
}
func (w *world) Use(id string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.active = id
	return nil
}

// runtimes, models and server split one world into the three ports whose
// method names would clash.
type runtimes struct{ *world }

func (r runtimes) Remove(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.installed = slices.DeleteFunc(r.installed, func(x dservice.LlamaInstalledRuntime) bool { return x.ID == id })
	return nil
}

type store struct{ *world }

func (s store) List() []dservice.LlamaModel {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []dservice.LlamaModel
	for _, m := range s.models {
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b dservice.LlamaModel) int { return strings.Compare(a.ID, b.ID) })
	return out
}
func (s store) Get(id string) (dservice.LlamaModel, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.models[id]
	return m, ok
}
func (s store) Save(m dservice.LlamaModel) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.models[m.ID] = m
	return nil
}
func (s store) Fetch(ctx context.Context, id string, _ func(dservice.LlamaModelFile) string, _ func(dservice.LlamaProgress)) (dservice.LlamaModel, error) {
	if s.gate != nil {
		select {
		case <-s.gate:
		case <-ctx.Done():
			return dservice.LlamaModel{}, ctx.Err()
		}
	}
	m, _ := s.Get(id)
	if s.fetchErr != nil {
		return m, s.fetchErr
	}
	m.Complete, m.HaveBytes, m.Problem = true, m.SizeBytes(), ""
	if s.kind != "" {
		m.Kind = s.kind
	}
	return m, s.Save(m)
}
func (s store) Inspect(id string) (dservice.LlamaModel, error) {
	m, _ := s.Get(id)
	m.Complete = true
	return m, s.Save(m)
}
func (s store) Remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.models, id)
	return nil
}
func (s store) WritePreset([]dservice.LlamaPresetModel) (string, error) { return "models.ini", nil }

type process struct{ *world }

func (p process) Start(spec dservice.LlamaServerSpec) error {
	p.mu.Lock()
	p.starts++
	err := p.startErr[spec.Program]
	p.state = dservice.LlamaServerState{State: dservice.LlamaServerRunning, Port: spec.Port}
	if err != nil {
		p.state = dservice.LlamaServerState{State: dservice.LlamaServerFailed, Reason: err.Error()}
	}
	p.mu.Unlock()
	return err
}
func (p process) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state = dservice.LlamaServerState{State: dservice.LlamaServerOff}
}
func (p process) State() dservice.LlamaServerState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}
func (p process) Loads(context.Context) (map[string]dservice.LlamaLoad, error) { return nil, nil }
func (p process) Watch(fn func(dservice.LlamaServerState))                     { p.watch = fn }
func (p process) Load(context.Context, string) error                           { return p.loadErr }
func (p process) Reload(context.Context) error                                 { return nil }
func (p process) Unload(context.Context, string) error                         { return nil }
func (p process) Log(int) string                                               { return "" }

type hub struct{ *world }

func (h hub) Search(context.Context, dservice.LlamaSearch) ([]dservice.LlamaRepo, string, error) {
	return nil, "", nil
}
func (h hub) Repo(_ context.Context, id string) (dservice.LlamaRepo, error) {
	r, ok := h.repos[id]
	if !ok {
		return r, apperror.New(404, "Hugging Face has no such model.", nil)
	}
	return r, nil
}
func (h hub) FileURL(string, string, string) string { return "" }

type machine struct{ m dservice.LlamaMachine }

func (m machine) Machine(context.Context) dservice.LlamaMachine { return m.m }

type record struct{ *world }

func (r record) Endpoint(context.Context) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.endpoint
}
func (r record) Key(context.Context) (string, error) { return "key", nil }
func (r record) Sync(_ context.Context, endpoint string, models []ProviderModel) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.endpoint, r.synced = endpoint, models
	r.syncs++
	return nil
}
func (r record) Remove(context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.endpoint, r.synced = "", nil
	return nil
}

type roles struct{ *world }

func (r roles) All() (map[string]Assignment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]Assignment{}
	for k, v := range r.roles {
		out[k] = v
	}
	return out, nil
}
func (r roles) Assign(role, provider, model string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roles[role] = Assignment{Provider: provider, Model: model}
	return nil
}

var errNoDevice = errors.New("no device")

const gib = int64(1) << 30

func repo(id, file string, size int64) dservice.LlamaRepo {
	return dservice.LlamaRepo{ID: id, Files: []dservice.LlamaRepoFile{{Name: file, Size: size}}}
}

func newWorld(t *testing.T) (*world, *App) {
	t.Helper()
	w := &world{
		models: map[string]dservice.LlamaModel{}, roles: map[string]Assignment{}, installErr: map[dservice.LlamaBuild]error{},
		startErr: map[string]error{}, settings: Settings{Enabled: true, IdleMinutes: 5},
		state: dservice.LlamaServerState{State: dservice.LlamaServerOff},
		repos: map[string]dservice.LlamaRepo{
			"a/embed-GGUF": repo("a/embed-GGUF", "embed-Q8_0.gguf", 100<<20),
			"a/chat-GGUF":  repo("a/chat-GGUF", "chat-Q4_K_M.gguf", 3*gib),
			"a/huge-GGUF":  repo("a/huge-GGUF", "huge-Q4_K_M.gguf", 60*gib),
			"a/gated-GGUF": {ID: "a/gated-GGUF", Gated: true},
			"a/plain":      {ID: "a/plain"},
		},
	}
	a := New(Deps{
		Runtimes: runtimes{w}, Models: store{w}, Server: process{w}, Hub: hub{w},
		Machine:  machine{dservice.LlamaMachine{OS: "linux", Arch: "amd64", MemoryBytes: 16 * gib}},
		Provider: record{w}, Roles: roles{w}, Settings: func() Settings { return w.settings },
		NoDevice: func(err error) bool { return errors.Is(err, errNoDevice) },
	})
	t.Cleanup(a.Shutdown)
	return w, a
}

// settle waits until every job has ended.
func settle(t *testing.T, a *App) {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for {
		if _, busy := a.jobs.active(func(Job) bool { return true }); !busy {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("jobs still run: %+v", a.jobs.snapshot())
		}
		time.Sleep(time.Millisecond)
	}
}

func failure(a *App) string {
	for _, j := range a.jobs.snapshot() {
		if j.Phase == dservice.LlamaPhaseFailed {
			return j.Error
		}
	}
	return ""
}

func install(t *testing.T, a *App, req InstallRequest) {
	t.Helper()
	if _, err := a.InstallModel(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	settle(t, a)
}

func TestTheProviderAppearsOnceTheServerIsHealthy(t *testing.T) {
	w, a := newWorld(t)
	if _, err := a.InstallRuntime(t.Context(), "", ""); err != nil {
		t.Fatal(err)
	}
	settle(t, a)
	if w.endpoint == "" {
		t.Fatalf("no provider after a healthy install: %q", failure(a))
	}
	first := w.endpoint
	// Installing again changes nothing about it.
	if _, err := a.InstallRuntime(t.Context(), "", ""); err != nil {
		t.Fatal(err)
	}
	settle(t, a)
	if w.endpoint != first {
		t.Fatalf("a second install moved the provider from %s to %s", first, w.endpoint)
	}
}

func TestAFailedInstallLeavesNoProvider(t *testing.T) {
	for name, set := range map[string]func(*world){
		"the download fails":   func(w *world) { w.installErr[dservice.LlamaBuildCPU] = errors.New("no network") },
		"the server never ran": func(w *world) { w.startErr["/bin/b2"] = errors.New("illegal instruction") },
	} {
		t.Run(name, func(t *testing.T) {
			w, a := newWorld(t)
			set(w)
			if _, err := a.InstallRuntime(t.Context(), "", ""); err != nil {
				t.Fatal(err)
			}
			settle(t, a)
			if failure(a) == "" || w.endpoint != "" || w.syncs != 0 {
				t.Fatalf("failure %q, provider %q after %d writes", failure(a), w.endpoint, w.syncs)
			}
		})
	}
}

func TestTheProviderOutlivesAStopAndGoesWithTheLastVersion(t *testing.T) {
	w, a := newWorld(t)
	install(t, a, InstallRequest{Repo: "a/embed-GGUF", Kind: "embedding", Use: true})
	w.settings.Enabled = false
	if err := a.Apply(t.Context()); err != nil {
		t.Fatal(err)
	}
	if w.state.State != dservice.LlamaServerOff || w.endpoint == "" || len(w.synced) != 1 {
		t.Fatalf("switched off: server %s, provider %q with %d models", w.state.State, w.endpoint, len(w.synced))
	}
	w.settings.Enabled = true
	if err := a.Apply(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := a.RemoveRuntime(t.Context(), w.active); err != nil {
		t.Fatal(err)
	}
	if w.endpoint != "" {
		t.Fatal("the provider stayed after llama.cpp was removed")
	}
	if got := w.roles["embedding"].Model; got == "" {
		t.Fatal("removing llama.cpp took the role from the model that is still here")
	}
	if len(w.models) != 1 {
		t.Fatal("removing llama.cpp deleted a model")
	}
}

func TestAnUpdateThatDoesNotStartGoesBack(t *testing.T) {
	w, a := newWorld(t)
	if _, err := a.InstallRuntime(t.Context(), "cpu", "b1"); err != nil {
		t.Fatal(err)
	}
	settle(t, a)
	w.startErr["/bin/b2"] = errors.New("crashed")
	if _, err := a.InstallRuntime(t.Context(), "cpu", "b2"); err != nil {
		t.Fatal(err)
	}
	settle(t, a)
	if w.active != "b1-cpu" || w.state.State != dservice.LlamaServerRunning || w.endpoint == "" {
		t.Fatalf("active %s, server %s, provider %q", w.active, w.state.State, w.endpoint)
	}
	if !strings.Contains(failure(a), "back in use") {
		t.Fatalf("the owner reads %q", failure(a))
	}
}

func TestAGraphicsBuildWithoutACardFallsBackOnlyWhenNobodyChoseIt(t *testing.T) {
	w, a := newWorld(t)
	a.d.Machine = machine{dservice.LlamaMachine{OS: "linux", Arch: "amd64", MemoryBytes: 16 * gib, GPUs: []dservice.LlamaGPU{{Name: "RX 7600", Vendor: "amd", MemoryBytes: 8 * gib}}}}
	w.installErr[dservice.LlamaBuildVulkan] = errNoDevice
	if _, err := a.InstallRuntime(t.Context(), "", ""); err != nil {
		t.Fatal(err)
	}
	settle(t, a)
	if w.active != "b2-cpu" {
		t.Fatalf("automatic ended on %q: %s", w.active, failure(a))
	}
	if _, err := a.InstallRuntime(t.Context(), "vulkan", ""); err != nil {
		t.Fatal(err)
	}
	settle(t, a)
	if !strings.Contains(failure(a), "driver") || w.active != "b2-cpu" {
		t.Fatalf("a chosen build ended on %q with %q", w.active, failure(a))
	}
}

func TestAModelBringsLlamaAndTakesAFreeRole(t *testing.T) {
	w, a := newWorld(t)
	install(t, a, InstallRequest{Repo: "https://huggingface.co/a/embed-GGUF", Kind: "embedding", Use: true})
	if w.active == "" || w.roles["embedding"] != (Assignment{Provider: dservice.LlamaProviderID, Model: "embed-q8_0"}) {
		t.Fatalf("runtime %q, roles %+v, failure %q", w.active, w.roles, failure(a))
	}
	if len(w.synced) != 1 || w.synced[0].ID != "embed-q8_0" {
		t.Fatalf("the provider lists %+v", w.synced)
	}
}

func TestARoleSomethingElseDoesIsLeftAlone(t *testing.T) {
	w, a := newWorld(t)
	w.roles["embedding"] = Assignment{Provider: "openai", Model: "text-embedding-3"}
	install(t, a, InstallRequest{Repo: "a/embed-GGUF", Kind: "embedding", Use: true})
	if w.roles["embedding"].Provider != "openai" {
		t.Fatalf("roles %+v", w.roles)
	}
	w.kind = dservice.LlamaLLM
	install(t, a, InstallRequest{Repo: "a/chat-GGUF", Kind: "llm", Use: true})
	if _, taken := w.roles["threads"]; taken {
		t.Fatal("a chat model became the default by itself")
	}
}

func TestAModelThatDoesNotLoadIsNotOffered(t *testing.T) {
	w, a := newWorld(t)
	w.loadErr = errors.New("unknown model architecture: 'x'")
	install(t, a, InstallRequest{Repo: "a/embed-GGUF", Kind: "embedding", Use: true})
	if m := w.models["embed-q8_0"]; !strings.Contains(m.Problem, "unknown model architecture") {
		t.Fatalf("the model says %q", m.Problem)
	}
	if len(w.synced) != 0 || len(w.roles) != 0 {
		t.Fatalf("it is offered all the same: %+v, %+v", w.synced, w.roles)
	}
	w.loadErr = nil
	if _, err := a.ResumeModel(t.Context(), "embed-q8_0", true); err != nil {
		t.Fatal(err)
	}
	settle(t, a)
	if len(w.synced) != 1 || w.roles["embedding"].Model != "embed-q8_0" {
		t.Fatalf("checked again and well: %+v, %+v", w.synced, w.roles)
	}
}

func TestWhatCannotBeInstalledSaysWhy(t *testing.T) {
	_, a := newWorld(t)
	for req, code := range map[InstallRequest]string{
		{Repo: "a/huge-GGUF", Kind: "llm"}:  "model_too_big",
		{Repo: "a/gated-GGUF", Kind: "llm"}: "model_gated",
		{Repo: "a/plain", Kind: "llm"}:      "no_gguf",
	} {
		_, err := a.InstallModel(t.Context(), req)
		if err == nil || apperror.As(err).Code() != code {
			t.Errorf("%s: %v, want %s", req.Repo, err, code)
		}
	}
	// The owner's word is the last one on size.
	if _, err := a.InstallModel(t.Context(), InstallRequest{Repo: "a/huge-GGUF", Kind: "llm", Force: true}); err != nil {
		t.Errorf("a yes was refused: %v", err)
	}
	settle(t, a)
}

func TestStoppingADownloadKeepsWhatArrived(t *testing.T) {
	w, a := newWorld(t)
	w.gate = make(chan struct{})
	j, err := a.InstallModel(t.Context(), InstallRequest{Repo: "a/embed-GGUF", Kind: "embedding"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.StopJob(j.ID); err != nil {
		t.Fatal(err)
	}
	settle(t, a)
	if failure(a) != "" {
		t.Fatalf("a stop reads as a failure: %q", failure(a))
	}
	if _, ok := w.models["embed-q8_0"]; !ok {
		t.Fatal("the model’s record went with the stop")
	}
	close(w.gate)
	if _, err := a.ResumeModel(t.Context(), "embed-q8_0", false); err != nil {
		t.Fatal(err)
	}
	settle(t, a)
	if !w.models["embed-q8_0"].Complete {
		t.Fatal("the download did not go on")
	}
}

func TestAModelInUseIsRemovedOnlyOnPurpose(t *testing.T) {
	w, a := newWorld(t)
	install(t, a, InstallRequest{Repo: "a/embed-GGUF", Kind: "embedding", Use: true})
	err := a.RemoveModel(t.Context(), "embed-q8_0", false)
	if err == nil || apperror.As(err).Code() != "model_in_use" {
		t.Fatalf("removed without asking: %v", err)
	}
	if err := a.RemoveModel(t.Context(), "embed-q8_0", true); err != nil {
		t.Fatal(err)
	}
	if len(w.models) != 0 || w.roles["embedding"].Model != "" || len(w.synced) != 0 || w.endpoint == "" {
		t.Fatalf("models %d, roles %+v, provider %q with %d models", len(w.models), w.roles, w.endpoint, len(w.synced))
	}
}

func TestACallToAServerThatIsAwaySaysWhatToDo(t *testing.T) {
	w, a := newWorld(t)
	code := func() string {
		if err := a.Ready(t.Context()); err != nil {
			return apperror.As(err).Code()
		}
		return ""
	}
	if got := code(); got != "llama_not_installed" {
		t.Fatalf("nothing installed: %q", got)
	}
	install(t, a, InstallRequest{Repo: "a/embed-GGUF", Kind: "embedding"})
	if got := code(); got != "" {
		t.Fatalf("running: %q", got)
	}
	w.settings.Enabled = false
	_ = a.Apply(t.Context())
	if got := code(); got != "llama_off" {
		t.Fatalf("switched off: %q", got)
	}
	w.settings.Enabled = true
	w.startErr["/bin/b2"] = errors.New("out of memory")
	_ = a.Apply(t.Context())
	if got := code(); got != "llama_down" {
		t.Fatalf("broken: %q", got)
	}
}
