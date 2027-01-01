package appllama

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// --- The engine ---------------------------------------------------------------

// InstallRuntime downloads an official build in the background. build ""
// or "auto" takes the one that suits this computer, and tag "" the latest.
func (a *App) InstallRuntime(ctx context.Context, build, tag string) (Job, error) {
	if j, ok := a.jobs.active(func(j Job) bool { return j.Kind == JobRuntime || j.Kind == JobSource }); ok {
		return j, apperror.NewCoded(409, "llama_busy", "llama.cpp is already being installed.", nil)
	}
	machine := a.d.Machine.Machine(ctx)
	want := dservice.LlamaBuild(build)
	auto := build == "" || want == dservice.LlamaBuildAuto
	if auto {
		picked, reason, ok := dservice.RecommendLlamaBuild(machine)
		if !ok {
			return Job{}, apperror.NewCoded(409, "llama_no_build", reason+" Build it from git instead.", nil)
		}
		want = picked
	} else if !slices.Contains(dservice.LlamaBuildsFor(machine.OS, machine.Arch), want) {
		return Job{}, apperror.New(400, "llama.cpp publishes no such build for this computer.", nil)
	}
	cuda := ""
	for _, g := range machine.GPUs {
		if g.CUDA != "" {
			cuda = g.CUDA
		}
	}
	return a.jobs.add(laneRuntime, Job{Kind: JobRuntime, Target: string(want), Label: "llama.cpp"}, func(ctx context.Context, report func(dservice.LlamaProgress)) (string, error) {
		before, had := a.d.Runtimes.Active()
		note := ""
		got, err := a.d.Runtimes.Install(ctx, want, tag, cuda, report)
		if err != nil && a.d.NoDevice != nil && a.d.NoDevice(err) {
			if !auto {
				return "", apperror.NewCoded(409, "llama_no_device", "llama.cpp found no graphics card it can use with this build. Update the card's driver, or choose another build.", err)
			}
			note = " llama.cpp could not use the graphics card, so models run on the processor."
			got, err = a.d.Runtimes.Install(ctx, dservice.LlamaBuildCPU, tag, "", report)
		}
		if err != nil {
			return "", err
		}
		if err := a.switched(ctx, before, had); err != nil {
			return "", err
		}
		return "llama.cpp " + name(got) + " is ready." + note, nil
	}), nil
}

// BuildRuntime builds llama.cpp from its git repository in the background.
func (a *App) BuildRuntime(ctx context.Context, ref, build string) (Job, error) {
	if j, ok := a.jobs.active(func(j Job) bool { return j.Kind == JobRuntime || j.Kind == JobSource }); ok {
		return j, apperror.NewCoded(409, "llama_busy", "llama.cpp is already being installed.", nil)
	}
	want := dservice.LlamaBuild(build)
	if build == "" {
		want = dservice.LlamaBuildCPU
	}
	if !slices.Contains([]dservice.LlamaBuild{dservice.LlamaBuildCPU, dservice.LlamaBuildMetal, dservice.LlamaBuildCUDA, dservice.LlamaBuildVulkan}, want) {
		return Job{}, apperror.New(400, "Choose the processor, CUDA, or Vulkan for a build from git.", nil)
	}
	return a.jobs.add(laneRuntime, Job{Kind: JobSource, Target: ref, Label: "llama.cpp from git"}, func(ctx context.Context, report func(dservice.LlamaProgress)) (string, error) {
		before, had := a.d.Runtimes.Active()
		got, err := a.d.Runtimes.BuildFromGit(ctx, ref, want, report)
		if err != nil {
			return "", err
		}
		if err := a.switched(ctx, before, had); err != nil {
			return "", err
		}
		return "llama.cpp " + name(got) + " is ready.", nil
	}), nil
}

// name is how a build is called in a sentence.
func name(r dservice.LlamaInstalledRuntime) string {
	switch {
	case r.Version != "":
		return r.Version
	case r.Build == dservice.LlamaBuildSource:
		return strings.TrimSpace(r.Tag + " " + r.Commit)
	}
	return r.Tag
}

