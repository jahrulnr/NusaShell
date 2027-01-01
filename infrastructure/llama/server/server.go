// Package server runs the one llama-server process that serves every local
// model. The process loads a model when it is first asked for it, lets go of
// one that is idle, and runs each in a child of its own, so a model that
// crashes does not take the others with it. This package starts the process,
// brings it back when it ends by itself, and makes sure none is left behind.
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/llama/proc"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

const (
	// mark tells this app's server from one the owner started.
	mark = "NUSASHELL_LLAMA_SERVER=1"
	// startWait is how long a start may take. A virus scanner can hold a new
	// program for a good while.
	startWait = 2 * time.Minute
	// steady is how long a run must last for the next failure to count as
	// the first.
	steady = time.Minute
	// maxStarts is how many starts in a row may fail.
	maxStarts = 5
	stopGrace = 5 * time.Second
)

// Server implements the port.
type Server struct {
	dir    string // <data>/llama
	client *http.Client
	pause  func(failures int) time.Duration

	mu    sync.Mutex
	state dservice.LlamaServerState
	spec  dservice.LlamaServerSpec
	watch func(dservice.LlamaServerState)
	run   *run
	swept bool
}

// run is one life of the supervisor, from Start to Stop.
type run struct {
	stop chan struct{}
	done chan struct{}
}

var _ dservice.LlamaServer = (*Server)(nil)

// New builds the supervisor under the data directory.
func New(dataDir string) *Server {
	return &Server{
		dir:    filepath.Join(dataDir, "llama"),
		client: &http.Client{Transport: &http.Transport{Proxy: nil, MaxIdleConns: 4, IdleConnTimeout: 30 * time.Second}},
		pause:  func(failures int) time.Duration { return time.Second << min(failures-1, 4) },
		state:  dservice.LlamaServerState{State: dservice.LlamaServerOff},
	}
}

func (s *Server) Watch(fn func(dservice.LlamaServerState)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.watch = fn
}

// State answers where the process stands.
func (s *Server) State() dservice.LlamaServerState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

func (s *Server) set(r *run, st dservice.LlamaServerState) {
	s.mu.Lock()
	if s.run != r || s.state == st {
		s.mu.Unlock()
		return
	}
	s.state = st
	watch := s.watch
	s.mu.Unlock()
	if watch != nil {
		watch(st)
	}
}

// Start implements the port: it returns once the server answers or has
// failed for the first time. A later failure shows in State.
func (s *Server) Start(spec dservice.LlamaServerSpec) error {
	s.Stop()
	s.sweep()
	args, err := flags(spec)
	if err != nil {
		return err
	}
	r := &run{stop: make(chan struct{}), done: make(chan struct{})}
	s.mu.Lock()
	s.run, s.spec = r, spec
	s.mu.Unlock()
	first := make(chan error, 1)
	go s.supervise(r, spec, args, first)
	return <-first
}

// Stop ends the server and everything it runs.
func (s *Server) Stop() {
	s.mu.Lock()
	r := s.run
	s.mu.Unlock()
	if r == nil {
		return
	}
	close(r.stop)
	<-r.done
	s.set(r, dservice.LlamaServerState{State: dservice.LlamaServerOff})
	s.mu.Lock()
	if s.run == r {
		s.run = nil
	}
	s.mu.Unlock()
}

func (s *Server) supervise(r *run, spec dservice.LlamaServerSpec, args []string, first chan<- error) {
	defer close(r.done)
	answer := func(err error) {
		if first != nil {
			first <- err
			first = nil
		}
	}
	failures := 0
	for {
		s.set(r, dservice.LlamaServerState{State: dservice.LlamaServerStarting})
		began := time.Now()
		reason := s.once(r, spec, args, func() { answer(nil) })
		if reason == "" {
			answer(errors.New("the server was stopped"))
			return
		}
		answer(errors.New(reason))
		if time.Since(began) > steady {
			failures = 0
		}
		failures++
		if failures >= maxStarts {
			s.set(r, dservice.LlamaServerState{State: dservice.LlamaServerFailed, Reason: reason})
			<-r.stop
			return
		}
		s.set(r, dservice.LlamaServerState{State: dservice.LlamaServerStarting, Reason: reason})
		select {
		case <-r.stop:
			return
		case <-time.After(s.pause(failures)):
		}
	}
}

