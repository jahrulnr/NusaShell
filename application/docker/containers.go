package appdocker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// box is what this server knows of a container it works with.
type box struct {
	// open serializes making, starting, and stopping it.
	open sync.Mutex

	// The rest is guarded by App.mu.
	mine  bool // this server worked with it
	up    bool // it was started from here
	holds int  // commands, terminals, and ports that keep it running
	used  time.Time
	idle  time.Duration
	// setup closes when the setup command that runs now has ended.
	setup chan struct{}
	// note is told to the thread with its next command, once.
	note  string
	ports []*port
	// state is what Docker said last, shown while it takes its time.
	state string
}

func (a *App) box(id string) *box {
	a.mu.Lock()
	defer a.mu.Unlock()
	b := a.boxes[id]
	if b == nil {
		b = &box{}
		a.boxes[id] = b
	}
	return b
}

// running lists the containers started from here.
func (a *App) running() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for id, b := range a.boxes {
		if b.up {
			out = append(out, id)
		}
	}
	return out
}

// Container states.
const (
	ContainerRunning = "running"
	ContainerStopped = "stopped"
	ContainerNew     = "new"     // nothing was made in Docker yet
	ContainerMissing = "missing" // deleted outside NusaShell; made again on use
	ContainerUnknown = "unknown" // its Docker does not answer
)

