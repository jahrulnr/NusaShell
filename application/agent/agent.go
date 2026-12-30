// Package appagent is the management plane for external agents:
// registration, edits, removal, and discovery of agent CLIs installed on
// the host. Turns on an agent run through appconversation; this package
// owns the agents themselves.
//
// Secret rule: environment values are write-only. Views name each variable
// and say whether its value is a reference or stored secret, never the
// value. An update that sends a variable's stored ref back keeps it.
package appagent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"maps"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// AgentApp fronts the agent store, the runtime that must forget a changed
// agent's process, and the host detector. mu serializes read-modify-write.
type AgentApp struct {
	agents        drepo.Agent
	runtime       dservice.AgentRuntime
	detector      dservice.AgentDetector
	shells        dservice.Shells
	hostOS        string
	probeDeadline time.Duration
	installations drepo.AgentInstallations
	packages      dservice.AgentPackages
	updates       *updateState
	installs      *installState
	log           *slog.Logger
	mu            sync.Mutex
}

// Option carries an optional host fact into the management plane.
type Option func(*AgentApp)

// WithHostOS names the operating system the server runs on, so a test can
// answer the wizard as another platform; production takes the process's own.
func WithHostOS(goos string) Option { return func(a *AgentApp) { a.hostOS = goos } }

// WithProbeDeadline replaces the probe's own deadline; tests use it so a
// hanging harness is proven in milliseconds instead of a minute and a half.
func WithProbeDeadline(d time.Duration) Option { return func(a *AgentApp) { a.probeDeadline = d } }

// New wires the management plane. runtime and detector may be nil: a CLI
// process has no running agents to reload, and a test may skip discovery.
func New(agents drepo.Agent, rt dservice.AgentRuntime, detector dservice.AgentDetector, log *slog.Logger, opts ...Option) *AgentApp {
	if log == nil {
		log = slog.Default()
	}
	app := &AgentApp{agents: agents, runtime: rt, detector: detector, hostOS: runtime.GOOS, probeDeadline: ProbeDeadline,
		updates: newUpdateState(), installs: newInstallState(), log: log.With("component", "agents")}
	for _, opt := range opts {
		opt(app)
	}
	return app
}

// EnvVar is one launch variable in a view: its name and how its value is
// held, never the value itself.
type EnvVar struct {
	Name string `json:"name"`
	// Ref is the stored reference — "env:NAME" or "secret:<key>".
	Ref string `json:"ref"`
}

// View is the sanitized read of one agent.
type View struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Env     []EnvVar `json:"env"`
	Policy  string   `json:"policy"`
	// AutoStart keeps the agent's process running from the server's start.
	AutoStart bool `json:"autoStart"`
	// Defaults are the session options a room starts with, in apply order.
	Defaults valueobject.ConfigSelections `json:"defaults"`
	// Away marks what a local-models-only project cannot use (ADR-0021):
	// an agent always reads "agent" — where it sends content is not
	// visible. Pickers disable it there; everywhere else it is ignored.
	Away string `json:"away"`
}

func view(a aggregate.Agent) View {
	v := View{ID: a.ID(), Name: a.Name(), Command: a.Command(), Args: a.Args(), Policy: a.Policy().String(), Env: []EnvVar{},
		AutoStart: a.AutoStart(), Defaults: a.Defaults(), Away: string(dservice.LocalModelAgent)}
	if v.Defaults == nil {
		v.Defaults = valueobject.ConfigSelections{}
	}
	if v.Args == nil {
		v.Args = []string{}
	}
	for name, ref := range a.Env() {
		if !valueobject.IsKeyRef(ref) {
			ref = "" // a literal that never reached the vault stays hidden
		}
		v.Env = append(v.Env, EnvVar{Name: name, Ref: ref})
	}
	slices.SortFunc(v.Env, func(x, y EnvVar) int { return strings.Compare(x.Name, y.Name) })
	return v
}

// List returns every configured agent.
func (app *AgentApp) List(ctx context.Context) ([]View, error) {
	agents, err := app.agents.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(agents))
	for _, a := range agents {
		out = append(out, view(a))
	}
	return out, nil
}

