// Package appdocker manages the containers threads work in: the templates
// they are made from, their life, and the Docker that runs them (ADR-0027).
package appdocker

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Thread is a thread bound to a container.
type Thread struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// Deps are what the use case needs.
type Deps struct {
	Store   drepo.DockerStore
	Engine  dservice.DockerEngine
	Setup   dservice.DockerSetup
	Secrets drepo.SecretStore
	// Threads answers the threads bound to each container.
	Threads func(ctx context.Context) (map[string][]Thread, error)
	// LoginRequired says whether the API asks for a login; without one it
	// admits every local process.
	LoginRequired func() bool
	// Changed announces a container whose state moved without a write.
	Changed func(containerID string)
	// Notify sends a job's progress.
	Notify func(Job)
}

// App is the Docker machines use case.
type App struct {
	d      Deps
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu    sync.Mutex
	boxes map[string]*box
	jobs  map[string]*job // by template id, and setupJob
}

// New builds the use case. Nothing talks to Docker before it is asked to.
func New(d Deps) *App {
	if d.Changed == nil {
		d.Changed = func(string) {}
	}
	if d.Notify == nil {
		d.Notify = func(Job) {}
	}
	a := &App{d: d, boxes: map[string]*box{}, jobs: map[string]*job{}}
	a.ctx, a.cancel = context.WithCancel(context.Background())
	return a
}

// UseEvents sets who hears of a container's moves and a job's progress; the
// server attaches them once its sockets exist.
func (a *App) UseEvents(changed func(containerID string), notify func(Job)) {
	a.d.Changed, a.d.Notify = changed, notify
}

// Boot stops what a server that did not end properly left running, goes on
// with an installation a restart interrupted, and starts watching for
// containers nobody uses.
func (a *App) Boot() {
	a.wg.Go(a.stopLeftovers)
	a.wg.Go(func() {
		a.resumeInstall()
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-a.ctx.Done():
				return
			case now := <-tick.C:
				a.stopIdle(now)
			}
		}
	})
}

// shutdownWait bounds stopping the containers when the server ends.
const shutdownWait = 8 * time.Second

// Shutdown ends the jobs and stops the containers this server started.
func (a *App) Shutdown() {
	a.cancel()
	a.closePorts("")
	ctx, cancel := context.WithTimeout(context.Background(), shutdownWait)
	defer cancel()
	var wg sync.WaitGroup
	for _, id := range a.running() {
		wg.Go(func() {
			c, err := a.d.Store.Container(ctx, id)
			if err == nil {
				err = a.d.Engine.Stop(ctx, c)
			}
			if err != nil {
				slog.Warn("a container could not be stopped", "container", id, "err", err)
			}
		})
	}
	wg.Wait()
	a.wg.Wait()
}

// cleanup is the context of removing something in the background. It goes on
// for a moment when the server ends, or the image would stay behind.
func (a *App) cleanup() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), time.Minute)
	stop := context.AfterFunc(a.ctx, func() { time.AfterFunc(shutdownWait, cancel) })
	return ctx, func() { stop(); cancel() }
}

// endpoint is the Docker the owner chose, "" for the docker command's own.
func (a *App) endpoint(ctx context.Context) (string, error) {
	return a.d.Store.State(ctx, drepo.DockerEndpointState)
}

// Status is the Docker card of the settings page.
type Status struct {
	State    dservice.DockerState      `json:"state"`
	Message  string                    `json:"message,omitempty"`
	Endpoint dservice.DockerEndpoint   `json:"endpoint"`
	Chosen   string                    `json:"chosen"` // "" follows the docker command
	Choices  []dservice.DockerEndpoint `json:"choices"`
	Version  string                    `json:"version,omitempty"`
	Product  string                    `json:"product,omitempty"`
	Arch     string                    `json:"arch,omitempty"`
	Rootless bool                      `json:"rootless"`
	Remote   bool                      `json:"remote"`
	// Group: access comes from the docker group, which is root on this
	// computer.
	Group  bool                  `json:"group"`
	Limits dservice.DockerLimits `json:"limits"`
	CPUs   int                   `json:"cpus,omitempty"`
	Memory int64                 `json:"memory,omitempty"`
	// NeedsLogin: a container with internet could use the NusaShell API
	// here, so it does not start until that asks for a login.
	NeedsLogin bool `json:"needsLogin"`
	// Setup is what one click would do, or what the owner has to.
	Setup *dservice.DockerSetupOffer `json:"setup,omitempty"`
	// Guide is the written way to install Docker on this computer.
	Guide dservice.DockerGuide `json:"guide"`
	Job   *Job                 `json:"job,omitempty"`
}

