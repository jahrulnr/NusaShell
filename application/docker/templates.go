package appdocker

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Settings is a container's settings on the wire.
type Settings struct {
	Folder      string            `json:"folder"`
	MemoryMB    int               `json:"memoryMb"`
	CPUs        float64           `json:"cpus"`
	Internet    bool              `json:"internet"`
	Setup       string            `json:"setup"`
	Env         map[string]string `json:"env"`
	Secrets     []string          `json:"secrets"`
	IdleMinutes int               `json:"idleMinutes"`
}

func settingsView(s aggregate.DockerSettings) Settings {
	out := Settings(s)
	if out.Env == nil {
		out.Env = map[string]string{}
	}
	if out.Secrets == nil {
		out.Secrets = []string{}
	}
	return out
}

// Template states.
const (
	TemplateReady    = "ready"     // the image matches the text
	TemplateOutdated = "outdated"  // an older image works, the newest text was not built
	TemplateUnbuilt  = "not_built" // there is no image in the chosen Docker
)

// TemplateView is the template projection.
type TemplateView struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Dockerfile string   `json:"dockerfile"`
	Image      string   `json:"image"`
	HostID     string   `json:"hostId"` // "" is this computer's Docker
	Settings   Settings `json:"settings"`
	State      string   `json:"state"`
	// Git: the image has it. Arch is the processor it is for.
	Git       bool       `json:"git"`
	Arch      string     `json:"arch,omitempty"`
	BuiltAt   *time.Time `json:"builtAt,omitempty"`
	Error     string     `json:"error,omitempty"`
	Code      string     `json:"code,omitempty"`
	Job       *Job       `json:"job,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
}

func (a *App) templateView(t aggregate.DockerTemplate, endpoint string) TemplateView {
	s, b := t.Spec(), t.Build()
	v := TemplateView{ID: t.ID(), Name: s.Name, Dockerfile: s.Dockerfile, Image: s.Image, HostID: s.HostID, Settings: settingsView(s.Settings),
		State: TemplateUnbuilt, Error: b.Error, Code: b.ErrorCode, Job: a.job(t.ID()), CreatedAt: t.CreatedAt(), UpdatedAt: t.UpdatedAt()}
	if b.Image != "" && (endpoint == "" || b.Endpoint == endpoint) {
		v.State, v.Git, v.Arch, v.BuiltAt = TemplateOutdated, b.Git, b.Arch, &b.At
		if t.Current(b.Endpoint) {
			v.State = TemplateReady
		}
	}
	if b.ErrorSource != s.Source() {
		v.Error, v.Code = "", "" // about a text that is gone
	}
	return v
}

// current answers the id of the Docker in use, "" when there is none to ask.
func (a *App) current(ctx context.Context) (string, error) {
	chosen, err := a.endpoint(ctx)
	if err != nil || chosen != "" {
		return chosen, err
	}
	return a.d.Engine.Status(ctx, "").Endpoint.ID, nil
}

// Templates lists every template.
func (a *App) Templates(ctx context.Context) ([]TemplateView, error) {
	list, err := a.d.Store.Templates(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]TemplateView, 0, len(list))
	if len(list) == 0 {
		return out, nil
	}
	target := a.targets(ctx)
	for _, t := range list {
		endpoint, err := target(t)
		if err != nil {
			return nil, err
		}
		out = append(out, a.templateView(t, endpoint))
	}
	return out, nil
}

// TemplateInput is a whole template as the editor submits it.
type TemplateInput struct {
	Name       string   `json:"name"`
	Dockerfile string   `json:"dockerfile"`
	Image      string   `json:"image"`
	HostID     string   `json:"hostId"`
	Settings   Settings `json:"settings"`
	// SecretValues is write-only; a secret left out keeps its value.
	SecretValues map[string]string `json:"secretValues"`
	// UpdatedAt is the version the edit was based on; zero skips the check.
	UpdatedAt time.Time `json:"updatedAt"`
}

func (in TemplateInput) spec() aggregate.DockerTemplateSpec {
	return aggregate.DockerTemplateSpec{Name: in.Name, Dockerfile: in.Dockerfile, Image: in.Image, HostID: in.HostID, Settings: aggregate.DockerSettings(in.Settings)}
}

// CreateTemplate keeps a template and starts building it.
func (a *App) CreateTemplate(ctx context.Context, in TemplateInput) (TemplateView, error) {
	now := time.Now()
	t, err := aggregate.NewDockerTemplate("", in.spec(), aggregate.DockerBuild{}, now, now)
	if err != nil {
		return TemplateView{}, refuse(err.Error())
	}
	return a.saveTemplate(ctx, t, nil, in.SecretValues)
}

// UpdateTemplate keeps an edit and builds when what the image is made from
// changed. Containers that exist stay as they are.
func (a *App) UpdateTemplate(ctx context.Context, id string, in TemplateInput) (TemplateView, error) {
	t, err := a.d.Store.Template(ctx, id)
	if err != nil {
		return TemplateView{}, err
	}
	if !in.UpdatedAt.IsZero() && !in.UpdatedAt.Equal(t.UpdatedAt()) {
		return TemplateView{}, apperror.New(409, "this template changed since you opened it; reload and try again", errors.New("stale docker template edit"))
	}
	before := t.Spec().Settings.Secrets
	if err := t.Configure(in.spec(), time.Now()); err != nil {
		return TemplateView{}, refuse(err.Error())
	}
	return a.saveTemplate(ctx, t, before, in.SecretValues)
}

func (a *App) saveTemplate(ctx context.Context, t aggregate.DockerTemplate, before []string, values map[string]string) (TemplateView, error) {
	if id := t.Spec().HostID; id != "" {
		if _, err := a.d.Store.Host(ctx, id); err != nil {
			return TemplateView{}, err
		}
	}
	now := t.Spec().Settings.Secrets
	for _, name := range now {
		if values[name] == "" && !slices.Contains(before, name) {
			return TemplateView{}, refuse("enter a value for the secret " + name)
		}
	}
	for _, name := range now {
		if v := values[name]; v != "" {
			if err := a.d.Secrets.Set(ctx, drepo.DockerSecretKey(t.ID(), name), v); err != nil {
				return TemplateView{}, err
			}
		}
	}
	if err := a.d.Store.PutTemplate(ctx, t); err != nil {
		return TemplateView{}, err
	}
	a.dropSecrets(ctx, t.ID(), slices.DeleteFunc(slices.Clone(before), func(n string) bool { return slices.Contains(now, n) }))
	endpoint, err := a.target(ctx, t)
	if err != nil {
		return TemplateView{}, err
	}
	// A host far away is not waited for here: a build says itself when it
	// does not answer.
	if !t.Current(endpoint) && (onHost(endpoint) || a.d.Engine.Status(ctx, endpoint).State == dservice.DockerReady) {
		a.build(t.ID())
	}
	return a.templateView(t, endpoint), nil
}

// dropSecrets removes vault entries nothing names any more. What made them
// unused is saved already, so a failure is logged rather than answered.
func (a *App) dropSecrets(ctx context.Context, id string, names []string) {
	for _, name := range names {
		err := a.d.Secrets.Delete(ctx, drepo.DockerSecretKey(id, name))
		if err != nil && apperror.As(err).StatusCode() != 404 {
			slog.Warn("a Docker template's secret could not be removed", "template", id, "err", err)
		}
	}
}

// DeleteTemplate removes a template. Its containers stay; its secrets go,
// and commands in those containers no longer get them.
func (a *App) DeleteTemplate(ctx context.Context, id string) error {
	t, err := a.d.Store.Template(ctx, id)
	if err != nil {
		return err
	}
	a.mu.Lock()
	if j := a.jobs[id]; j != nil {
		j.cancel()
	}
	a.mu.Unlock()
	if err := a.d.Store.DeleteTemplate(ctx, id); err != nil {
		return err
	}
	a.dropSecrets(ctx, id, t.Spec().Settings.Secrets)
	if b := t.Build(); b.Image != "" {
		a.wg.Go(func() {
			ctx, cancel := a.cleanup()
			defer cancel()
			if err := a.d.Engine.RemoveTemplateImage(ctx, b.Endpoint, id); err != nil {
				slog.Warn("a Docker template's image could not be removed", "template", id, "err", err)
			}
		})
	}
	return nil
}

// Build builds a template's image again, for updates in what it is based on.
func (a *App) Build(ctx context.Context, id string) (Job, error) {
	if _, err := a.d.Store.Template(ctx, id); err != nil {
		return Job{}, err
	}
	return a.build(id), nil
}

func (a *App) build(id string) Job {
	return a.start(id, func(ctx context.Context, j *job) error {
		t, err := a.d.Store.Template(ctx, id)
		if err != nil {
			return err
		}
		endpoint, err := a.target(ctx, t)
		if err != nil {
			return err
		}
		spec, before := t.Spec(), t.Build()
		var img dservice.DockerImage
		if spec.Dockerfile != "" {
			j.step("Building")
			img, err = a.d.Engine.Build(ctx, endpoint, id, spec.Dockerfile, j)
		} else {
			j.step("Fetching " + spec.Image)
			img, err = a.d.Engine.Pull(ctx, endpoint, id, spec.Image, j)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		save := context.WithoutCancel(ctx)
		if err != nil {
			t.BuildFailed(spec.Source(), codeOf(err), sentence(err))
			return errors.Join(err, a.d.Store.PutBuild(save, t))
		}
		t.Built(aggregate.DockerBuild{Endpoint: endpoint, Image: img.ID, Source: spec.Source(), Arch: img.Arch, Git: img.Git, At: time.Now().UTC()})
		if err := a.d.Store.PutBuild(save, t); err != nil {
			return err
		}
		if before.Image != "" && (before.Image != img.ID || before.Endpoint != endpoint) {
			a.dropOld(save, id, before, endpoint)
		}
		return nil
	})
}

// dropOld removes the image a build replaced. One on another Docker goes in
// the background: that Docker may be the reason for the move.
func (a *App) dropOld(ctx context.Context, template string, old aggregate.DockerBuild, endpoint string) {
	if old.Endpoint == endpoint {
		a.dropImage(ctx, endpoint, old.Image)
		return
	}
	a.wg.Go(func() {
		ctx, cancel := a.cleanup()
		defer cancel()
		if err := a.d.Engine.RemoveTemplateImage(ctx, old.Endpoint, template); err != nil {
			slog.Warn("an image on another Docker could not be removed", "template", template, "err", err)
		}
	})
}

// dropImage removes an image no container of ours was made from.
func (a *App) dropImage(ctx context.Context, endpoint, image string) {
	containers, err := a.d.Store.Containers(ctx)
	if err != nil || slices.ContainsFunc(containers, func(c aggregate.DockerContainer) bool { return c.Image() == image && c.Endpoint() == endpoint }) {
		return
	}
	templates, err := a.d.Store.Templates(ctx)
	if err != nil || slices.ContainsFunc(templates, func(t aggregate.DockerTemplate) bool {
		return t.Build().Image == image && t.Build().Endpoint == endpoint
	}) {
		return
	}
	if err := a.d.Engine.RemoveImage(ctx, endpoint, image); err != nil {
		slog.Warn("an old Docker image could not be removed", "image", image, "err", err)
	}
}

// fileMark starts the line that carries a template's settings in an
// exported file. It is the last line, because a Dockerfile's first ones can
// mean something to Docker.
const fileMark = "# nusashell-template: "

type fileHeader struct {
	Name     string   `json:"name"`
	Image    string   `json:"image,omitempty"`
	Settings Settings `json:"settings"`
}

// Export answers a template as one file: its Dockerfile, which works
// without NusaShell, and a comment with the rest. Secrets go by name only.
func (a *App) Export(ctx context.Context, id string) (name, text string, err error) {
	t, err := a.d.Store.Template(ctx, id)
	if err != nil {
		return "", "", err
	}
	s := t.Spec()
	head, err := json.Marshal(fileHeader{Name: s.Name, Image: s.Image, Settings: settingsView(s.Settings)})
	if err != nil {
		return "", "", err
	}
	text = s.Dockerfile
	if text == "" {
		text = "FROM " + s.Image + "\n"
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	name = strings.Trim(unsafeName.ReplaceAllString(s.Name, "-"), "-.")
	if name == "" {
		name = "template"
	}
	return name + ".Dockerfile", text + "\n" + fileMark + string(head) + "\n", nil
}

var unsafeName = regexp.MustCompile(`[^\p{L}\p{N}._-]+`)

// Import reads a file the owner picked and answers the template it
// describes, without keeping or building anything: the owner looks first.
func (a *App) Import(filename, text string) (TemplateInput, error) {
	text = strings.TrimPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "\ufeff")
	in := TemplateInput{Settings: DefaultSettings()}
	body, mark, found := strings.Cut("\n"+text, "\n"+fileMark)
	if found {
		var head fileHeader
		line, rest, _ := strings.Cut(mark, "\n")
		if err := json.Unmarshal([]byte(line), &head); err != nil {
			return in, refuse("the settings line of this file cannot be read; remove the line that starts with " + strings.TrimSpace(fileMark))
		}
		in.Name, in.Image, in.Settings = head.Name, head.Image, settingsView(aggregate.DockerSettings(head.Settings))
		text = strings.Trim(body, "\n") + "\n"
		if rest = strings.TrimSpace(rest); rest != "" {
			text += rest + "\n"
		}
	}
	if in.Image == "" {
		in.Dockerfile = text
	}
	if strings.TrimSpace(in.Name) == "" {
		base := path.Base(strings.ReplaceAll(filename, `\`, "/"))
		base = strings.TrimSuffix(strings.TrimSuffix(base, ".Dockerfile"), ".dockerfile")
		if base == "" || base == "." || strings.EqualFold(base, "Dockerfile") {
			base = "Imported"
		}
		in.Name = base
	}
	if in.Image == "" && !from.MatchString(in.Dockerfile) {
		return in, refuse("this file is not a Dockerfile: it has no FROM line")
	}
	if _, err := aggregate.NewDockerTemplate("", in.spec(), aggregate.DockerBuild{}, time.Time{}, time.Time{}); err != nil {
		return in, refuse(err.Error())
	}
	in.Settings.Env = maps.Clone(in.Settings.Env)
	return in, nil
}

var from = regexp.MustCompile(`(?im)^\s*FROM\s+\S`)

// DefaultSettings is what a new template starts with.
func DefaultSettings() Settings {
	return Settings{Folder: aggregate.DockerFolder, MemoryMB: 4096, CPUs: 2, Internet: true, Env: map[string]string{}, Secrets: []string{}}
}