// switched restarts the server on the engine just installed. When the models
// that ran before do not run on it, the previous engine comes back.
func (a *App) switched(ctx context.Context, before dservice.LlamaInstalledRuntime, had bool) error {
	err := a.Apply(ctx)
	if err == nil {
		if p, ok := a.d.Runtimes.(interface{ Prune() }); ok {
			p.Prune()
		}
		return nil
	}
	if !had || !before.Usable() || ctx.Err() != nil {
		return err
	}
	if back := a.d.Runtimes.Use(before.ID); back != nil {
		return errors.Join(err, back)
	}
	_ = a.Apply(ctx)
	return apperror.NewCoded(409, "llama_rolled_back", "The new version did not start with your models, so "+name(before)+" is back in use: "+err.Error()+".", err)
}

// UseRuntime switches to another installed engine.
func (a *App) UseRuntime(ctx context.Context, id string) error {
	before, had := a.d.Runtimes.Active()
	if err := a.d.Runtimes.Use(id); err != nil {
		return err
	}
	err := a.switched(ctx, before, had)
	a.notify(Event{})
	return err
}

// RemoveRuntime deletes an engine. The one in use is stopped first, and the
// next one installed takes over.
func (a *App) RemoveRuntime(ctx context.Context, id string) error {
	if _, ok := a.jobs.active(func(j Job) bool { return j.Kind != JobModel }); ok {
		return apperror.NewCoded(409, "llama_busy", "llama.cpp is being installed. Stop that first.", nil)
	}
	a.serve.Lock()
	active, ok := a.d.Runtimes.Active()
	if ok && active.ID == id {
		a.stop()
	}
	err := a.d.Runtimes.Remove(id)
	if err == nil && ok && active.ID == id {
		for _, r := range a.d.Runtimes.Installed() {
			if r.Usable() {
				_ = a.d.Runtimes.Use(r.ID)
				break
			}
		}
	}
	a.serve.Unlock()
	if applied := a.Apply(ctx); err == nil && !errors.Is(applied, ErrNoRuntime) {
		err = applied
	}
	a.notify(Event{})
	return err
}

// RestartServer starts the server afresh, after it gave up or misbehaved.
func (a *App) RestartServer(ctx context.Context) error {
	a.serve.Lock()
	a.stop()
	err := a.apply(ctx)
	a.serve.Unlock()
	a.notify(Event{})
	if err != nil {
		return apperror.NewCoded(409, "llama_start_failed", "llama.cpp could not start: "+sentence(err)+".", err)
	}
	return nil
}

// Log is the end of the server's own output.
func (a *App) Log() string { return a.d.Server.Log(64 << 10) }

// latestFor is how long the answer about the current version is kept. The
// project publishes stable versions weeks apart.
const latestFor = 6 * time.Hour

// CheckLatest asks which version is current. force asks again at once.
func (a *App) CheckLatest(ctx context.Context, force bool) (dservice.LlamaRelease, error) {
	a.latestMu.Lock()
	defer a.latestMu.Unlock()
	if !force && a.latest.Tag != "" && time.Since(a.latestAt) < latestFor {
		return a.latest, nil
	}
	rel, err := a.d.Runtimes.Latest(ctx)
	if err != nil {
		return dservice.LlamaRelease{}, err
	}
	a.latest, a.latestAt = rel, time.Now()
	return rel, nil
}

// Toolchain says whether a build from git can run here.
func (a *App) Toolchain(ctx context.Context) dservice.LlamaToolchain {
	return a.d.Runtimes.Toolchain(ctx)
}

// --- Models --------------------------------------------------------------------

// InstallRequest asks for one model.
type InstallRequest struct {
	Repo  string
	Quant string // "" takes the one that suits this computer
	Kind  string // the tab it was chosen on; the file itself decides
	// Use gives the model the job of its kind when nothing does it yet.
	Use bool
	// Force installs a model that is too large for this computer.
	Force bool
}