// Status looks at Docker now.
func (a *App) Status(ctx context.Context) (Status, error) {
	chosen, err := a.endpoint(ctx)
	if err != nil {
		return Status{}, err
	}
	st := a.d.Engine.Status(ctx, chosen)
	out := Status{State: st.State, Message: st.Message, Endpoint: st.Endpoint, Chosen: chosen, Choices: a.d.Engine.Endpoints(ctx),
		Version: st.Version, Product: st.Product, Arch: st.Arch, Rootless: st.Rootless, Remote: st.Remote, Group: st.Group,
		Limits: st.Limits, CPUs: st.CPUs, Memory: st.Memory, Guide: a.d.Setup.Guide(ctx), Job: a.job(setupJob)}
	if out.Choices == nil {
		out.Choices = []dservice.DockerEndpoint{}
	}
	out.NeedsLogin = st.HostLoopback && !a.d.LoginRequired()
	if st.State != dservice.DockerReady {
		offer := a.d.Setup.Offer(ctx, st)
		out.Setup = &offer
	}
	return out, nil
}

// Choose picks the Docker new images and containers go to. Containers keep
// the one they were made in.
func (a *App) Choose(ctx context.Context, endpoint string) (Status, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint != "" && !strings.HasPrefix(endpoint, "context/") && !strings.Contains(endpoint, "://") {
		return Status{}, refuse("write Docker's address like unix:///run/user/1000/docker.sock")
	}
	if err := a.d.Store.SetState(ctx, drepo.DockerEndpointState, endpoint); err != nil {
		return Status{}, err
	}
	return a.Status(ctx)
}

func refuse(message string) error { return apperror.New(400, message, errors.New(message)) }

// Answer gives an engine error a status and the code the screen acts on.
func Answer(err error) error {
	code := dservice.DockerCode(err)
	switch {
	case err == nil || errors.Is(err, context.Canceled):
		return err
	case code == dservice.DockerCodeUnavailable:
		return apperror.NewCoded(503, code, err.Error(), err)
	case code != "":
		return apperror.NewCoded(422, code, err.Error(), err)
	}
	if _, ok := errors.AsType[apperror.IAppError](err); ok {
		return err
	}
	return apperror.NewCoded(502, "docker_failed", err.Error(), err)
}

// Registries lists where Docker is signed in.
func (a *App) Registries(ctx context.Context) ([]dservice.DockerRegistry, error) {
	endpoint, err := a.endpoint(ctx)
	if err != nil {
		return nil, err
	}
	list, err := a.d.Engine.Registries(ctx, endpoint)
	if list == nil {
		list = []dservice.DockerRegistry{}
	}
	return list, Answer(err)
}

// SignInInput is a registry account. The password goes to Docker and is
// kept nowhere here.
type SignInInput struct {
	Host     string `json:"host"`
	Username string `json:"username"`
	Password string `json:"password"`
}

func (a *App) SignIn(ctx context.Context, in SignInInput) ([]dservice.DockerRegistry, error) {
	if strings.TrimSpace(in.Host) == "" || strings.TrimSpace(in.Username) == "" || in.Password == "" {
		return nil, refuse("fill in the registry, the user name, and the password or token")
	}
	endpoint, err := a.endpoint(ctx)
	if err != nil {
		return nil, err
	}
	if err := a.d.Engine.SignIn(ctx, endpoint, in.Host, strings.TrimSpace(in.Username), in.Password); err != nil {
		return nil, Answer(err)
	}
	return a.Registries(ctx)
}

func (a *App) SignOut(ctx context.Context, host string) error {
	endpoint, err := a.endpoint(ctx)
	if err != nil {
		return err
	}
	return Answer(a.d.Engine.SignOut(ctx, endpoint, host))
}
