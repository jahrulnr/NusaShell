// Package docker reaches a Docker over its Engine API: containers, commands
// inside them, and their files. Building, pulling, and signing in go through
// the docker command.
package docker

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Engine reaches the Dockers of this computer and the saved hosts.
type Engine struct {
	hosts   Hosts
	mu      sync.Mutex
	clients map[string]*client // by endpoint id as asked for
	homes   map[string]*home   // what was learned inside a container, by id
}

var _ dservice.DockerEngine = (*Engine)(nil)

// New answers an engine; nothing is contacted until it is asked something.
func New() *Engine {
	return &Engine{clients: map[string]*client{}, homes: map[string]*home{}}
}

// dialTimeout bounds opening one connection, and a call that only asks.
const dialTimeout = 10 * time.Second

// maxAPI is the newest API version this package was written against; an
// older Docker is spoken to in its own.
const maxAPI = "1.47"

// client is one Docker's API.
type client struct {
	endpoint dservice.DockerEndpoint
	hosts    Hosts
	http     *http.Client

	// asking is held while the version is agreed on, so a Docker that does
	// not answer is waited for once and not by every call in turn.
	asking chan struct{} // cap 1

	mu     sync.Mutex
	api    string // agreed version, "" until asked, and again once it stops answering
	down   error  // why it did not answer last time
	downAt time.Time
}

// downFor is how long a remote Docker that did not answer is left alone.
const downFor = 5 * time.Second

// client answers the API of an endpoint. "" follows the docker command, so
// it is looked up again on every call.
func (e *Engine) client(ctx context.Context, id string) (*client, error) {
	if id != "" && !isHost(id) {
		e.mu.Lock()
		c := e.clients[id]
		e.mu.Unlock()
		if c != nil {
			return c, nil
		}
	}
	endpoint, err := e.resolve(ctx, id)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if c := e.clients[endpoint.ID]; c != nil && c.endpoint == endpoint {
		return c, nil
	}
	c := &client{endpoint: endpoint, hosts: e.hosts, asking: make(chan struct{}, 1)}
	c.http = &http.Client{Transport: &http.Transport{
		DialContext:         func(ctx context.Context, _, _ string) (net.Conn, error) { return c.dial(ctx) },
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  true,
	}}
	e.clients[endpoint.ID] = c
	return c, nil
}

// halfCloser is a connection whose sending side can end alone.
type halfCloser interface {
	net.Conn
	CloseWrite() error
}

// dial opens one connection to the API: the socket itself where there is
// one, NusaShell's own connection to an SSH machine, else `docker system
// dial-stdio`, which knows named pipes, SSH, and TLS.
func (c *client) dial(ctx context.Context) (halfCloser, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	if path, ok := strings.CutPrefix(c.endpoint.Host, "unix://"); ok {
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
		if err != nil {
			return nil, unavailable(err)
		}
		return conn.(*net.UnixConn), nil
	}
	if c.endpoint.MachineID != "" {
		conn, err := c.hosts.Dial(ctx, c.endpoint.MachineID, c.endpoint.Socket)
		if errors.Is(err, os.ErrPermission) {
			return nil, &dservice.DockerCallError{Code: dservice.DockerCodeUnavailable, Err: err} // it says who and where
		}
		if err != nil {
			return nil, unavailable(err)
		}
		return conn.(halfCloser), nil
	}
	// The command outlives this call: the connection ends it.
	cmd, err := command(context.Background(), c.endpoint, "system", "dial-stdio")
	if err != nil {
		return nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	var errs tail
	cmd.Stdout, cmd.Stderr = w, &errs
	if err := cmd.Start(); err != nil {
		_, _ = stdout.Close(), w.Close()
		return nil, err
	}
	_ = w.Close()
	p := &pipeConn{cmd: cmd, in: stdin, out: stdout, errs: &errs, gone: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(p.gone)
	}()
	return p, nil
}

// pipeConn is a connection carried by a child process.
type pipeConn struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  *os.File
	errs *tail
	gone chan struct{}
	once sync.Once
}

func (p *pipeConn) Read(b []byte) (int, error) {
	n, err := p.out.Read(b)
	if n == 0 && errors.Is(err, io.EOF) {
		// Why it never connected is on its stderr.
		<-p.gone
		if msg := p.errs.String(); msg != "" {
			return 0, unavailable(errors.New(msg))
		}
	}
	return n, err
}
func (p *pipeConn) Write(b []byte) (int, error) { return p.in.Write(b) }
func (p *pipeConn) CloseWrite() error           { return p.in.Close() }
func (p *pipeConn) Close() error {
	p.once.Do(func() {
		_ = p.in.Close()
		select {
		case <-p.gone:
		default:
			_ = p.cmd.Process.Kill()
		}
		_ = p.out.Close()
	})
	return nil
}

type pipeAddr struct{}

func (pipeAddr) Network() string                  { return "pipe" }
func (pipeAddr) String() string                   { return "docker" }
func (*pipeConn) LocalAddr() net.Addr             { return pipeAddr{} }
func (*pipeConn) RemoteAddr() net.Addr            { return pipeAddr{} }
func (*pipeConn) SetDeadline(time.Time) error     { return nil }
func (*pipeConn) SetReadDeadline(time.Time) error { return nil }
func (*pipeConn) SetWriteDeadline(time.Time) error {
	return nil
}

// tail keeps the end of what a program printed.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

const tailMax = 16 << 10

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - tailMax; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}

// apiError is an answer with a status of its own.
type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string { return e.message }