// InstallModel downloads a model in the background, and llama.cpp with it
// when that is not there yet.
func (a *App) InstallModel(ctx context.Context, req InstallRequest) (Job, error) {
	repoID, ok := dservice.ParseLlamaRepo(req.Repo)
	if !ok {
		return Job{}, apperror.New(400, "Enter a Hugging Face model as owner/name.", nil)
	}
	kind, _ := dservice.ParseLlamaKind(req.Kind)
	if kind == "" {
		kind = dservice.LlamaLLM
	}
	repo, err := a.d.Hub.Repo(ctx, repoID)
	if err != nil {
		return Job{}, err
	}
	if repo.Gated {
		return Job{}, apperror.NewCoded(403, "model_gated", "This model is not open to everyone. Its owner asks you to sign in to Hugging Face and accept terms first, which NusaShell cannot do. Choose another model.", nil)
	}
	variants := dservice.LlamaVariants(repo.Files)
	if len(variants) == 0 {
		return Job{}, apperror.NewCoded(409, "no_gguf", "This repository has no GGUF model, the format llama.cpp reads.", nil)
	}
	machine := a.d.Machine.Machine(ctx)
	pick, picked := dservice.LlamaPickFor(repo.ID, req.Quant)
	if picked {
		kind = pick.Kind
		if req.Quant == "" {
			req.Quant = pick.Quant
		}
	}
	at := dservice.DefaultLlamaVariant(machine, kind, variants)
	if req.Quant != "" {
		at = slices.IndexFunc(variants, func(v dservice.LlamaVariant) bool { return strings.EqualFold(v.Quant, req.Quant) })
		if at < 0 {
			return Job{}, apperror.New(404, "This repository has no "+req.Quant+" version any more.", nil)
		}
	}
	v := variants[at]
	if fit := dservice.FitLlamaModel(machine, kind, v.SizeBytes(), pick.ActiveBytes); fit.Level == dservice.LlamaFitTooBig && !req.Force {
		return Job{}, apperror.NewCoded(409, "model_too_big", fit.Reason, nil)
	}
	id := dservice.LlamaModelID(v.Files[0].Name)
	if m, ok := a.d.Models.Get(id); ok && !strings.EqualFold(m.Repo, repo.ID) {
		owner, _, _ := strings.Cut(repo.ID, "/")
		id = dservice.LlamaModelID(owner + "-" + id)
	}
	if m, ok := a.d.Models.Get(id); ok {
		if m.Complete {
			return Job{}, apperror.NewCoded(409, "model_installed", "This model is already on this computer.", nil)
		}
		return a.ResumeModel(ctx, id, req.Use)
	}
	label := dservice.LlamaModelLabel(repo.ID, v.Quant)
	if picked {
		label = pick.Label
	}
	m := dservice.LlamaModel{
		ID: id, Kind: kind, Label: label, Repo: repo.ID, Revision: repo.Revision, Files: v.Files, Licence: repo.Licence,
		Architecture: repo.Architecture, TrainContext: repo.Context, AddedAt: time.Now().UTC(),
		QueryPrefix: pick.QueryPrefix, PassagePrefix: pick.PassagePrefix,
	}
	if err := a.d.Models.Save(m); err != nil {
		return Job{}, err
	}
	return a.ResumeModel(ctx, id, req.Use)
}

// AddFile uses a GGUF file that is already on this computer, where it is.
func (a *App) AddFile(ctx context.Context, path, projector string, use bool) (Job, error) {
	m := dservice.LlamaModel{Kind: dservice.LlamaLLM, AddedAt: time.Now().UTC()}
	for _, f := range []struct{ path, role string }{{path, "model"}, {projector, "projector"}} {
		f.path = strings.Trim(strings.TrimSpace(f.path), `"`) // Windows copies a path in quotes
		if f.path == "" {
			if f.role == "model" {
				return Job{}, apperror.New(400, "Enter the path of a GGUF file.", nil)
			}
			continue
		}
		file, err := a.d.LocalFile(f.path)
		if err != nil {
			return Job{}, err
		}
		file.Role = f.role
		m.Files = append(m.Files, file)
	}
	name := m.Files[0].Name
	m.ID = dservice.LlamaModelID(name)
	m.Label = dservice.LlamaModelLabel(strings.TrimSuffix(name, ".gguf"), "")
	if have, ok := a.d.Models.Get(m.ID); ok {
		if have.Files[0].Path != m.Files[0].Path {
			return Job{}, apperror.NewCoded(409, "model_installed", "A model with this name is already on this computer: "+have.Label+".", nil)
		}
		m.Context, m.QueryPrefix, m.PassagePrefix = have.Context, have.QueryPrefix, have.PassagePrefix
	}
	if err := a.d.Models.Save(m); err != nil {
		return Job{}, err
	}
	if _, err := a.d.Models.Inspect(m.ID); err != nil {
		_ = a.d.Models.Remove(m.ID)
		return Job{}, err
	}
	return a.ResumeModel(ctx, m.ID, use)
}