// once runs the process until it ends or is stopped. It answers why it
// ended, "" when it was stopped on purpose.
func (s *Server) once(r *run, spec dservice.LlamaServerSpec, args []string, ready func()) string {
	port, err := freePort(spec.Port)
	if err != nil {
		return "no free port on this computer: " + err.Error()
	}
	logs, err := openLog(s.logFile())
	if err != nil {
		return "its log could not be written: " + err.Error()
	}
	defer logs.Close()
	cmd := exec.Command(spec.Program, append([]string{"--host", "127.0.0.1", "--port", strconv.Itoa(port)}, args...)...)
	cmd.Dir = filepath.Dir(spec.Preset)
	cmd.Env = append(environ(system.LoginEnviron(os.Environ())),
		mark, "LLAMA_API_KEY="+spec.APIKey,
		// An empty cache keeps models the owner downloaded with other tools
		// out of this server's list.
		"LLAMA_CACHE="+s.emptyCache(), "HF_HUB_CACHE="+s.emptyCache())
	cmd.Stdout, cmd.Stderr = logs, logs
	fmt.Fprintf(logs, "%s%s\n", startLine, time.Now().Format(time.RFC3339))
	tree, err := proc.Start(cmd)
	if err != nil {
		return system.StartFailure(spec.Program, err, "")
	}
	s.remember(tree.Pid())
	defer s.forget()
	defer tree.Kill()

	deadline := time.After(startWait)
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	up := false
	for !up {
		select {
		case <-r.stop:
			tree.Stop(stopGrace)
			return ""
		case <-tree.Done():
			return s.ended(spec.Program, tree.Err())
		case <-deadline:
			return fmt.Sprintf("it did not answer within %s", startWait)
		case <-poll.C:
			up = s.healthy(port)
		}
	}
	s.set(r, dservice.LlamaServerState{State: dservice.LlamaServerRunning, Port: port})
	ready()
	select {
	case <-r.stop:
		tree.Stop(stopGrace)
		return ""
	case <-tree.Done():
		return s.ended(spec.Program, tree.Err())
	}
}

func (s *Server) ended(program string, err error) string {
	log := s.Log(16 << 10)
	if m := lastError(log, ""); m != "" {
		return m
	}
	if err == nil {
		return "it ended by itself"
	}
	return system.StartFailure(program, err, log)
}

func (s *Server) healthy(port int) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/health", port), nil)
	if err != nil {
		return false
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// freePort takes the wanted port when nothing listens on it, else any.
func freePort(want int) (int, error) {
	for _, port := range []int{want, 0} {
		if port == 0 && want == 0 {
			want = -1
		}
		l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err != nil {
			continue
		}
		got := l.Addr().(*net.TCPAddr).Port
		return got, l.Close()
	}
	return 0, errors.New("none could be opened")
}

// environ drops the owner's own llama.cpp settings: they are meant for the
// server the owner runs, and would change this one behind its back.
func environ(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		key, _, _ := strings.Cut(strings.ToUpper(kv), "=")
		return strings.HasPrefix(key, "LLAMA_ARG_") || key == "LLAMA_API_KEY" || key == "LLAMA_CACHE" ||
			key == "HF_HUB_CACHE" || key == "HF_TOKEN" || key == "NUSASHELL_LLAMA_SERVER"
	})
}