// Get returns one agent.
func (app *AgentApp) Get(ctx context.Context, id string) (View, error) {
	a, err := app.agents.Inspect(ctx, id)
	if err != nil {
		return View{}, err
	}
	return view(*a), nil
}

// Input is a full agent definition for Upsert. Env values are literal
// secrets to store, or a stored ref to keep. Policy "" means ask.
type Input struct {
	ID      string
	Name    string
	Command string
	Args    []string
	Env     map[string]string
	Policy  string
	// AutoStart and Defaults replace the stored ones.
	AutoStart bool
	Defaults  valueobject.ConfigSelections
}

// Upsert creates or replaces an agent. The running process of an edited
// agent stops, so the next turn launches with the new definition.
func (app *AgentApp) Upsert(ctx context.Context, in Input) (View, error) {
	policy := enum.ApprovalPolicyAsk
	if in.Policy != "" {
		p, ok := enum.ParseApprovalPolicy(in.Policy)
		if !ok {
			return View{}, apperror.New(400, "unknown approval policy", nil)
		}
		policy = p
	}
	a, err := aggregate.NewAgent(strings.TrimSpace(in.ID), in.Name, in.Command, in.Args, policy)
	if err != nil {
		return View{}, apperror.New(400, "invalid agent", err)
	}
	if err := a.SetEnv(in.Env); err != nil {
		return View{}, apperror.New(400, "invalid agent environment", err)
	}
	a.SetAutoStart(in.AutoStart)
	if err := a.SetDefaults(in.Defaults); err != nil {
		return View{}, apperror.New(400, "invalid agent defaults", err)
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	if err := app.checkDefaults(ctx, &a, in.Env, in.Defaults); err != nil {
		return View{}, err
	}
	if err := app.agents.Save(ctx, &a); err != nil {
		return View{}, err
	}
	app.updates.dropUnlessRunning(a.ID())
	if app.runtime != nil {
		app.runtime.Reload(a.ID())
	}
	// A resident agent starts now rather than at its first prompt.
	if a.AutoStart() && app.runtime != nil {
		go app.warm(a.ID())
	}
	saved, err := app.agents.Inspect(ctx, a.ID())
	if err != nil {
		return View{}, err
	}
	return view(*saved), nil
}

// checkDefaults refuses defaults the agent does not offer. It asks the agent
// as it will be launched: the candidate being saved — its command, args, and
// policy — with environment values resolved as the launch would resolve them.
// An input value identical to the stored record's ref for that name is a kept
// ref and resolves through the stored record; any other input value is a
// literal launch value and probes as-is (a value shaped like a ref but not the
// stored one is treated as a literal here — Save would keep it verbatim as a
// ref instead, see repository/agent). When the launch definition changed, the
// probe replaces the agent's running process, as saving it would. An agent not
// yet stored has nothing to check against, and a default the agent no longer
// offers is ignored when a room starts.
func (app *AgentApp) checkDefaults(ctx context.Context, candidate *aggregate.Agent, inputEnv map[string]string, defaults valueobject.ConfigSelections) error {
	if len(defaults) == 0 || app.runtime == nil {
		return nil
	}
	stored, err := app.agents.Inspect(ctx, candidate.ID())
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return nil
		}
		return err
	}
	storedEnv := stored.Env()
	needsResolved := false
	for name, v := range inputEnv {
		if valueobject.IsKeyRef(v) && storedEnv[name] == v {
			needsResolved = true
			break
		}
	}
	probeEnv := make(map[string]string, len(inputEnv))
	maps.Copy(probeEnv, inputEnv)
	if needsResolved {
		resolved, err := app.agents.Load(ctx, candidate.ID())
		if err != nil {
			return apperror.New(502, "could not check the defaults against the agent", err)
		}
		resolvedEnv := resolved.Env()
		for name, v := range inputEnv {
			if valueobject.IsKeyRef(v) && storedEnv[name] == v {
				probeEnv[name] = resolvedEnv[name]
			}
		}
	}
	probe, err := aggregate.NewAgent(candidate.ID(), candidate.Name(), candidate.Command(), candidate.Args(), candidate.Policy())
	if err != nil {
		return apperror.New(400, "invalid agent", err)
	}
	if err := probe.SetEnv(probeEnv); err != nil {
		return apperror.New(400, "invalid agent environment", err)
	}
	probe.SetAutoStart(candidate.AutoStart())
	if err := probe.SetDefaults(candidate.Defaults()); err != nil {
		return apperror.New(400, "invalid agent defaults", err)
	}
	modelID := ""
	for _, pick := range defaults {
		// The model selector is kept out of the session-option list — the
		// picker renders it as a model, not as config — but it is still a
		// valid default. Validate it against the model catalog instead of
		// asking the option list for an entry it deliberately does not have.
		if pick.ID != "model" {
			continue
		}
		models, err := app.runtime.Models(ctx, &probe)
		if err != nil {
			return apperror.New(502, "could not check the defaults against the agent", err)
		}
		// A model default is a row id or one of the group's advertised
		// member ids — the same ids a send may name (#285 design B).
		offered := slices.ContainsFunc(models, func(m dservice.AgentModel) bool {
			return m.ID == pick.Value || slices.ContainsFunc(m.Members, func(mm dservice.AgentModelMember) bool { return mm.ID == pick.Value })
		})
		if !offered {
			return apperror.New(400, "the agent does not offer "+pick.Value+" for "+pick.ID, nil)
		}
		modelID = pick.Value
	}
	options, _, _, err := app.runtime.Options(ctx, &probe, "", modelID)
	if err != nil {
		return apperror.New(502, "could not check the defaults against the agent", err)
	}
	for _, pick := range defaults {
		if pick.ID == "model" {
			continue
		}
		i := slices.IndexFunc(options, func(o dservice.AgentOption) bool { return o.ID == pick.ID })
		switch {
		case i < 0:
			return apperror.New(400, "the agent has no option "+pick.ID, nil)
		case !options[i].Offers(pick.Value):
			return apperror.New(400, "the agent does not offer "+pick.Value+" for "+pick.ID, nil)
		}
	}
	return nil
}

