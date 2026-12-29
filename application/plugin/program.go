package appplugin

import (
	"context"
	"sort"
	"strings"
	"sync"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ProgramView is the plugin view's report on the pinned program a builtin
// package needs: absent, downloading, usable, or impossible on this machine.
type ProgramView struct {
	Name     string `json:"name"`
	Title    string `json:"title,omitempty"`
	Version  string `json:"version"`
	License  string `json:"license,omitempty"`
	Homepage string `json:"homepage,omitempty"`
	Size     int64  `json:"size"`
	State    string `json:"state"`
	// Installed names any staged version — it may differ from the pinned
	// Version while an update waits for the next launch.
	Installed string `json:"installed,omitempty"`
	Received  int64  `json:"received,omitempty"`
	Total     int64  `json:"total,omitempty"`
	Phase     string `json:"phase,omitempty"`
	Error     string `json:"error,omitempty"`
	// Checks reports the manifest declares a settings check.
	Checks bool `json:"checks,omitempty"`
	// Servers is the launch preview the review step shows: each stdio
	// server's command and args as the runtime will start them, with the
	// app block's argsWhen applied. Secrets never appear — sensitive
	// config expands to bullets. Env is never part of the answer.
	Servers []ProgramServerView `json:"servers,omitempty"`
}

// ProgramServerView is one stdio server's resolved launch line.
type ProgramServerView struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

// programJob is one in-flight or last-finished program install. Every
// caller asking for the same program joins the running job; the view and
// progress listeners read a snapshot taken under mu.
type programJob struct {
	done chan struct{}
	mu   sync.Mutex
	// installErr is the job's verdict, set before done closes.
	installErr error
	state      string
	phase      string
	message    string
	got        int64
	total      int64
	err        string
	listeners  []func(dservice.ProgramProgress)
}

func (j *programJob) running() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.state == "installing"
}

func (j *programJob) snapshot() (state, phase, message string, got, total int64, errText string, installErr error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.state, j.phase, j.message, j.got, j.total, j.err, j.installErr
}

// programTarget validates the plugin has an installable pinned program
// and answers both.
func (a *App) programTarget(ctx context.Context, id valueobject.PluginID) (*aggregate.Plugin, *valueobject.PluginApp, error) {
	p, err := a.plugins.Get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	app := p.App()
	if app == nil || app.Program == nil {
		return nil, nil, apperror.New(400, "this plugin has no pinned program", nil)
	}
	if a.programs == nil {
		return nil, nil, apperror.New(500, "program installer is unavailable", nil)
	}
	if !a.programs.Supported(app) {
		return nil, nil, apperror.NewCoded(409, "plugin_program_unsupported",
			"no pinned build of "+appProgramName(app)+" for this system", nil)
	}
	return p, app, nil
}

// StartProgram kicks the pinned program's install without waiting — the
// HTTP route's entry; the view reports "installing" until it lands.
func (a *App) StartProgram(ctx context.Context, id valueobject.PluginID) (View, error) {
	p, app, err := a.programTarget(ctx, id)
	if err != nil {
		return View{}, err
	}
	if a.programs.CommandPath(id, app) == "" {
		a.programJobFor(id, app)
	}
	return a.view(p), nil
}