func (s *Server) emptyCache() string {
	dir := filepath.Join(s.dir, "cache")
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

// flags builds the arguments the program understands. An owner's own or
// source-built llama-server can be older or newer than the releases, so what
// it takes is read from its help.
func flags(spec dservice.LlamaServerSpec) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), startWait)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.Command(spec.Program, "--help")
	cmd.Env = system.LoginEnviron(os.Environ())
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := proc.Run(ctx, cmd); err != nil {
		return nil, errors.New(system.StartFailure(spec.Program, err, out.String()))
	}
	help := out.String()
	has := func(flag string) bool { return strings.Contains(help, flag) }
	if !has("--models-preset") {
		return nil, errors.New("this llama-server is too old to serve several models; update it, or install the version NusaShell offers")
	}
	args := []string{"--models-preset", filepath.Base(spec.Preset), "--models-max", strconv.Itoa(spec.MaxLoaded)}
	if has("--offline") {
		args = append(args, "--offline")
	}
	switch {
	case has("--no-ui"):
		args = append(args, "--no-ui")
	case has("--no-webui"):
		args = append(args, "--no-webui")
	}
	if spec.IdleSeconds > 0 && has("--sleep-idle-seconds") {
		args = append(args, "--sleep-idle-seconds", strconv.Itoa(spec.IdleSeconds))
	}
	return args, nil
}

// --- Talking to the running server -------------------------------------------

// ErrNotRunning answers a question to a server that is not there.
var ErrNotRunning = errors.New("llama.cpp is not running")

func (s *Server) call(ctx context.Context, method, path string, body, out any) error {
	s.mu.Lock()
	st, key := s.state, s.spec.APIKey
	s.mu.Unlock()
	if st.State != dservice.LlamaServerRunning {
		return ErrNotRunning
	}
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(raw)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, fmt.Sprintf("http://127.0.0.1:%d%s", st.Port, path), r)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var wire struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &wire)
		return fmt.Errorf("llama.cpp answered %d: %s", resp.StatusCode, wire.Error.Message)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// Loads reads each model's state.
func (s *Server) Loads(ctx context.Context) (map[string]dservice.LlamaLoad, error) {
	return s.list(ctx, "/models")
}

func (s *Server) list(ctx context.Context, path string) (map[string]dservice.LlamaLoad, error) {
	var wire struct {
		Data []struct {
			ID     string `json:"id"`
			Status struct {
				Value  string `json:"value"`
				Failed bool   `json:"failed"`
			} `json:"status"`
		} `json:"data"`
	}
	if err := s.call(ctx, http.MethodGet, path, nil, &wire); err != nil {
		return nil, err
	}
	out := make(map[string]dservice.LlamaLoad, len(wire.Data))
	for _, m := range wire.Data {
		st := m.Status.Value
		if m.Status.Failed {
			st = "failed"
		}
		out[m.ID] = dservice.LlamaLoad{State: st}
	}
	return out, nil
}

// Reload makes the server read its list again.
func (s *Server) Reload(ctx context.Context) error {
	_, err := s.list(ctx, "/models?reload=1")
	return err
}

// Load implements the port.
func (s *Server) Load(ctx context.Context, id string) error {
	if err := s.call(ctx, http.MethodPost, "/models/load", map[string]string{"model": id}, nil); err != nil &&
		!strings.Contains(err.Error(), "already") {
		return err
	}
	// The server answers before the child has started, so the first look
	// waits a moment for the old state to go.
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
		loads, err := s.Loads(ctx)
		if err != nil {
			return err
		}
		l, ok := loads[id]
		if !ok {
			return fmt.Errorf("llama.cpp does not list %s", id)
		}
		switch l.State {
		case "loaded", "sleeping":
			return nil
		case "failed":
			if m := lastError(s.Log(256<<10), id); m != "" {
				return errors.New(m)
			}
			return errors.New("the engine stopped while it loaded the model")
		}
	}
}