// warm starts a resident agent's process.
func (app *AgentApp) warm(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if a, err := app.agents.Load(ctx, id); err == nil {
		_ = app.runtime.Warm(ctx, a)
	}
}

// WarmResident starts every agent that is kept resident, as the server
// starts. An agent that fails to start is left for its first prompt, which
// reports why.
func (app *AgentApp) WarmResident(ctx context.Context) {
	if app.runtime == nil {
		return
	}
	agents, err := app.agents.List(ctx)
	if err != nil {
		app.log.Warn("resident agents could not be listed", "error", err)
		return
	}
	for _, a := range agents {
		if a.AutoStart() {
			go app.warm(a.ID())
		}
	}
}

// ProbeDeadline bounds one probe end to end: process start, initialize, and
// the session that reports the model list. It is the ACP client's own
// initialize budget (acp.Start allows 90s for that step alone), so a harness
// that a normal cold start would already have given up on cannot hold the
// wizard any longer, and the session that follows inherits the same bound.
const ProbeDeadline = 90 * time.Second

// ProbeInput is what the wizard or the CLI wants proven: either ID, a stored
// agent the probe loads with its vaulted values resolved, or a candidate —
// the same command, args, and environment an Upsert would store. Exactly one
// of the two forms.
type ProbeInput struct {
	ID      string
	Command string
	Args    []string
	Env     map[string]string
}

// ProbeResult is the answer the wizard acts on. OK is true only when the
// harness initialized, needs no sign-in, and reported at least one model.
type ProbeResult struct {
	OK          bool         `json:"ok"`
	AuthNeeded  bool         `json:"authNeeded"`
	AuthMethods []AuthMethod `json:"authMethods"`
	Models      []string     `json:"models"`
	Error       string       `json:"error,omitempty"`
	// TimedOut marks the server's own deadline as the reason there is no
	// verdict: the harness started but did not answer in time.
	TimedOut bool `json:"timedOut,omitempty"`
}

