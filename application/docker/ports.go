package appdocker

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
	"sync"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// port is one port of a container opened on this computer's loopback.
type port struct {
	number  int
	local   int
	ln      net.Listener
	release func()
}

// PortView is a port something in a container listens on.
type PortView struct {
	Port int `json:"port"`
	// Local is the port on 127.0.0.1 that leads to it, 0 while closed.
	Local int `json:"local,omitempty"`
}

func (a *App) openPorts(id string) []PortView {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []PortView{}
	if b := a.boxes[id]; b != nil {
		for _, p := range b.ports {
			out = append(out, PortView{p.number, p.local})
		}
	}
	return out
}

// Ports lists what listens in a running container, and what is open.
func (a *App) Ports(ctx context.Context, id string) ([]PortView, error) {
	c, err := a.d.Store.Container(ctx, id)
	if err != nil {
		return nil, err
	}
	out := a.openPorts(id)
	p, err := a.d.Engine.Presence(ctx, c)
	if err != nil {
		return nil, Answer(err)
	}
	if !p.Running {
		return out, nil
	}
	listening, err := a.d.Engine.Listening(ctx, c)
	if err != nil {
		return nil, Answer(err)
	}
	for _, n := range listening {
		if !slices.ContainsFunc(out, func(v PortView) bool { return v.Port == n }) {
			out = append(out, PortView{Port: n})
		}
	}
	slices.SortFunc(out, func(x, y PortView) int { return x.Port - y.Port })
	return out, nil
}

// OpenPort makes a container's port reachable on this computer, and only
// here: on the same number when it is free, else on another.
func (a *App) OpenPort(ctx context.Context, id string, number int) (PortView, error) {
	if number < 1 || number > 65535 {
		return PortView{}, refuse("a port is a number from 1 to 65535")
	}
	if _, err := a.Open(ctx, id); err != nil {
		return PortView{}, Answer(err)
	}
	b := a.box(id)
	b.open.Lock()
	defer b.open.Unlock()
	for _, v := range a.openPorts(id) {
		if v.Port == number {
			return v, nil
		}
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(number)))
	if err != nil {
		if ln, err = lc.Listen(ctx, "tcp", "127.0.0.1:0"); err != nil {
			return PortView{}, err
		}
	}
	p := &port{number: number, local: ln.Addr().(*net.TCPAddr).Port, ln: ln, release: a.Hold(id)}
	a.mu.Lock()
	b.ports = append(b.ports, p)
	a.mu.Unlock()
	go a.serve(id, p)
	a.d.Changed(id)
	return PortView{p.number, p.local}, nil
}

func (a *App) serve(id string, p *port) {
	for {
		conn, err := p.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		go a.carry(id, p, conn)
	}
}

// carry joins one connection to the port inside.
func (a *App) carry(id string, p *port, conn net.Conn) {
	defer conn.Close()
	c, err := a.d.Store.Container(a.ctx, id)
	if err != nil {
		return
	}
	inside, err := a.d.Engine.Dial(a.ctx, c, p.number)
	if err != nil {
		return
	}
	defer inside.Close()
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _ = io.Copy(inside, conn)
		if h, ok := inside.(interface{ CloseWrite() error }); ok {
			_ = h.CloseWrite()
		}
	})
	_, _ = io.Copy(conn, inside)
	_ = conn.Close()
	wg.Wait()
}

// ClosePort takes a port back.
func (a *App) ClosePort(id string, number int) error {
	a.mu.Lock()
	b := a.boxes[id]
	var p *port
	if b != nil {
		if i := slices.IndexFunc(b.ports, func(p *port) bool { return p.number == number }); i >= 0 {
			p = b.ports[i]
			b.ports = slices.Delete(b.ports, i, i+1)
		}
	}
	a.mu.Unlock()
	if p == nil {
		return apperror.New(404, "this port is not open", nil)
	}
	_ = p.ln.Close()
	p.release()
	a.d.Changed(id)
	return nil
}

// closePorts takes back every port of a container, or of all when id is "".
func (a *App) closePorts(id string) {
	a.mu.Lock()
	var closed []*port
	for key, b := range a.boxes {
		if id == "" || key == id {
			closed = append(closed, b.ports...)
			b.ports = nil
		}
	}
	a.mu.Unlock()
	for _, p := range closed {
		_ = p.ln.Close()
		p.release()
	}
}