// ContainerView is the container projection.
type ContainerView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	TemplateID string `json:"templateId"`
	// TemplateName is empty when the template was deleted.
	TemplateName string                     `json:"templateName,omitempty"`
	State        string                     `json:"state"`
	Busy         bool                       `json:"busy"`
	Settings     Settings                   `json:"settings"`
	Setup        aggregate.DockerSetupState `json:"setup"`
	SetupLog     string                     `json:"setupLog,omitempty"`
	Threads      []Thread                   `json:"threads"`
	Ports        []PortView                 `json:"ports"`
	// HostID is the saved host it is on, empty on this computer.
	HostID string `json:"hostId,omitempty"`
	// Host names the Docker it is on when that is a saved host, or another
	// one of this computer than the one in use.
	Host      string    `json:"host,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UsedAt    time.Time `json:"usedAt"`
}

// Containers lists every container with the state Docker reports now.
func (a *App) Containers(ctx context.Context) ([]ContainerView, error) {
	list, err := a.d.Store.Containers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ContainerView, len(list))
	if len(list) == 0 {
		return out, nil
	}
	threads, err := a.d.Threads(ctx)
	if err != nil {
		return nil, err
	}
	templates, err := a.d.Store.Templates(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, t := range templates {
		names[t.ID()] = t.Spec().Name
	}
	place, err := a.places(ctx)
	if err != nil {
		return nil, err
	}
	current := ""
	if slices.ContainsFunc(list, func(c aggregate.DockerContainer) bool { return !onHost(c.Endpoint()) }) {
		if current, err = a.current(ctx); err != nil {
			return nil, err
		}
	}
	var wg sync.WaitGroup
	for i, c := range list {
		wg.Go(func() {
			out[i] = a.containerView(ctx, c, names[c.TemplateID()], threads[c.ID()])
			if out[i].Host = place(c.Endpoint()); out[i].Host == "" && c.Endpoint() != current {
				out[i].Host = c.Endpoint()
			}
		})
	}
	wg.Wait()
	return out, nil
}

func (a *App) containerView(ctx context.Context, c aggregate.DockerContainer, template string, threads []Thread) ContainerView {
	v := ContainerView{ID: c.ID(), Name: c.Name(), TemplateID: c.TemplateID(), TemplateName: template, State: ContainerNew,
		Settings: settingsView(c.Settings()), Setup: c.Setup(), SetupLog: c.SetupLog(), Threads: threads,
		HostID: hostID(c.Endpoint()), Ports: a.openPorts(c.ID()), CreatedAt: c.CreatedAt(), UsedAt: c.UsedAt()}
	if v.Threads == nil {
		v.Threads = []Thread{}
	}
	a.mu.Lock()
	if b := a.boxes[c.ID()]; b != nil {
		v.Busy = b.holds > 0
		if b.used.After(v.UsedAt) {
			v.UsedAt = b.used.UTC()
		}
	}
	a.mu.Unlock()
	if !c.Made() {
		return v
	}
	v.State = a.state(ctx, c)
	return v
}

// stateWait is how long a list waits for one Docker. A far one that takes
// longer is shown as it was, and announced when it turns out otherwise.
const stateWait = 2 * time.Second

func (a *App) state(ctx context.Context, c aggregate.DockerContainer) string {
	b := a.box(c.ID())
	told := make(chan string, 1)
	go func() {
		p, err := a.d.Engine.Presence(a.ctx, c)
		state := ContainerStopped
		switch {
		case err != nil:
			state = ContainerUnknown
		case !p.Container:
			state = ContainerMissing
		case p.Running:
			state = ContainerRunning
		}
		a.mu.Lock()
		changed := b.state != state
		b.state = state
		a.mu.Unlock()
		select {
		case told <- state:
		default: // the list went on without it
			if changed {
				a.d.Changed(c.ID())
			}
		}
	}()
	late := time.NewTimer(stateWait)
	defer late.Stop()
	select {
	case state := <-told:
		return state
	case <-late.C:
	case <-ctx.Done():
	}
	select {
	case told <- "": // from here on the answer is announced
	case state := <-told:
		return state
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return cmp.Or(b.state, ContainerUnknown)
}

// Container answers one container.
func (a *App) Container(ctx context.Context, id string) (ContainerView, error) {
	c, err := a.d.Store.Container(ctx, id)
	if err != nil {
		return ContainerView{}, err
	}
	threads, err := a.d.Threads(ctx)
	if err != nil {
		return ContainerView{}, err
	}
	name := ""
	if t, err := a.d.Store.Template(ctx, c.TemplateID()); err == nil {
		name = t.Spec().Name
	}
	v := a.containerView(ctx, c, name, threads[id])
	if place, err := a.places(ctx); err == nil {
		v.Host = place(c.Endpoint())
	}
	return v, nil
}

// CreateContainer makes a container of a template. Docker is asked for it
// when a thread first works there, so one nobody uses costs nothing.
func (a *App) CreateContainer(ctx context.Context, templateID, name string) (ContainerView, error) {
	t, err := a.d.Store.Template(ctx, templateID)
	if err != nil {
		return ContainerView{}, err
	}
	endpoint, err := a.target(ctx, t)
	if err != nil {
		return ContainerView{}, err
	}
	unbuilt := apperror.NewCoded(409, "docker_not_built", "build the template "+t.Spec().Name+" first", nil)
	if b := t.Build(); b.Image == "" || b.Endpoint != endpoint {
		return ContainerView{}, unbuilt
	}
	if has, err := a.d.Engine.HasImage(ctx, endpoint, t.Build().Image); err != nil {
		return ContainerView{}, Answer(err)
	} else if !has {
		t.Built(aggregate.DockerBuild{})
		if err := a.d.Store.PutBuild(ctx, t); err != nil {
			return ContainerView{}, err
		}
		return ContainerView{}, unbuilt
	}
	if strings.TrimSpace(name) == "" {
		if name, err = a.freeName(ctx, t.Spec().Name); err != nil {
			return ContainerView{}, err
		}
	}
	c, err := aggregate.NewDockerContainer(name, t, time.Now())
	if err != nil {
		return ContainerView{}, refuse(err.Error())
	}
	if err := a.d.Store.PutContainer(ctx, c); err != nil {
		return ContainerView{}, err
	}
	return a.Container(ctx, c.ID())
}

// freeName answers "Go 1", "Go 2", … whichever is not taken.
func (a *App) freeName(ctx context.Context, template string) (string, error) {
	list, err := a.d.Store.Containers(ctx)
	if err != nil {
		return "", err
	}
	taken := map[string]bool{}
	for _, c := range list {
		taken[c.Name()] = true
	}
	base := []rune(template)
	base = base[:min(len(base), 72)]
	for n := 1; ; n++ {
		if name := fmt.Sprintf("%s %d", string(base), n); !taken[name] {
			return name, nil
		}
	}
}

// RenameContainer gives a container another name.
func (a *App) RenameContainer(ctx context.Context, id, name string) (ContainerView, error) {
	c, err := a.d.Store.Container(ctx, id)
	if err != nil {
		return ContainerView{}, err
	}
	if err := c.Rename(name); err != nil {
		return ContainerView{}, refuse(err.Error())
	}
	if err := a.d.Store.PutContainer(ctx, c); err != nil {
		return ContainerView{}, err
	}
	return a.Container(ctx, id)
}

// Opened is a container ready for a command.
type Opened struct {
	Container aggregate.DockerContainer
	// Secrets go to commands and nowhere else.
	Secrets map[string]string
}

// setupPatience is how long a call waits for a setup command before it says
// that one is still running. The command itself goes on.
const setupPatience = 3 * time.Minute

// Open makes a container ready: made when it is missing, started when it is
// stopped, set up when it is new.
func (a *App) Open(ctx context.Context, id string) (Opened, error) {
	c, err := a.d.Store.Container(ctx, id)
	if err != nil {
		return Opened{}, err
	}
	b := a.box(id)
	b.open.Lock()
	c, err = a.ensure(ctx, c, b)
	b.open.Unlock()
	if err != nil {
		return Opened{}, &dservice.DockerUseError{Container: c.Name(), Err: err}
	}
	a.mu.Lock()
	b.used = time.Now()
	wait := b.setup
	a.mu.Unlock()
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return Opened{}, ctx.Err()
		case <-time.After(setupPatience):
			return Opened{}, &dservice.DockerUseError{Container: c.Name(),
				Err: errors.New("its setup command is still running; try again in a few minutes")}
		}
	}
	secrets, err := a.secrets(ctx, c)
	return Opened{Container: c, Secrets: secrets}, err
}

func (a *App) secrets(ctx context.Context, c aggregate.DockerContainer) (map[string]string, error) {
	out := map[string]string{}
	for _, name := range c.Settings().Secrets {
		v, err := a.d.Secrets.Get(ctx, drepo.DockerSecretKey(c.TemplateID(), name))
		if err != nil {
			if apperror.As(err).StatusCode() == 404 {
				continue // removed with its template
			}
			return nil, err
		}
		out[name] = v
	}
	return out, nil
}

// ensure brings the container up. Callers hold b.open.
func (a *App) ensure(ctx context.Context, c aggregate.DockerContainer, b *box) (aggregate.DockerContainer, error) {
	a.mu.Lock()
	b.mine = true
	a.mu.Unlock()
	if c.Settings().Internet {
		p, err := a.d.Engine.Presence(ctx, c)
		if err != nil {
			return c, err
		}
		if !p.Running && !a.d.LoginRequired() && a.d.Engine.Status(ctx, c.Endpoint()).HostLoopback {
			return c, apperror.NewCoded(409, "docker_needs_login",
				"programs in it could use NusaShell itself on this computer. Set “Ask for a login” to Always in Settings → General → Server, or turn off internet in the template", nil)
		}
	}
	fresh, err := a.d.Engine.Ensure(ctx, c)
	if err != nil {
		return c, err
	}
	if !fresh.Started {
		a.mark(b, c, true)
		return c, nil
	}
	rec := c.Record()
	if fresh.Container {
		note := ""
		if rec.Made {
			note = "This container was deleted outside NusaShell and made again: programs installed in it are gone, the files in " + rec.Settings.Folder + " are still there."
			if fresh.Volume {
				note = "This container and its files were deleted outside NusaShell. It was made again, empty."
			}
		}
		a.mu.Lock()
		b.note = note
		a.mu.Unlock()
		rec.Made, rec.Setup, rec.SetupLog = true, aggregate.DockerSetupNone, ""
	}
	rec.UsedAt = time.Now()
	if c, err = aggregate.RestoreDockerContainer(rec); err != nil {
		return c, err
	}
	if err := a.d.Store.PutContainer(ctx, c); err != nil {
		return c, err
	}
	a.mark(b, c, true)
	// One that was cut short runs again: it may have done half its work.
	if rec.Settings.Setup != "" && (rec.Setup == aggregate.DockerSetupNone || rec.Setup == aggregate.DockerSetupRunning) {
		a.runSetup(c, b)
	}
	return c, nil
}

func (a *App) mark(b *box, c aggregate.DockerContainer, up bool) {
	a.mu.Lock()
	b.up, b.idle = up, c.Settings().Idle()
	a.mu.Unlock()
}

// runSetup runs the setup command in the background, so a call that gives
// up does not end it half-way. Callers hold b.open.
func (a *App) runSetup(c aggregate.DockerContainer, b *box) {
	done := make(chan struct{})
	a.mu.Lock()
	if b.setup != nil {
		a.mu.Unlock()
		return
	}
	b.setup = done
	a.mu.Unlock()
	release := a.Hold(c.ID())
	a.wg.Go(func() {
		defer release()
		defer func() {
			a.mu.Lock()
			b.setup = nil
			a.mu.Unlock()
			close(done)
		}()
		a.saveSetup(c.ID(), aggregate.DockerSetupRunning, "")
		log := &job{notify: func(Job) {}}
		env, err := a.secrets(a.ctx, c)
		code := 0
		if err == nil {
			code, err = a.d.Engine.Run(a.ctx, c, c.Settings().Setup, env, log)
		}
		if a.ctx.Err() != nil {
			return // it stays "running" and starts over next time
		}
		state, text := aggregate.DockerSetupDone, log.snapshot().Log
		if err != nil || code != 0 {
			state = aggregate.DockerSetupFailed
			if err != nil {
				text += "\n" + err.Error()
			} else {
				text += fmt.Sprintf("\nexit status %d", code)
			}
			a.mu.Lock()
			b.note = strings.TrimSpace(b.note + "\nThe container's setup command failed: " + lastLines(text, 5))
			a.mu.Unlock()
		}
		a.saveSetup(c.ID(), state, text)
	})
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

func (a *App) saveSetup(id string, state aggregate.DockerSetupState, log string) {
	ctx := context.WithoutCancel(a.ctx)
	c, err := a.d.Store.Container(ctx, id)
	if err == nil {
		rec := c.Record()
		rec.Setup, rec.SetupLog = state, strings.TrimSpace(log)
		if c, err = aggregate.RestoreDockerContainer(rec); err == nil {
			err = a.d.Store.PutContainer(ctx, c)
		}
	}
	if err != nil && apperror.As(err).StatusCode() != 404 {
		slog.Warn("a container's setup could not be recorded", "container", id, "err", err)
	}
}

// RunSetup runs a container's setup command again.
func (a *App) RunSetup(ctx context.Context, id string) (ContainerView, error) {
	c, err := a.d.Store.Container(ctx, id)
	if err != nil {
		return ContainerView{}, err
	}
	if c.Settings().Setup == "" {
		return ContainerView{}, refuse("this container has no setup command")
	}
	b := a.box(id)
	b.open.Lock()
	defer b.open.Unlock()
	if c, err = a.ensure(ctx, c, b); err != nil {
		return ContainerView{}, Answer(err)
	}
	a.runSetup(c, b)
	return a.Container(ctx, id)
}

// Hold keeps a container running until release is called.
func (a *App) Hold(id string) (release func()) {
	b := a.box(id)
	a.mu.Lock()
	b.holds++
	a.mu.Unlock()
	return sync.OnceFunc(func() {
		a.mu.Lock()
		b.holds--
		b.used = time.Now()
		a.mu.Unlock()
	})
}

// Note answers what the thread should know about its container, once.
func (a *App) Note(id string) string {
	b := a.box(id)
	a.mu.Lock()
	defer a.mu.Unlock()
	note := b.note
	b.note = ""
	return note
}

// StopContainer stops a container. What runs in it ends; its files stay.
func (a *App) StopContainer(ctx context.Context, id string) (ContainerView, error) {
	c, err := a.d.Store.Container(ctx, id)
	if err != nil {
		return ContainerView{}, err
	}
	if err := a.stop(ctx, c); err != nil {
		return ContainerView{}, Answer(err)
	}
	return a.Container(ctx, id)
}

func (a *App) stop(ctx context.Context, c aggregate.DockerContainer) error {
	b := a.box(c.ID())
	b.open.Lock()
	defer b.open.Unlock()
	a.closePorts(c.ID())
	if err := a.d.Engine.Stop(ctx, c); err != nil {
		return err
	}
	a.mark(b, c, false)
	a.d.Changed(c.ID())
	return nil
}

// DeleteContainer removes a container and its files. Threads that worked in
// it stay and ask for another place. forget takes it off the list although
// its Docker does not answer; what is there stays there.
func (a *App) DeleteContainer(ctx context.Context, id string, forget bool) error {
	c, err := a.d.Store.Container(ctx, id)
	if err != nil {
		return err
	}
	b := a.box(id)
	b.open.Lock()
	defer b.open.Unlock()
	a.closePorts(id)
	if c.Made() {
		if err := a.d.Engine.Remove(ctx, c); err != nil && !forget {
			return Answer(err)
		}
	}
	if err := a.d.Store.DeleteContainer(ctx, id); err != nil {
		return err
	}
	a.mu.Lock()
	delete(a.boxes, id)
	a.mu.Unlock()
	if !forget {
		a.wg.Go(func() {
			ctx, cancel := a.cleanup()
			defer cancel()
			a.dropImage(ctx, c.Endpoint(), c.Image())
		})
	}
	return nil
}

// Download streams a container's working folder as a tar.
func (a *App) Download(ctx context.Context, id string) (name string, tar io.ReadCloser, err error) {
	c, err := a.d.Store.Container(ctx, id)
	if err != nil {
		return "", nil, err
	}
	if !c.Made() {
		return "", nil, refuse("nothing was done in this container yet")
	}
	r, err := a.d.Engine.Archive(ctx, c, c.Settings().Folder)
	if err != nil {
		return "", nil, Answer(err)
	}
	name = strings.Trim(unsafeName.ReplaceAllString(c.Name(), "-"), "-.")
	if name == "" {
		name = "container"
	}
	return name + ".tar", r, nil
}

// Usage is the disk our own things take.
type Usage struct {
	Templates  map[string]int64 `json:"templates"`
	Containers map[string]int64 `json:"containers"`
	Cache      int64            `json:"cache"`
}

// Usage asks Docker to measure, which can take a while.
func (a *App) Usage(ctx context.Context) (Usage, error) {
	endpoint, err := a.endpoint(ctx)
	if err != nil {
		return Usage{}, err
	}
	templates, err := a.d.Store.Templates(ctx)
	if err != nil {
		return Usage{}, err
	}
	hosts, err := a.d.Store.Hosts(ctx)
	if err != nil {
		return Usage{}, err
	}
	on := map[string][]string{endpoint: {}}
	for _, h := range hosts {
		on[h.Endpoint()] = nil
	}
	for _, t := range templates {
		at := endpoint
		if id := t.Spec().HostID; id != "" {
			at = aggregate.DockerHostPrefix + id
		}
		on[at] = append(on[at], t.ID())
	}
	out := Usage{Templates: map[string]int64{}, Containers: map[string]int64{}}
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		errs []error
	)
	for at, ids := range on {
		wg.Go(func() {
			u, err := a.d.Engine.Usage(ctx, at, ids)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
				return
			}
			maps.Copy(out.Templates, u.Images)
			maps.Copy(out.Containers, u.Containers)
			out.Cache += u.Cache
		})
	}
	wg.Wait()
	// One that does not answer leaves its own sizes out, not the others'.
	if len(errs) == len(on) {
		return Usage{}, Answer(errs[0])
	}
	return out, nil
}

// unusedFor is how long a container nobody ever worked in stays listed.
const unusedFor = 24 * time.Hour

// stopIdle stops the containers nothing used for as long as their settings
// say, and forgets those no thread ever worked in.
func (a *App) stopIdle(now time.Time) {
	a.mu.Lock()
	var due []string
	for id, b := range a.boxes {
		if b.up && b.holds == 0 && b.idle > 0 && now.Sub(b.used) >= b.idle {
			due = append(due, id)
		}
	}
	a.mu.Unlock()
	var wg sync.WaitGroup
	for _, id := range due {
		wg.Go(func() { a.stopUnused(id) })
	}
	wg.Wait()
	list, err := a.d.Store.Containers(a.ctx)
	if err != nil {
		return
	}
	var threads map[string][]Thread
	for _, c := range list {
		if c.Made() || now.Sub(c.CreatedAt()) < unusedFor {
			continue
		}
		if threads == nil {
			if threads, err = a.d.Threads(a.ctx); err != nil {
				return
			}
		}
		if len(threads[c.ID()]) == 0 {
			_ = a.d.Store.DeleteContainer(a.ctx, c.ID())
		}
	}
}

func (a *App) stopUnused(id string) {
	c, err := a.d.Store.Container(a.ctx, id)
	if err != nil {
		return
	}
	b := a.box(id)
	if err := a.stop(a.ctx, c); err != nil {
		slog.Warn("an unused container could not be stopped", "container", id, "err", err)
		return
	}
	rec := c.Record()
	a.mu.Lock()
	rec.UsedAt = b.used
	a.mu.Unlock()
	if c, err := aggregate.RestoreDockerContainer(rec); err == nil {
		_ = a.d.Store.PutContainer(a.ctx, c)
	}
}

// stopLeftovers stops containers a server that was killed left running: the
// commands in them have nobody to answer to. One that is in use already
// belongs to this server.
func (a *App) stopLeftovers() {
	list, err := a.d.Store.Containers(a.ctx)
	if err != nil {
		slog.Warn("containers could not be listed", "err", err)
		return
	}
	// Side by side, so a host that is off holds up nobody.
	var wg sync.WaitGroup
	for _, c := range list {
		if c.Made() {
			wg.Go(func() { a.stopLeftover(c) })
		}
	}
	wg.Wait()
}

func (a *App) stopLeftover(c aggregate.DockerContainer) {
	p, err := a.d.Engine.Presence(a.ctx, c)
	if err != nil || !p.Running {
		return
	}
	a.mu.Lock()
	b := a.boxes[c.ID()]
	mine := b != nil && b.mine
	a.mu.Unlock()
	if !mine {
		if err := a.stop(a.ctx, c); err != nil {
			slog.Warn("a container left running could not be stopped", "container", c.ID(), "err", err)
		}
	}
}