// Probe proves a stored agent or a candidate definition against the runtime
// without storing it. The runtime's verdict arrives even when it is "not
// usable" — a failed probe is ProbeResult.Error, not a Go error, so the
// wizard can show why; only malformed input (or a missing runtime) is an
// error here. Nothing is saved, reloaded, or warmed.
func (app *AgentApp) Probe(ctx context.Context, in ProbeInput) (ProbeResult, error) {
	if app.runtime == nil {
		return ProbeResult{}, apperror.New(503, "agent runtime unavailable", nil)
	}
	id := strings.TrimSpace(in.ID)
	if id != "" && (strings.TrimSpace(in.Command) != "" || len(in.Args) > 0 || len(in.Env) > 0) {
		return ProbeResult{}, apperror.New(400, "probe takes either id or command, args, and env, not both", nil)
	}
	command, args, env := in.Command, in.Args, in.Env
	if id != "" {
		// The stored definition resolves here, vaulted values included, so
		// the caller never handles a secret and the disposable probe below
		// launches exactly what a turn would.
		stored, err := app.agents.Load(ctx, id)
		if err != nil {
			return ProbeResult{}, err
		}
		command, args, env = stored.Command(), stored.Args(), stored.Env()
	}
	// The probe id names nothing stored: it gives the launch a handle for
	// logs and keeps two candidates with the same command from colliding
	// with a real record's id.
	sum := sha256.Sum256([]byte(command + "\x00" + strings.Join(args, "\x00")))
	a, err := aggregate.NewAgent("probe-"+hex.EncodeToString(sum[:4]), "", command, args, enum.ApprovalPolicyAsk)
	if err != nil {
		return ProbeResult{}, apperror.New(400, "invalid agent", err)
	}
	if err := a.SetEnv(env); err != nil {
		return ProbeResult{}, apperror.New(400, "invalid agent environment", err)
	}
	// The probe owns its deadline: the request context only ends when the
	// client goes away, and a harness that hangs must not park the handler.
	pctx, cancel := context.WithTimeout(ctx, app.probeDeadline)
	defer cancel()
	res, err := app.runtime.Probe(pctx, &a)
	out := ProbeResult{AuthNeeded: res.AuthNeeded, AuthMethods: []AuthMethod{}, Models: []string{}}
	for _, m := range res.AuthMethods {
		out.AuthMethods = append(out.AuthMethods, authMethodView(m))
	}
	out.Models = append(out.Models, res.Models...)
	if err != nil {
		// The deadline is our own verdict — unless the caller brought a
		// shorter one, in which case the failure is theirs, not the harness's.
		if errors.Is(pctx.Err(), context.DeadlineExceeded) && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			out.TimedOut = true
			out.Error = "the agent did not answer within " + app.probeDeadline.String()
			return out, nil
		}
		// Chain renders and redacts the whole cause — the same detail
		// Status.LastError already shows the owner, minus secret values.
		out.Error = apperror.Chain(err)
		return out, nil
	}
	out.OK = !res.AuthNeeded && len(res.Models) > 0
	if !res.AuthNeeded && len(res.Models) == 0 {
		out.Error = "the agent answered but offers no models"
	}
	return out, nil
}

// Delete removes an agent and stops its process. Conversations bound to
// it keep the reference and fail their next turn until it is restored.
func (app *AgentApp) Delete(ctx context.Context, id string) error {
	app.mu.Lock()
	defer app.mu.Unlock()
	if err := app.agents.Delete(ctx, id); err != nil {
		return err
	}
	app.updates.dropUnlessRunning(id)
	if app.runtime != nil {
		app.runtime.Reload(id)
	}
	return nil
}

// Candidate is a detected agent CLI and whether an agent with its id is
// already registered.
type Candidate struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Command     string   `json:"command"`
	Args        []string `json:"args"`
	Registered  bool     `json:"registered"`
}

// Detect lists the known agent CLIs installed on the host.
func (app *AgentApp) Detect(ctx context.Context) ([]Candidate, error) {
	if app.detector == nil {
		return []Candidate{}, nil
	}
	agents, err := app.agents.List(ctx)
	if err != nil {
		return nil, err
	}
	out := []Candidate{}
	for _, c := range app.detector.Detect() {
		registered := slices.ContainsFunc(agents, func(a aggregate.Agent) bool { return a.ID() == c.ID })
		out = append(out, Candidate{ID: c.ID, Name: c.Name, Description: c.Description, Command: c.Command, Args: c.Args, Registered: registered})
	}
	return out, nil
}