// ensureRuntime queues the engine when a model needs it and none is there.
func (a *App) ensureRuntime(ctx context.Context) error {
	if r, ok := a.d.Runtimes.Active(); ok && r.Usable() {
		return nil
	}
	if _, ok := a.jobs.active(func(j Job) bool { return j.Kind != JobModel }); ok {
		return nil
	}
	// An engine the owner already has is used before another is downloaded.
	for _, r := range a.d.Runtimes.Installed() {
		if r.Usable() {
			return a.d.Runtimes.Use(r.ID)
		}
	}
	_, err := a.InstallRuntime(ctx, "", "")
	return err
}

// ResumeModel continues a download, or checks a model again that could not
// be used.
func (a *App) ResumeModel(ctx context.Context, id string, use bool) (Job, error) {
	m, ok := a.d.Models.Get(id)
	if !ok {
		return Job{}, apperror.New(404, "This model is not on this computer.", nil)
	}
	if j, ok := a.jobs.active(func(j Job) bool { return j.Kind == JobModel && j.Target == id }); ok {
		return j, nil
	}
	if err := a.ensureRuntime(ctx); err != nil {
		return Job{}, err
	}
	return a.jobs.add(laneModel, Job{Kind: JobModel, Target: id, Label: m.Label, Done: m.HaveBytes, Total: m.SizeBytes()},
		func(ctx context.Context, report func(dservice.LlamaProgress)) (string, error) {
			m, err := a.d.Models.Fetch(ctx, id, func(f dservice.LlamaModelFile) string {
				return a.d.Hub.FileURL(m.Repo, m.Revision, f.Name)
			}, report)
			if err != nil {
				return "", err
			}
			report(dservice.LlamaProgress{Phase: dservice.LlamaPhaseCheck, Message: "Waiting for llama.cpp"})
			if err := a.jobs.waitLane(ctx, laneRuntime); err != nil {
				return "", err
			}
			report(dservice.LlamaProgress{Phase: dservice.LlamaPhaseCheck})
			if err := a.check(ctx, m); err != nil {
				return "", err
			}
			line := m.Label + " is ready."
			if use {
				taken, err := a.takeRole(m)
				switch {
				case err != nil:
					line += " It could not be put to use: " + sentence(err) + "."
				case taken:
					line = m.Label + " is ready and in use."
				}
			}
			return line, nil
		}), nil
}

// check starts the model once. A model counts as ready only after that.
func (a *App) check(ctx context.Context, m dservice.LlamaModel) error {
	if err := a.Apply(ctx); err != nil {
		return err
	}
	if !a.d.Settings().Enabled {
		return nil // switched off on purpose; the check comes with its first use
	}
	lctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	err := a.d.Server.Load(lctx, m.ID)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	problem := ""
	if err != nil {
		problem = "llama.cpp could not load it: " + strings.TrimRight(err.Error(), ".") + "."
		if errors.Is(err, context.DeadlineExceeded) {
			problem = "It did not finish loading within 10 minutes."
		}
		// Short memory at this moment is the usual cause, and says nothing
		// about the model.
		need := dservice.LlamaNeedBytes(m.Kind, m.SizeBytes())
		if free := a.d.Machine.Machine(ctx).FreeMemoryBytes; free > 0 && free < need {
			problem += fmt.Sprintf(" It needs about %s of memory and %s is free right now. Close some apps, then check it again.", dservice.SizeGB(need), dservice.SizeGB(free))
		}
	}
	if problem != m.Problem {
		m.Problem = problem
		if err := a.d.Models.Save(m); err != nil {
			return err
		}
		a.serve.Lock()
		if port := a.d.Server.State().Port; port > 0 {
			_ = a.sync(ctx, port, true)
		}
		a.serve.Unlock()
	}
	if problem != "" {
		return apperror.NewCoded(409, "model_does_not_load", problem, err)
	}
	return nil
}

