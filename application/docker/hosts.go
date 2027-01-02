package appdocker

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// HostView is a saved Docker host.
type HostView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	MachineID string `json:"machineId"`
	Address   string `json:"address"`
	Certs     string `json:"certs"`
	// Open: nothing keeps others who reach the address from using this
	// Docker, and with it that whole computer.
	Open      bool      `json:"open"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func hostView(h aggregate.DockerHost) HostView {
	s := h.Spec()
	return HostView{ID: h.ID(), Name: s.Name, MachineID: s.MachineID, Address: s.Address, Certs: s.Certs, Open: h.Open(),
		CreatedAt: h.CreatedAt(), UpdatedAt: h.UpdatedAt()}
}

// HostInput is a whole host as the editor submits it.
type HostInput struct {
	Name      string `json:"name"`
	MachineID string `json:"machineId"`
	Address   string `json:"address"`
	Certs     string `json:"certs"`
	// UpdatedAt is the version the edit was based on; zero skips the check.
	UpdatedAt time.Time `json:"updatedAt"`
}

func (in HostInput) spec() aggregate.DockerHostSpec {
	return aggregate.DockerHostSpec{Name: in.Name, MachineID: in.MachineID, Address: in.Address, Certs: in.Certs}
}

// Hosts lists the saved hosts. None of them is contacted.
func (a *App) Hosts(ctx context.Context) ([]HostView, error) {
	list, err := a.d.Store.Hosts(ctx)
	out := make([]HostView, 0, len(list))
	for _, h := range list {
		out = append(out, hostView(h))
	}
	return out, err
}

func (a *App) CreateHost(ctx context.Context, in HostInput) (HostView, error) {
	now := time.Now()
	h, err := aggregate.NewDockerHost("", in.spec(), now, now)
	if err != nil {
		return HostView{}, refuse(err.Error())
	}
	return hostView(h), a.d.Store.PutHost(ctx, h)
}

// UpdateHost applies an edit. What was made there is looked for at the new
// address from then on.
func (a *App) UpdateHost(ctx context.Context, id string, in HostInput) (HostView, error) {
	h, err := a.d.Store.Host(ctx, id)
	if err != nil {
		return HostView{}, err
	}
	if !in.UpdatedAt.IsZero() && !in.UpdatedAt.Equal(h.UpdatedAt()) {
		return HostView{}, apperror.New(409, "this host changed since you opened it; reload and try again", errors.New("stale docker host edit"))
	}
	if err := h.Configure(in.spec(), time.Now()); err != nil {
		return HostView{}, refuse(err.Error())
	}
	return hostView(h), a.d.Store.PutHost(ctx, h)
}

// DeleteHost takes a host off the list. Its containers are forgotten with
// it, and its templates come back to this computer; what is on the host
// stays there. Without forget, a host with containers is kept.
func (a *App) DeleteHost(ctx context.Context, id string, forget bool) error {
	h, err := a.d.Store.Host(ctx, id)
	if err != nil {
		return err
	}
	containers, err := a.d.Store.Containers(ctx)
	if err != nil {
		return err
	}
	var there []string
	for _, c := range containers {
		if c.Endpoint() == h.Endpoint() {
			there = append(there, c.ID())
		}
	}
	if len(there) > 0 && !forget {
		return apperror.NewCoded(409, "docker_host_in_use", "containers of NusaShell are on "+h.Spec().Name, nil)
	}
	if err := a.d.Store.DeleteHost(ctx, id); err != nil {
		return err
	}
	for _, c := range there {
		a.closePorts(c)
		a.mu.Lock()
		delete(a.boxes, c)
		a.mu.Unlock()
	}
	return nil
}

// HostStatus is what one look at a saved host found.
type HostStatus struct {
	State    dservice.DockerState  `json:"state"`
	Message  string                `json:"message,omitempty"`
	Version  string                `json:"version,omitempty"`
	Product  string                `json:"product,omitempty"`
	Arch     string                `json:"arch,omitempty"`
	Rootless bool                  `json:"rootless"`
	Limits   dservice.DockerLimits `json:"limits"`
	CPUs     int                   `json:"cpus,omitempty"`
	Memory   int64                 `json:"memory,omitempty"`
	// NeedsLogin: it is this computer after all, and a container with
	// internet could use the NusaShell API.
	NeedsLogin bool `json:"needsLogin"`
}

// HostStatus connects to a host now.
func (a *App) HostStatus(ctx context.Context, id string) (HostStatus, error) {
	h, err := a.d.Store.Host(ctx, id)
	if err != nil {
		return HostStatus{}, err
	}
	st := a.d.Engine.Status(ctx, h.Endpoint())
	out := HostStatus{State: st.State, Message: st.Message, Version: st.Version, Product: st.Product, Arch: st.Arch,
		Rootless: st.Rootless, Limits: st.Limits, CPUs: st.CPUs, Memory: st.Memory, NeedsLogin: st.HostLoopback && !a.d.LoginRequired()}
	if st.State == dservice.DockerMissing {
		out.Message = "NusaShell uses this computer's docker command to work with another Docker, and there is none here. Install Docker on this computer too"
	}
	return out, nil
}

// target is the Docker a template is built on and its containers run on.
func (a *App) target(ctx context.Context, t aggregate.DockerTemplate) (string, error) {
	if id := t.Spec().HostID; id != "" {
		return aggregate.DockerHostPrefix + id, nil
	}
	return a.current(ctx)
}

// targets is target for a whole list: this computer's Docker is asked for
// once, and only when a template is on it.
func (a *App) targets(ctx context.Context) func(aggregate.DockerTemplate) (string, error) {
	current, asked := "", false
	return func(t aggregate.DockerTemplate) (string, error) {
		if t.Spec().HostID != "" {
			return a.target(ctx, t)
		}
		if !asked {
			id, err := a.current(ctx)
			if err != nil {
				return "", err
			}
			current, asked = id, true
		}
		return current, nil
	}
}

// places names the Dockers of a list of containers.
func (a *App) places(ctx context.Context) (func(endpoint string) string, error) {
	hosts, err := a.d.Store.Hosts(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, h := range hosts {
		names[h.Endpoint()] = h.Spec().Name
	}
	return func(endpoint string) string { return names[endpoint] }, nil
}

// hostID answers the saved host of an endpoint, "" for a Docker of this
// computer.
func hostID(endpoint string) string {
	id, _ := strings.CutPrefix(endpoint, aggregate.DockerHostPrefix)
	if id == endpoint {
		return ""
	}
	return id
}

// onHost reports an endpoint on a saved host.
func onHost(endpoint string) bool { return hostID(endpoint) != "" }