// ImportDetected registers every detected CLI that has no agent yet, with
// the asking policy. It returns the agents it added.
func (app *AgentApp) ImportDetected(ctx context.Context) ([]View, error) {
	candidates, err := app.Detect(ctx)
	if err != nil {
		return nil, err
	}
	added := []View{}
	for _, c := range candidates {
		if c.Registered {
			continue
		}
		v, err := app.Upsert(ctx, Input{ID: c.ID, Name: c.Name, Command: c.Command, Args: c.Args})
		if err != nil {
			return added, err
		}
		added = append(added, v)
	}
	return added, nil
}

// Catalog answers the first-run wizard: the curated harnesses as they
// stand on this host — the install command for its platform, the detected
// command, and any install NusaShell is running — plus the platform itself.
func (app *AgentApp) Catalog() Catalog {
	platform := PlatformOf(app.hostOS)
	detected := map[string]string{}
	if app.detector != nil {
		for _, c := range app.detector.Detect() {
			detected[c.ID] = c.Command
		}
	}
	entries := make([]CatalogEntry, 0, len(List()))
	for _, e := range List() {
		entries = append(entries, CatalogEntry{
			HarnessEntry:   e,
			InstallCommand: e.Install.For(platform),
			Command:        detected[e.ID],
			Status:         app.installs.view(e.ID),
		})
	}
	return Catalog{HostPlatform: platform, Entries: entries}
}

// Model is one model an agent offers, for the picker.
type Model struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Current bool   `json:"current"`
	// Members lists the advertised ids a group row stands for, in advertised
	// order. Empty for a plain or split row; the key is omitted on the wire.
	Members []ModelMember `json:"members,omitempty"`
}

// ModelMember is one advertised id a group model stands for.
type ModelMember struct {
	ID      string        `json:"id"`
	Options []ModelOption `json:"options"`
}

// ModelOption is one undeclared bracket key of a member, as advertised.
type ModelOption struct {
	ID    string `json:"id"`
	Value string `json:"value"`
}

// modelMembers maps a catalog row's advertised member ids to the wire
// shape. A row without members gets nil so omitempty drops the key; a
// member's options are always a non-nil slice so the wire shows [].
func modelMembers(m dservice.AgentModel) []ModelMember {
	if len(m.Members) == 0 {
		return nil
	}
	out := make([]ModelMember, 0, len(m.Members))
	for _, mm := range m.Members {
		opts := make([]ModelOption, len(mm.Options))
		for i, o := range mm.Options {
			opts[i] = ModelOption{ID: o.ID, Value: o.Value}
		}
		out = append(out, ModelMember{ID: mm.ID, Options: opts})
	}
	return out
}

// Models asks the agent which models it offers. Starting the agent can
// take a while on first use; the runtime caches the answer until the
// agent's definition changes.
func (app *AgentApp) Models(ctx context.Context, id string) ([]Model, error) {
	if app.runtime == nil {
		return nil, apperror.New(503, "agent runtime unavailable", nil)
	}
	a, err := app.agents.Load(ctx, id)
	if err != nil {
		return nil, err
	}
	models, err := app.runtime.Models(ctx, a)
	if err != nil {
		return nil, err
	}
	out := make([]Model, 0, len(models))
	for _, m := range models {
		out = append(out, Model{ID: m.ID, Name: m.Name, Current: m.Current, Members: modelMembers(m)})
	}
	return out, nil
}

// ModelList is the catalog a caller can print without starting the agent.
// It reads the catalog the server last stored. A session that never
// reported a model list is unknown, with the default the agent named, and
// not an empty list. An empty reported list is a known catalog of nothing.
type ModelList struct {
	Status    string
	Source    string
	Models    []Model
	DefaultID string
	DefaultBy string
	Reason    string
}