// Unload frees a model and waits until its process has ended, so its files
// can be deleted.
func (s *Server) Unload(ctx context.Context, id string) error {
	loads, err := s.Loads(ctx)
	if errors.Is(err, ErrNotRunning) {
		return nil
	}
	if err != nil {
		return err
	}
	if l, ok := loads[id]; !ok || l.State == "unloaded" || l.State == "failed" {
		return nil
	}
	if err := s.call(ctx, http.MethodPost, "/models/unload", map[string]string{"model": id}, nil); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for {
		loads, err := s.Loads(ctx)
		if err != nil {
			return err
		}
		if l, ok := loads[id]; !ok || l.State == "unloaded" || l.State == "failed" {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// --- What it printed ---------------------------------------------------------

func (s *Server) logFile() string { return filepath.Join(s.dir, "server.log") }

// Log is the end of the server's output.
func (s *Server) Log(maxBytes int) string {
	f, err := os.Open(s.logFile())
	if err != nil {
		return ""
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > int64(maxBytes) {
		_, _ = f.Seek(-int64(maxBytes), io.SeekEnd)
	}
	raw, _ := io.ReadAll(io.LimitReader(f, int64(maxBytes)))
	return string(raw)
}

var (
	spawned = regexp.MustCompile(`spawning server instance with name=(\S+) on port (\d+)`)
	// An error line of the engine: "[port] 0.00.030.884 E who: what".
	errorLine = regexp.MustCompile(`^(?:\[(\d+)\] )?[\d.]+ E (.*)$`)
)

// startLine opens each start's part of the log.
const startLine = "--- NusaShell started llama-server "

// lastError finds the line that says why a model, or with id "" the server
// itself, failed: the first error of its last start. What follows it only
// repeats that something went wrong.
func lastError(log, id string) string {
	port, from := "", 0
	lines := strings.Split(log, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, startLine) {
			port, from = "", i
		} else if m := spawned.FindStringSubmatch(line); m != nil && m[1] == id {
			port, from = m[2], i
		}
	}
	if id != "" && port == "" {
		return ""
	}
	for _, line := range lines[from:] {
		m := errorLine.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil || m[1] != port {
			continue
		}
		what := strings.TrimSpace(m[2])
		if _, after, ok := strings.Cut(what, "error loading model: "); ok {
			what = after
		} else if _, after, ok := strings.Cut(what, ": "); ok {
			what = after
		}
		return strings.TrimRight(system.OneLine(what), ".")
	}
	return ""
}

// logWriter keeps the log below a bound by starting a new file and keeping
// one old one.
type logWriter struct {
	path string
	mu   sync.Mutex
	f    *os.File
	size int64
}

const maxLog = 4 << 20

func openLog(path string) (*logWriter, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	w := &logWriter{path: path}
	return w, w.open()
}

func (w *logWriter) open() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	w.f, w.size = f, 0
	if st, err := f.Stat(); err == nil {
		w.size = st.Size()
	}
	return nil
}

func (w *logWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return len(p), nil
	}
	if w.size > maxLog {
		w.f.Close()
		_ = os.Rename(w.path, w.path+".1")
		if err := w.open(); err != nil {
			w.f = nil
			return len(p), nil
		}
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *logWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

// --- No server left behind -----------------------------------------------------

type leftover struct {
	PID   int    `json:"pid"`
	Start string `json:"start"`
	// Owner is the app that started it. While that one lives, the server is
	// in use and no leftover.
	Owner      int    `json:"owner"`
	OwnerStart string `json:"ownerStart"`
}

func (s *Server) pidFile() string { return filepath.Join(s.dir, "server.json") }

func (s *Server) remember(pid int) {
	self := os.Getpid()
	raw, err := json.Marshal(leftover{PID: pid, Start: system.ProcessStart(pid), Owner: self, OwnerStart: system.ProcessStart(self)})
	if err == nil {
		_ = os.WriteFile(s.pidFile(), raw, 0o600)
	}
}

func (s *Server) forget() { _ = os.Remove(s.pidFile()) }

// sweep ends the server an earlier run of this app left when it was killed.
// On Windows the system already did.
func (s *Server) sweep() {
	s.mu.Lock()
	done := s.swept
	s.swept = true
	s.mu.Unlock()
	if done {
		return
	}
	raw, err := os.ReadFile(s.pidFile())
	if err != nil {
		return
	}
	var left leftover
	if json.Unmarshal(raw, &left) == nil {
		if left.Owner != os.Getpid() && left.OwnerStart != "" && system.ProcessStart(left.Owner) == left.OwnerStart {
			return
		}
		system.KillLeftover(left.PID, left.Start, mark)
	}
	s.forget()
}
