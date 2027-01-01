// Package appllama runs models on this computer through llama.cpp: it
// installs the engine, keeps the model files, starts one server for all of
// them, and shows them to the rest of the app as an ordinary provider.
package appllama

import (
	"context"
	"errors"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Settings is the owner's choices at one moment.
type Settings struct {
	Enabled     bool
	IdleMinutes int // 0 keeps models in memory
	MaxLoaded   int // 0 leaves it to this package
}

// Assignment is what one role runs on now.
type Assignment struct {
	Provider string
	Model    string
	// Other is a role that runs on something without a provider model: an
	// agent, or an offline speech engine.
	Other bool
}

// ProviderModel is one installed model as the provider list shows it.
type ProviderModel struct {
	ID      string
	Name    string
	Type    enum.ModelType
	Context int
	Images  bool
	Hints   map[string]string
}

// Hints the adapters that call a model read from it.
const (
	HintQueryPrefix   = "embedding.query_prefix"
	HintPassagePrefix = "embedding.passage_prefix"
	HintSpeechFormat  = "speech.format"
)

// Provider is the provider record the installed models live in.
type Provider interface {
	// Endpoint is the stored address, "" when there is no record.
	Endpoint(ctx context.Context) string
	Key(ctx context.Context) (string, error)
	Sync(ctx context.Context, endpoint string, models []ProviderModel) error
	Remove(ctx context.Context) error
}

// Roles reads and writes which model does which job.
type Roles interface {
	// All answers every role by its key under "models.".
	All() (map[string]Assignment, error)
	// Assign gives a role to a model; empty strings clear it.
	Assign(role, provider, model string) error
}

// Event is the llama.update WebSocket payload. Job carries one job's
// progress; without one, something else changed and the state is read again.
type Event struct {
	Job *Job `json:"job,omitempty"`
}

// Deps wires the use cases.
type Deps struct {
	Runtimes dservice.LlamaRuntimes
	Models   dservice.LlamaModels
	Server   dservice.LlamaServer
	Hub      dservice.LlamaHub
	Machine  dservice.LlamaMachineProbe
	Provider Provider
	Roles    Roles
	Settings func() Settings
	// Neighbours looks for llama-servers someone else runs here.
	Neighbours func(ctx context.Context, own int) []dservice.LlamaNeighbour
	// LocalFile looks at a file the owner names, absolute or in their home.
	LocalFile func(path string) (dservice.LlamaModelFile, error)
	// NoDevice reports a graphics build that found no card to use.
	NoDevice func(error) bool
	// BuildLog is the output of a failed build from source.
	BuildLog func(error) string
}

// App runs the use cases.
type App struct {
	d    Deps
	emit func(Event)
	ctx  context.Context
	quit context.CancelFunc

	// serve serializes everything that starts, stops, or re-lists the
	// server, and the files it has open.
	serve   sync.Mutex
	running dservice.LlamaServerSpec
	up      bool
	applied Settings

	jobs jobs

	latestMu sync.Mutex
	latest   dservice.LlamaRelease
	latestAt time.Time
}

// New builds the app. Nothing starts until Boot.
func New(d Deps) *App {
	ctx, quit := context.WithCancel(context.Background())
	a := &App{d: d, ctx: ctx, quit: quit}
	a.jobs.init(a)
	d.Server.Watch(func(st dservice.LlamaServerState) { go a.serverChanged(st) })
	return a
}

// UseEvents wires the sink once the WebSocket hub exists.
func (a *App) UseEvents(emit func(Event)) { a.emit = emit }

func (a *App) notify(ev Event) {
	if a.emit != nil {
		a.emit(ev)
	}
}

// Boot starts the server when there is something to serve. It returns at
// once; the result shows in the state.
func (a *App) Boot() {
	go func() {
		if err := a.Apply(a.ctx); err != nil {
			a.notify(Event{})
		}
	}()
}

// Shutdown stops every job and the server.
func (a *App) Shutdown() {
	a.quit()
	a.jobs.wait()
	a.serve.Lock()
	defer a.serve.Unlock()
	a.up = false
	a.d.Server.Stop()
}

// SettingsChanged brings the server in line after the owner edited the
// settings. An edit that changes nothing here does nothing.
func (a *App) SettingsChanged() {
	go func() {
		a.serve.Lock()
		same := a.applied == a.d.Settings()
		a.serve.Unlock()
		if !same && a.ctx.Err() == nil {
			_ = a.Apply(a.ctx)
		}
	}()
}

// serverChanged follows the server to another port: a start that found its
// port taken moves, and the provider's address must move with it.
func (a *App) serverChanged(st dservice.LlamaServerState) {
	if st.State == dservice.LlamaServerRunning {
		a.serve.Lock()
		if a.up {
			_ = a.sync(a.ctx, st.Port, true)
		}
		a.serve.Unlock()
	}
	a.notify(Event{})
}

func endpointFor(port int) string { return "http://127.0.0.1:" + strconv.Itoa(port) + "/v1" }

func portOf(endpoint string) int {
	u, err := url.Parse(endpoint)
	if err != nil {
		return 0
	}
	_, p, err := net.SplitHostPort(u.Host)
	if err != nil {
		return 0
	}
	port, _ := strconv.Atoi(p)
	return port
}

// defaultPort is where the server starts the first time. It is neither
// llama.cpp's own default, 8080 before and 9931 now, nor a common one.
const defaultPort = 9947

// usable lists the models the server can be given.
func (a *App) usable() []dservice.LlamaModel {
	return slices.DeleteFunc(a.d.Models.List(), func(m dservice.LlamaModel) bool { return !m.Complete })
}

// contextFor is the context a model is started with here.
func contextFor(m dservice.LlamaMachine, model dservice.LlamaModel) int {
	if model.Context > 0 {
		if model.TrainContext > 0 {
			return min(model.Context, model.TrainContext)
		}
		return model.Context
	}
	switch model.Kind {
	case dservice.LlamaLLM:
		return dservice.LlamaContextFor(m, model.TrainContext, model.SizeBytes(), model.ContextBytes)
	case dservice.LlamaEmbedding, dservice.LlamaRerank, dservice.LlamaDecision:
		// A text is read in one pass as long as this. Most models allow far
		// more, at a cost in memory that short texts never repay.
		want := 2048
		if model.Kind == dservice.LlamaDecision {
			want = 8192
		}
		if model.TrainContext > 0 {
			want = min(want, model.TrainContext)
		}
		return want
	}
	return 0
}

// maxLoaded is how many models may be in memory together. The small ones a
// turn needs should not push each other out.
func maxLoaded(s Settings, m dservice.LlamaMachine) int {
	if s.MaxLoaded > 0 {
		return s.MaxLoaded
	}
	if m.MemoryBytes > 0 && m.MemoryBytes < 12<<30 {
		return 4
	}
	return 6
}

// ErrNoRuntime is a model that has no engine to run on.
var ErrNoRuntime = apperror.NewCoded(409, "llama_not_installed", "llama.cpp is not installed yet.", nil)

// Ready says whether a model here can be called now. A server that is still
// starting is waited for; one that is off or broken is named, because a
// refused connection alone tells the owner nothing.
func (a *App) Ready(ctx context.Context) error {
	for wait := 0; ; wait++ {
		st := a.d.Server.State()
		if st.State == dservice.LlamaServerRunning {
			return nil
		}
		if !a.d.Settings().Enabled {
			return apperror.NewCoded(409, "llama_off", "Models on this computer are switched off. Turn them on in Settings → Runtimes → llama.cpp.", nil)
		}
		if r, ok := a.d.Runtimes.Active(); !ok || !r.Usable() {
			return apperror.NewCoded(409, "llama_not_installed", "llama.cpp, which runs the models on this computer, is not installed. Install it in Settings → Runtimes → llama.cpp.", nil)
		}
		if st.State == dservice.LlamaServerFailed || wait >= 120 {
			reason := strings.TrimRight(st.Reason, ".")
			if reason == "" {
				reason = "it does not answer"
			}
			return apperror.NewCoded(503, "llama_down", "llama.cpp is not running: "+reason+". See Settings → Runtimes → llama.cpp.", nil)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// Apply brings the server and the provider record in line with what is
// installed and chosen. It is safe to call at any time.
func (a *App) Apply(ctx context.Context) error {
	a.serve.Lock()
	defer a.serve.Unlock()
	return a.apply(ctx)
}

// apply also decides when the provider record exists. It is made only once
// the server answers as healthy, so an install that failed leaves none. From
// then on it stays, through a stop, a crash, and an update, and roles keep
// their models. It goes when the last llama.cpp is removed.
func (a *App) apply(ctx context.Context) error {
	settings := a.d.Settings()
	a.applied = settings
	runtime, ok := a.d.Runtimes.Active()
	if !ok {
		a.stop()
		if err := a.d.Provider.Remove(ctx); err != nil {
			return err
		}
		if settings.Enabled && len(a.usable()) > 0 {
			return ErrNoRuntime
		}
		return nil
	}
	if !runtime.Usable() || !settings.Enabled {
		a.stop()
		return a.sync(ctx, a.port(ctx), false)
	}
	machine := a.d.Machine.Machine(ctx)
	models := a.usable()
	list := make([]dservice.LlamaPresetModel, 0, len(models))
	for _, m := range models {
		list = append(list, dservice.LlamaPresetModel{Model: m, Context: contextFor(machine, m)})
	}
	preset, err := a.d.Models.WritePreset(list)
	if err != nil {
		return err
	}
	key, err := a.d.Provider.Key(ctx)
	if err != nil {
		return err
	}
	spec := dservice.LlamaServerSpec{
		Program: runtime.Path, Preset: preset, APIKey: key,
		IdleSeconds: settings.IdleMinutes * 60, MaxLoaded: maxLoaded(settings, machine), Port: a.port(ctx),
	}
	same := spec
	same.Port = a.running.Port
	if a.up && a.running == same && a.d.Server.State().State == dservice.LlamaServerRunning {
		if err := a.d.Server.Reload(ctx); err == nil {
			return a.sync(ctx, a.d.Server.State().Port, true)
		}
		// A server that will not read its list again is started afresh.
	}
	a.up, a.running = true, spec
	startErr := a.d.Server.Start(spec)
	port := a.d.Server.State().Port
	if port == 0 {
		port = spec.Port
	}
	return errors.Join(startErr, a.sync(ctx, port, startErr == nil))
}

func (a *App) port(ctx context.Context) int {
	if p := portOf(a.d.Provider.Endpoint(ctx)); p > 0 {
		return p
	}
	return defaultPort
}

func (a *App) stop() {
	a.up = false
	a.d.Server.Stop()
}

// sync writes the installed models to the provider record. healthy says the
// server answers now; without that a missing record is not made.
func (a *App) sync(ctx context.Context, port int, healthy bool) error {
	if !healthy && a.d.Provider.Endpoint(ctx) == "" {
		return nil
	}
	machine := a.d.Machine.Machine(ctx)
	var list []ProviderModel
	for _, m := range a.usable() {
		// A model that does not load is not offered, except where it already
		// has a job: that choice is the owner's to take back.
		if m.Problem != "" && len(a.rolesOf(m.ID)) == 0 {
			continue
		}
		p := ProviderModel{ID: m.ID, Name: m.Label, Type: m.Kind.ModelType(), Context: contextFor(machine, m), Images: m.Vision}
		switch m.Kind {
		case dservice.LlamaEmbedding:
			p.Hints = map[string]string{HintQueryPrefix: m.QueryPrefix, HintPassagePrefix: m.PassagePrefix}
		case dservice.LlamaTTS:
			p.Hints = map[string]string{HintSpeechFormat: "wav"}
		}
		list = append(list, p)
	}
	return a.d.Provider.Sync(ctx, endpointFor(port), list)
}

// rolesOf lists the roles a model does now.
func (a *App) rolesOf(id string) []string {
	all, err := a.d.Roles.All()
	if err != nil {
		return nil
	}
	var out []string
	for role, as := range all {
		if as.Provider == dservice.LlamaProviderID && as.Model == id {
			out = append(out, role)
		}
	}
	slices.Sort(out)
	return out
}