func (app *AgentApp) ModelList(ctx context.Context, id string) (ModelList, error) {
	if _, err := app.agents.Inspect(ctx, id); err != nil {
		return ModelList{}, err
	}
	store, ok := app.agents.(drepo.AgentCatalogStore)
	if !ok {
		return ModelList{}, apperror.New(503, "agent model catalog is unavailable", nil)
	}
	cat, err := store.Catalog(ctx, id)
	if err != nil {
		return ModelList{}, err
	}
	if !cat.ModelsReported && len(cat.Models) == 0 {
		return ModelList{
			Status: "unknown", Source: "cache",
			DefaultID: cat.CurrentModel, DefaultBy: "agent",
			Reason: "the agent reported no model list",
		}, nil
	}
	rows := make([]Model, 0, len(cat.Models))
	for _, m := range cat.Models {
		if m.ID == "" {
			continue
		}
		name := m.Name
		if name == "" {
			name = m.ID
		}
		rows = append(rows, Model{ID: m.ID, Name: name, Current: m.Current, Members: modelMembers(m)})
	}
	return ModelList{Status: "known", Source: "cache", Models: rows}, nil
}

// Options reports the session options an agent offers before any room
// exists: its modes (plan, build, bypass permissions…) and config options,
// read from the probe session the model listing already opens. A room reads
// its own through the conversation instead, because an agent may change its
// mode mid-thread and the room is what remembers it.
//
// Each agent defines its own set — the ids, names, and values are the
// agent's, not ours — so the owner's UI is generated from this rather than
// from a fixed list.
func (app *AgentApp) Options(ctx context.Context, id, modelID string) ([]dservice.AgentOption, dservice.OptionsState, dservice.OptionsSource, error) {
	if app.runtime == nil {
		return nil, dservice.OptionsUnavailable, dservice.OptionsSourceNone, apperror.New(503, "agent runtime unavailable", nil)
	}
	a, err := app.agents.Load(ctx, id)
	if err != nil {
		return nil, dservice.OptionsUnavailable, dservice.OptionsSourceNone, err
	}
	return app.runtime.Options(ctx, a, "", modelID)
}

// AuthMethod is one way to sign the agent in. A terminal method is
// interactive: SignIn runs it in the owner's terminal, and Command is the
// same command line for a terminal of their own.
type AuthMethod struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Description string             `json:"description,omitempty"`
	Type        string             `json:"type,omitempty"`
	Command     []string           `json:"command,omitempty"`
	Env         *map[string]string `json:"env,omitempty"`
	// LocalBrowser says signing in may open a browser on the machine that
	// runs NusaShell.
	LocalBrowser bool `json:"localBrowser,omitempty"`
}

// SignInPrompt is where an agent's in-flight sign-in sends the owner: a
// URL to open and the message that goes with it.
type SignInPrompt struct {
	URL     string `json:"url"`
	Message string `json:"message"`
}

// Status is the agent process as the settings page shows it.
type Status struct {
	State        string        `json:"state"`
	PID          int           `json:"pid,omitempty"`
	UptimeMs     int64         `json:"uptimeMs,omitempty"`
	LastError    string        `json:"lastError,omitempty"`
	Logs         []string      `json:"logs"`
	AuthMethods  []AuthMethod  `json:"authMethods"`
	AuthNeeded   bool          `json:"authNeeded,omitempty"`
	CanLogout    bool          `json:"canLogout,omitempty"`
	SignInPrompt *SignInPrompt `json:"signInPrompt,omitempty"`
}

// Status reports the agent's process without starting it.
func (app *AgentApp) Status(ctx context.Context, id string) (Status, error) {
	if app.runtime == nil {
		return Status{}, apperror.New(503, "agent runtime unavailable", nil)
	}
	if _, err := app.agents.Inspect(ctx, id); err != nil {
		return Status{}, err
	}
	st := app.runtime.Status(id)
	out := Status{State: string(st.State), PID: st.PID, UptimeMs: st.Uptime.Milliseconds(), LastError: st.LastError,
		Logs: st.Logs, AuthNeeded: st.AuthNeeded, CanLogout: st.CanLogout, AuthMethods: []AuthMethod{}}
	if st.SignInPrompt != nil {
		out.SignInPrompt = &SignInPrompt{URL: st.SignInPrompt.URL, Message: st.SignInPrompt.Message}
	}
	if out.Logs == nil {
		out.Logs = []string{}
	}
	for _, m := range st.AuthMethods {
		out.AuthMethods = append(out.AuthMethods, authMethodView(m))
	}
	return out, nil
}