func statusOf(err error) int {
	if e, ok := errors.AsType[*apiError](err); ok {
		return e.status
	}
	return 0
}

// known answers the agreed version, or why there is none to ask for now.
func (c *client) known() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.api == "" && c.down != nil && !strings.HasPrefix(c.endpoint.Host, "unix://") && time.Since(c.downAt) < downFor {
		return "", c.down
	}
	return c.api, nil
}

// again has the next call ask a Docker that did not answer a moment ago.
func (c *client) again() {
	c.mu.Lock()
	c.down = nil
	c.mu.Unlock()
}

// lost notes a Docker that stopped answering, so the next call asks anew.
func (c *client) lost(err error) {
	if dservice.DockerCode(err) != dservice.DockerCodeUnavailable && !errors.Is(err, context.DeadlineExceeded) {
		return
	}
	c.mu.Lock()
	c.api = ""
	c.mu.Unlock()
	c.http.CloseIdleConnections()
}

// version agrees on the API version once.
func (c *client) version(ctx context.Context) (string, error) {
	if api, err := c.known(); api != "" || err != nil {
		return api, err
	}
	select {
	case c.asking <- struct{}{}:
		defer func() { <-c.asking }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if api, err := c.known(); api != "" || err != nil {
		return api, err
	}
	// Whoever asked first may give up; the answer is for the others too.
	ping, cancel := context.WithTimeout(context.WithoutCancel(ctx), dialTimeout)
	defer cancel()
	res, err := c.send(ping, http.MethodGet, "/_ping", nil, nil)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = unavailable(fmt.Errorf("nothing came back within %d seconds", int(dialTimeout.Seconds())))
		}
		c.mu.Lock()
		c.down, c.downAt = err, time.Now()
		c.mu.Unlock()
		c.http.CloseIdleConnections()
		return "", err
	}
	_ = res.Body.Close()
	api := cmp.Or(res.Header.Get("Api-Version"), "1.41")
	if older(maxAPI, api) {
		api = maxAPI
	}
	c.mu.Lock()
	c.api, c.down = api, nil
	c.mu.Unlock()
	return api, nil
}

// older compares two "1.x" versions.
func older(a, b string) bool {
	num := func(s string) int {
		_, minor, _ := strings.Cut(s, ".")
		n, _ := strconv.Atoi(minor)
		return n
	}
	return num(a) < num(b)
}

func (c *client) send(ctx context.Context, method, path string, body io.Reader, header http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, body)
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if u, ok := errors.AsType[*url.Error](err); ok {
			err = u.Err
		}
		if dservice.DockerCode(err) == "" {
			err = unavailable(err)
		}
		return nil, err
	}
	if res.StatusCode >= 400 {
		defer res.Body.Close()
		return nil, readError(res)
	}
	return res, nil
}

func readError(res *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	var m struct{ Message string }
	if json.Unmarshal(data, &m) != nil || m.Message == "" {
		m.Message = cmp.Or(strings.TrimSpace(string(data)), res.Status)
	}
	return &apiError{res.StatusCode, m.Message}
}

// open sends a call and answers its body.
func (c *client) open(ctx context.Context, method, path string, q url.Values, body io.Reader, header http.Header) (*http.Response, error) {
	api, err := c.version(ctx)
	if err != nil {
		return nil, err
	}
	full := "/v" + api + path
	if len(q) > 0 {
		full += "?" + q.Encode()
	}
	res, err := c.send(ctx, method, full, body, header)
	if err != nil {
		c.lost(err)
	}
	return res, err
}

// call sends in as JSON and reads the answer into out; either may be nil.
func (c *client) call(ctx context.Context, method, path string, q url.Values, in, out any) error {
	var body io.Reader
	header := http.Header{}
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
		header.Set("Content-Type", "application/json")
	}
	res, err := c.open(ctx, method, path, q, body, header)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, res.Body)
		return nil
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// hijack sends a call and keeps its connection as a two-way stream.
func (c *client) hijack(ctx context.Context, path string, in any) (halfCloser, *bufio.Reader, error) {
	api, err := c.version(ctx)
	if err != nil {
		return nil, nil, err
	}
	data, err := json.Marshal(in)
	if err != nil {
		return nil, nil, err
	}
	conn, err := c.dial(ctx)
	if err != nil {
		c.lost(err)
		return nil, nil, err
	}
	// A stuck Docker is let go with the call that waits for it.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	fail := func(err error) (halfCloser, *bufio.Reader, error) {
		stop()
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, err
	}
	if _, err := fmt.Fprintf(conn, "POST /v%s%s HTTP/1.1\r\nHost: docker\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n%s",
		api, path, len(data), data); err != nil {
		return fail(unavailable(err))
	}
	r := bufio.NewReader(conn)
	res, err := http.ReadResponse(r, nil)
	if err != nil {
		return fail(unavailable(err))
	}
	if res.StatusCode >= 400 {
		return fail(readError(res))
	}
	if !stop() {
		return fail(ctx.Err())
	}
	return conn, r, nil
}

func unavailable(err error) error {
	msg := "Docker does not answer: " + err.Error()
	if errors.Is(err, os.ErrPermission) {
		msg = "this user may not use Docker: " + err.Error()
	}
	return &dservice.DockerCallError{Code: dservice.DockerCodeUnavailable, Err: wrapped{msg, err}}
}

// wrapped says it in our words and keeps the cause.
type wrapped struct {
	msg string
	err error
}

func (w wrapped) Error() string { return w.msg }
func (w wrapped) Unwrap() error { return w.err }