// takeRole gives the model the job of its kind when nothing does it yet. The
// guard and new threads are the owner's to hand out.
func (a *App) takeRole(m dservice.LlamaModel) (bool, error) {
	if m.Kind == dservice.LlamaDecision || m.Kind == dservice.LlamaLLM {
		return false, nil
	}
	all, err := a.d.Roles.All()
	if err != nil {
		return false, err
	}
	role := m.Kind.Role()
	if as := all[role]; as.Other || as.Provider != "" {
		return false, nil
	}
	if err := a.d.Roles.Assign(role, dservice.LlamaProviderID, m.ID); err != nil {
		return false, err
	}
	return true, nil
}

// StopJob stops a job, or dismisses one that failed.
func (a *App) StopJob(id string) error {
	if !a.jobs.cancel(id, false) {
		return apperror.New(404, "This is no longer running.", nil)
	}
	return nil
}

// RemoveModel deletes a model with its files. One that does a job is kept
// unless force says so; its roles are then cleared.
func (a *App) RemoveModel(ctx context.Context, id string, force bool) error {
	m, ok := a.d.Models.Get(id)
	if !ok {
		return apperror.New(404, "This model is not on this computer.", nil)
	}
	roles := a.rolesOf(id)
	if len(roles) > 0 && !force {
		return apperror.NewCodedExtra(409, "model_in_use", m.Label+" is in use.", map[string]any{"roles": roles}, nil)
	}
	for _, role := range roles {
		if err := a.d.Roles.Assign(role, "", ""); err != nil {
			return err
		}
	}
	if j, ok := a.jobs.active(func(j Job) bool { return j.Kind == JobModel && j.Target == id }); ok {
		a.jobs.cancel(j.ID, true)
	}
	a.jobs.dismiss(func(j Job) bool { return j.Kind == JobModel && j.Target == id })
	a.serve.Lock()
	// The server must let go of the files before they can be deleted. One
	// that will not is stopped.
	if err := a.d.Server.Unload(ctx, id); err != nil {
		a.stop()
	}
	err := a.d.Models.Remove(id)
	applied := a.apply(ctx)
	a.serve.Unlock()
	a.notify(Event{})
	if err != nil {
		return err
	}
	if applied != nil && !errors.Is(applied, ErrNoRuntime) {
		return applied
	}
	return nil
}

// UnloadModel frees one model's memory now.
func (a *App) UnloadModel(ctx context.Context, id string) error {
	err := a.d.Server.Unload(ctx, id)
	a.notify(Event{})
	return err
}

// Context limits an owner may set for a text model.
const (
	minContext = 2048
	maxContext = 1 << 20
)

// SetContext changes how much a text model reads at once. 0 goes back to
// what this computer's memory allows.
func (a *App) SetContext(ctx context.Context, id string, tokens int) error {
	m, ok := a.d.Models.Get(id)
	if !ok {
		return apperror.New(404, "This model is not on this computer.", nil)
	}
	limit := maxContext
	if m.TrainContext > 0 {
		limit = m.TrainContext
	}
	if tokens != 0 && (tokens < min(minContext, limit) || tokens > limit) {
		return apperror.New(400, fmt.Sprintf("Choose between %d and %d tokens.", min(minContext, limit), limit), nil)
	}
	m.Context = tokens
	if err := a.d.Models.Save(m); err != nil {
		return err
	}
	err := a.Apply(ctx)
	a.notify(Event{})
	if errors.Is(err, ErrNoRuntime) {
		return nil
	}
	return err
}