// authMethodView is the wire method as the API carries it: a terminal
// method's env rides along for the owner's approval screen.
func authMethodView(m dservice.AgentAuthMethod) AuthMethod {
	am := AuthMethod{ID: m.ID, Name: m.Name, Description: m.Description, Type: m.Type, Command: m.Command, LocalBrowser: m.LocalBrowser}
	if m.Type == "terminal" {
		env := m.Env
		if env == nil {
			env = map[string]string{}
		}
		am.Env = &env
	}
	return am
}

// Authenticate signs the agent in with one of its methods. Starting the
// agent for it can take a while; the caller bounds the wait.
func (app *AgentApp) Authenticate(ctx context.Context, id, methodID string) error {
	if app.runtime == nil {
		return apperror.New(503, "agent runtime unavailable", nil)
	}
	if strings.TrimSpace(methodID) == "" {
		return apperror.New(400, "methodId is required", nil)
	}
	a, err := app.agents.Load(ctx, id)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	return app.runtime.Authenticate(ctx, a, methodID)
}

// UseShells sets where interactive sign-ins run.
func (app *AgentApp) UseShells(s dservice.Shells) {
	app.mu.Lock()
	app.shells = s
	app.mu.Unlock()
}

// SignIn runs one of the agent's terminal sign-in methods on a terminal
// the owner types into. When it ends the agent is stopped, so its next
// start reads the credentials the sign-in left behind.
func (app *AgentApp) SignIn(ctx context.Context, id, methodID string, cols, rows int) (dservice.Shell, error) {
	app.mu.Lock()
	shells := app.shells
	app.mu.Unlock()
	if app.runtime == nil || shells == nil {
		return nil, apperror.New(503, "terminal sign-in is unavailable", nil)
	}
	if strings.TrimSpace(methodID) == "" {
		return nil, apperror.New(400, "methodId is required", nil)
	}
	a, err := app.agents.Load(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := app.updates.beginSignIn(id); err != nil {
		return nil, err
	}
	start, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd, err := app.runtime.SignInCommand(start, a, methodID)
	if err != nil {
		app.updates.endSignIn(id)
		return nil, err
	}
	sh, err := shells.Open(ctx, cmd, cols, rows)
	if err != nil {
		app.updates.endSignIn(id)
		// A host whose workload boundary is unavailable refuses like the
		// owner's terminal does: 503 workload_unavailable with the block,
		// so the sign-in dialog can say why instead of a generic failure.
		if block := dservice.BlockedBy(err); block != nil {
			return nil, apperror.NewCodedExtra(503, "workload_unavailable", block.Message, map[string]any{"blocked": *block}, dservice.ErrWorkloadUnavailable)
		}
		return nil, apperror.New(500, "could not start the sign-in command", err)
	}
	return &signIn{Shell: sh, done: func() { app.runtime.Reload(id) }, release: func() { app.updates.endSignIn(id) }}, nil
}

// signIn reloads the agent once its sign-in command has exited, and
// releases the update gate's sign-in count on the first of Wait returning
// or Close — whichever comes first, exactly once.
type signIn struct {
	dservice.Shell
	once    sync.Once
	done    func()
	relOnce sync.Once
	release func()
}

func (s *signIn) Wait() error {
	err := s.Shell.Wait()
	s.once.Do(s.done)
	s.relOnce.Do(s.release)
	return err
}

func (s *signIn) Close() error {
	err := s.Shell.Close()
	s.relOnce.Do(s.release)
	return err
}

// Logout signs the agent out and stops it.
func (app *AgentApp) Logout(ctx context.Context, id string) error {
	if app.runtime == nil {
		return apperror.New(503, "agent runtime unavailable", nil)
	}
	a, err := app.agents.Load(ctx, id)
	if err != nil {
		return err
	}
	return app.runtime.Logout(ctx, a)
}

// Restart stops the agent's process; the next turn starts it again.
func (app *AgentApp) Restart(ctx context.Context, id string) error {
	if app.runtime == nil {
		return apperror.New(503, "agent runtime unavailable", nil)
	}
	if _, err := app.agents.Inspect(ctx, id); err != nil {
		return err
	}
	app.runtime.Reload(id)
	return nil
}