// InstallProgram joins — or starts — the pinned program's download for an
// installed plugin. It blocks until the job finishes or ctx ends, so the
// CLI prints progress and exits non-zero on failure; the HTTP route calls
// StartProgram instead.
func (a *App) InstallProgram(ctx context.Context, id valueobject.PluginID, report func(dservice.ProgramProgress)) error {
	_, app, err := a.programTarget(ctx, id)
	if err != nil {
		return err
	}
	if a.programs.CommandPath(id, app) != "" {
		return nil
	}
	job := a.programJobFor(id, app)
	if report != nil {
		job.mu.Lock()
		job.listeners = append(job.listeners, report)
		job.mu.Unlock()
	}
	select {
	case <-job.done:
		_, _, _, _, _, _, installErr := job.snapshot()
		return installErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// startProgramJob kicks the pinned program's install without waiting —
// plugin install, update, and a bare POST /program all land here so the
// page keeps its form while the archive arrives.
func (a *App) startProgramJob(ctx context.Context, p *aggregate.Plugin) {
	app := p.App()
	if app == nil || app.Program == nil || a.programs == nil || !a.programs.Supported(app) {
		return
	}
	// The pinned version is already here, and may be running: an update that
	// keeps the program must not replace it.
	if a.programs.CommandPath(p.ID(), app) != "" {
		return
	}
	a.programJobFor(p.ID(), app)
}

// programJobFor returns the running job for the plugin's program, starting
// one when none is in flight. Single-flight: a second caller joins the
// running install instead of downloading twice.
func (a *App) programJobFor(id valueobject.PluginID, app *valueobject.PluginApp) *programJob {
	a.jobsMu.Lock()
	if a.jobs == nil {
		a.jobs = map[string]*programJob{}
	}
	if job := a.jobs[id.String()]; job != nil && job.running() {
		a.jobsMu.Unlock()
		return job
	}
	job := &programJob{done: make(chan struct{}), state: "installing"}
	a.jobs[id.String()] = job
	a.jobsMu.Unlock()
	go a.runProgramJob(job, id, app)
	return job
}

// runProgramJob performs the install, then — only after the runtime has
// been told to reload — prunes the versions the pinned path no longer
// needs. A failed install leaves every staged version alone.
func (a *App) runProgramJob(job *programJob, id valueobject.PluginID, app *valueobject.PluginApp) {
	ctx := context.Background()
	err := a.programs.Install(ctx, id, app, func(progress dservice.ProgramProgress) {
		job.mu.Lock()
		job.state, job.phase, job.message = "installing", progress.Phase, progress.Message
		job.got, job.total = progress.BytesFetched, progress.BytesTotal
		listeners := append([]func(dservice.ProgramProgress){}, job.listeners...)
		job.mu.Unlock()
		for _, listener := range listeners {
			listener(progress)
		}
	})
	job.mu.Lock()
	if err != nil {
		job.state, job.err, job.installErr = "failed", err.Error(), err
		a.log.Warn("plugin program install failed", "plugin", id.String(), "error", err)
	} else {
		job.state = "done"
	}
	job.mu.Unlock()
	close(job.done)
	if err != nil {
		return
	}
	// The new version's command path is already live; only now is it safe
	// to drop the versions a running server might still hold open.
	p, gerr := a.plugins.Get(ctx, id)
	if apperror.As(gerr).StatusCode() == apperror.StatusNotFound {
		// Uninstalled while it was downloading.
		if err := a.programs.Remove(id); err != nil {
			a.log.Warn("plugin program kept after uninstall", "plugin", id.String(), "error", err)
		}
		return
	}
	if gerr == nil && p.Enabled() {
		a.serversChanged(ctx)
	}
	if err := a.programs.Prune(id, app.Program.Version); err != nil {
		a.log.Warn("plugin program prune failed", "plugin", id.String(), "error", err)
	}
}

// programView reports the pinned program's state for the plugin view.
func (a *App) programView(p *aggregate.Plugin, app *valueobject.PluginApp) *ProgramView {
	program := app.Program
	view := &ProgramView{Name: appProgramName(app), Title: program.Title, Version: program.Version,
		License: program.License, Homepage: program.Homepage, Checks: app.Check != nil}
	view.Servers = a.programServers(p, app)
	if a.programs == nil {
		view.State = valueobject.ProgramUnsupported
		return view
	}
	if build, ok := a.programs.Build(app); ok {
		view.Size = build.Size
	}
	if job := a.programJobSnapshot(p.ID()); job != nil {
		state, phase, _, got, total, jobErr, _ := job.snapshot()
		switch state {
		case "installing":
			view.State = valueobject.ProgramInstalling
			view.Phase, view.Received, view.Total = phase, got, total
			return view
		case "failed":
			view.Error = jobErr
		}
	}
	if !a.programs.Supported(app) {
		view.State = valueobject.ProgramUnsupported
		return view
	}
	if version := a.programs.FoundVersion(p.ID(), app); version != "" {
		view.Installed = version
	}
	if a.programs.CommandPath(p.ID(), app) != "" {
		view.State = valueobject.ProgramReady
		return view
	}
	view.State = valueobject.ProgramMissing
	return view
}

// programServers resolves each stdio server's launch line for the review
// step. It expands with the masked config — sensitive values surface as
// bullets, never their content — and applies argsWhen on the effective
// values, the same projection MCPServers runs for the runtime. While
// required settings are missing the preview would lie, so it stays empty.
func (a *App) programServers(p *aggregate.Plugin, app *valueobject.PluginApp) []ProgramServerView {
	if app.AccountScoped {
		// Accounts each launch their own server; there is no singleton
		// preview to show.
		return nil
	}
	manifest := p.Manifest()
	var names []string
	for name, server := range manifest.Components.MCPServers {
		if server.NormalizedType() == "stdio" && server.Command != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	config := a.maskedConfig(p)
	if len(p.MissingConfig(config)) > 0 {
		return nil
	}
	data, err := a.files.DataDir(p.ID())
	if err != nil {
		a.log.Warn("plugin launch preview unavailable", "plugin", p.ID().String(), "error", err)
		return nil
	}
	vars := valueobject.PluginVars{Root: p.Dir(), Data: data, Config: config}
	if a.programs != nil {
		vars.Program = a.programs.CommandPath(p.ID(), app)
	}
	sort.Strings(names)
	out := make([]ProgramServerView, 0, len(names))
	for _, name := range names {
		raw := manifest.Components.MCPServers[name]
		launched := raw.Launch(vars, a.launchEnviron())
		for _, arg := range app.Args(name, vars.Config) {
			launched.Args = append(launched.Args, vars.Expand(arg))
		}
		out = append(out, ProgramServerView{Name: name, Command: launched.Command, Args: launched.Args})
	}
	return out
}

func (a *App) programJobSnapshot(id valueobject.PluginID) *programJob {
	a.jobsMu.Lock()
	defer a.jobsMu.Unlock()
	return a.jobs[id.String()]
}

// programReady reports the pinned version's command path; ok is false when
// that exact version is not usable, whatever else is staged.
func (a *App) programReady(p *aggregate.Plugin, app *valueobject.PluginApp) (string, bool) {
	if a.programs == nil {
		return "", false
	}
	command := a.programs.CommandPath(p.ID(), app)
	return command, command != ""
}

// programMissingError is the 409 every program-gated path shares.
func programMissingError(app *valueobject.PluginApp) error {
	return apperror.NewCoded(409, "plugin_program_missing",
		appProgramName(app)+" is not installed — install it from the plugin page first", nil)
}

// renderData is what a manifest template may see: declared non-secret
// settings plus GOOS. Secret values are absent by construction, so a
// template can never write one into a plugin file.
func (a *App) renderData(p *aggregate.Plugin, values valueobject.PluginConfigValues) map[string]string {
	data := map[string]string{"GOOS": a.goos}
	for _, entry := range p.Manifest().Components.UserConfig {
		if entry.Sensitive {
			continue
		}
		data[entry.Key] = values[entry.Key]
	}
	return data
}

// renderPluginFiles writes the manifest's files into dir through the
// PluginFiles port — one place, changed-content-only, atomic, 0600.
func (a *App) renderPluginFiles(ctx context.Context, p *aggregate.Plugin, dir string, values valueobject.PluginConfigValues) error {
	app := p.App()
	if app == nil || len(app.Files) == 0 {
		return nil
	}
	return a.files.RenderFiles(ctx, p.Dir(), dir, app.Files, a.renderData(p, values))
}

// checkFailure is a refused settings check: the plain words plus bounded,
// secret-masked program output.
type checkFailure struct {
	Text   string
	Output string
}

// runPluginCheck proves the effective settings by running the manifest's
// check command with the new values — before anything is stored. Rendered
// files go to a scratch directory inside the data dir that is removed
// afterwards, so a rejected save leaves the live files untouched. A nil
// failure means the check passed or the plugin declares none.
func (a *App) runPluginCheck(ctx context.Context, p *aggregate.Plugin, values valueobject.PluginConfigValues) (*checkFailure, error) {
	app := p.App()
	if app == nil || app.Check == nil {
		return nil, nil
	}
	command, ok := a.programReady(p, app)
	if !ok {
		return nil, programMissingError(app)
	}
	if a.checker == nil {
		return nil, apperror.New(500, "plugin check runner is unavailable", nil)
	}
	scratch, cleanup, err := a.files.ScratchDir(p.ID())
	if err != nil {
		return nil, err
	}
	defer cleanup()
	if err := a.renderPluginFiles(ctx, p, scratch, values); err != nil {
		return nil, err
	}
	vars, err := a.pluginVars(ctx, p)
	if err != nil {
		return nil, err
	}
	vars.Data = scratch
	vars.Config = values
	vars.Program = command
	server := p.Manifest().Components.MCPServers[app.Check.Server]
	launched := server.Launch(vars, a.launchEnviron())
	args := valueobject.PluginMCPServer{Args: app.Check.Args}.Launch(vars, a.launchEnviron())
	env := a.mergeLaunchEnv(launched.Env)
	output, runErr := a.checker.Check(ctx, command, args.Args, env)
	if runErr == nil {
		return nil, nil
	}
	// Mask before the cut: cutting first could leave half a secret that no
	// longer matches.
	masked := []rune(maskSecrets(strings.ToValidUTF8(output, "\uFFFD"), values, p.Manifest()))
	if len(masked) > 2000 {
		masked = masked[:2000]
	}
	text := app.CheckFailure(output)
	if text == "" {
		text = "The settings could not be checked."
	}
	return &checkFailure{Text: text, Output: string(masked)}, nil
}

// mergeLaunchEnv overlays the launched server's variables on the host
// environment — later entries win, so plugin values take precedence.
func (a *App) mergeLaunchEnv(launch map[string]string) []string {
	merged := map[string]string{}
	for _, entry := range a.launchEnviron() {
		if name, value, ok := strings.Cut(entry, "="); ok {
			merged[name] = value
		}
	}
	for name, value := range launch {
		merged[name] = value
	}
	names := make([]string, 0, len(merged))
	for name := range merged {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]string, 0, len(merged))
	for _, name := range names {
		out = append(out, name+"="+merged[name])
	}
	return out
}

// maskSecrets replaces every stored secret value in diagnostics with bullets.
func maskSecrets(output string, values valueobject.PluginConfigValues, manifest valueobject.PluginManifest) string {
	for _, entry := range manifest.Components.UserConfig {
		if !entry.Sensitive {
			continue
		}
		if value := values[entry.Key]; value != "" {
			output = strings.ReplaceAll(output, value, "•••")
		}
	}
	return output
}

// effectiveConfig fills declared defaults the stored map lacks, so check
// inputs and renders see the same values the launch will.
func effectiveConfig(manifest valueobject.PluginManifest, values valueobject.PluginConfigValues) valueobject.PluginConfigValues {
	out := valueobject.PluginConfigValues{}
	for key, value := range values {
		out[key] = value
	}
	for _, entry := range manifest.Components.UserConfig {
		if _, ok := out[entry.Key]; !ok && entry.Default != "" {
			out[entry.Key] = entry.Default
		}
	}
	return out
}

// checkInputsChanged reports whether the effective values of the check's
// declared settings differ from what is stored — the only trigger for a
// re-check before storing.
func checkInputsChanged(app *valueobject.PluginApp, manifest valueobject.PluginManifest, oldValues, newValues valueobject.PluginConfigValues) bool {
	oldEffective := effectiveConfig(manifest, oldValues)
	newEffective := effectiveConfig(manifest, newValues)
	for _, key := range app.Check.Settings {
		if oldEffective[key] != newEffective[key] {
			return true
		}
	}
	return false
}

func appProgramName(app *valueobject.PluginApp) string {
	if app != nil && app.Program != nil && app.Program.Name != "" {
		return app.Program.Name
	}
	return "program"
}

// SweepPrograms removes program folders no installed plugin uses, plus
// install leftovers older than an hour — the start-up cleanup for plugins
// uninstalled while their files were locked.
func (a *App) SweepPrograms(ctx context.Context) error {
	if a.programs == nil {
		return nil
	}
	plugins, err := a.plugins.List(ctx)
	if err != nil {
		return err
	}
	var keep []string
	for _, p := range plugins {
		if app := p.App(); app != nil && app.Program != nil {
			keep = append(keep, p.ID().Name())
		}
	}
	return a.programs.Sweep(keep)
}
