package agent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
	"github.com/jahrulnr/nusashell/infrastructure/service/workload"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

type terminal struct {
	id        string
	owner     *proc
	sessionID string
	command   string
	cwd       string

	mu        sync.Mutex
	buf       []byte
	full      []byte
	version   uint64
	notify    func(TerminalUpdate)
	limit     int
	truncated bool
	running   bool
	exit      *acp.TerminalExitStatus
	done      chan struct{}
	cmd       *exec.Cmd
	released  bool
	lastUsed  time.Time
}

type TerminalUpdate struct {
	ID         string                  `json:"id"`
	Output     string                  `json:"output"`
	ExitStatus *acp.TerminalExitStatus `json:"exitStatus,omitempty"`
	Version    uint64                  `json:"-"`
}

// maxTerminalFull caps the cumulative stream sent with every update — noisy
// commands can otherwise grow memory and each DB write without bound.
const maxTerminalFull = 256 << 10

func (t *terminal) append(p []byte) {
	t.mu.Lock()
	t.full = append(t.full, p...)
	if len(t.full) > maxTerminalFull {
		cut := len(t.full) - maxTerminalFull
		for cut < len(t.full) && !utf8.RuneStart(t.full[cut]) {
			cut++
		}
		t.full = append([]byte("[earlier output truncated]\n"), t.full[cut:]...)
	}
	t.buf = append(t.buf, p...)
	if t.limit > 0 && len(t.buf) > t.limit {
		extra := len(t.buf) - t.limit
		// Trim at a UTF-8 boundary.
		for extra < len(t.buf) && !utf8.RuneStart(t.buf[extra]) {
			extra++
		}
		t.buf = append([]byte(nil), t.buf[extra:]...)
		t.truncated = true
	}
	t.version++
	update := TerminalUpdate{ID: t.id, Output: string(t.full), Version: t.version}
	t.mu.Unlock()
	if t.notify != nil {
		t.notify(update)
	}
}

func (t *terminal) output() (string, bool, *acp.TerminalExitStatus) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lastUsed = time.Now()
	return string(t.buf), t.truncated, t.exit
}

type TerminalManager struct {
	mu        sync.Mutex
	terms     map[string]*terminal
	log       *slog.Logger
	loginPath func() string
	// workloads supervises each terminal's memory boundary; nil runs
	// terminals unwrapped — the pre-boundary behavior.
	workloads *workload.Supervisor
	// convOf resolves the conversation an ACP session id belongs to, so a
	// terminal can carry the conv:<id> marker the page watcher reads.
	// Nil marks nothing.
	convOf func(owner *proc, acpSessionID string) string
}

func NewTerminalManager(log *slog.Logger, loginPath func() string, workloads *workload.Supervisor) *TerminalManager {
	if log == nil {
		log = slog.Default()
	}
	if loginPath == nil {
		loginPath = system.LoginPath
	}
	tm := &TerminalManager{terms: map[string]*terminal{}, log: log.With("component", "terminals"), loginPath: loginPath, workloads: workloads}
	go tm.cleanupLoop()
	return tm
}

func (tm *TerminalManager) Handle(ctx context.Context, owner *proc, method string, params json.RawMessage, roots []string, notify func(TerminalUpdate)) (any, *acp.RPCError) {
	switch method {
	case "terminal/create":
		return tm.create(ctx, owner, params, roots, notify)
	case "terminal/output":
		return tm.outputReq(params)
	case "terminal/wait_for_exit":
		return tm.waitReq(ctx, params)
	case "terminal/kill":
		return tm.killReq(params)
	case "terminal/release":
		return tm.releaseReq(params)
	default:
		return nil, &acp.RPCError{Code: acp.CodeMethodNotFound, Message: "unsupported terminal method"}
	}
}

func (tm *TerminalManager) create(_ context.Context, owner *proc, raw json.RawMessage, roots []string, notify func(TerminalUpdate)) (any, *acp.RPCError) {
	var req acp.TerminalCreateRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "invalid terminal/create params"}
	}
	if strings.TrimSpace(req.Command) == "" {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "command is required"}
	}
	cwd, err := TerminalCwd(roots, req.Cwd)
	if err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: err.Error()}
	}
	limit := 1 << 20
	if req.OutputByteLimit != nil && *req.OutputByteLimit > 0 {
		limit = min(int(*req.OutputByteLimit), 16<<20)
	}
	cmd := terminalCommand(req.Command, req.Args, tm.loginPath())
	cmd.Dir = cwd
	cmd.Env = terminalEnv(req.Env, tm.loginPath())
	// The terminal marks its thread: a server it starts — detached or
	// not — names the conversation it works for. An agent-supplied
	// NUSASHELL_WORK was already stripped; only this one stands.
	if tm.convOf != nil {
		if convID := tm.convOf(owner, req.SessionID); convID != "" {
			cmd.Env = append(cmd.Env, dservice.AgentPageWorkEnv+"="+dservice.AgentPageMarkerConv+convID)
		}
	}
	// On Unix the child gets its own process group so a kill reaches the
	// whole tree; on Windows this is a no-op.
	acp.StartInOwnGroup(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: err.Error()}
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: err.Error()}
	}
	t := &terminal{
		id:        newTermID(),
		owner:     owner,
		sessionID: req.SessionID,
		command:   strings.Join(append([]string{req.Command}, req.Args...), " "),
		cwd:       cwd,
		limit:     limit,
		running:   true,
		done:      make(chan struct{}),
		cmd:       cmd,
		lastUsed:  time.Now(),
		notify:    notify,
	}
	// The workload boundary wraps the launch — a systemd scope on Linux,
	// Job Objects on Windows — so pipes, process group and exit status
	// are unchanged. A refused launch (unavailable boundary) answers an
	// RPC error naming the cause. The log names the program only: the
	// arguments may carry secrets.
	program := strings.Fields(req.Command)[0]
	lease, err := tm.workloads.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		tm.log.Warn("agent terminal could not start", "command", program, "error", err)
		return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: err.Error()}
	}
	if err := lease.Start(cmd); err != nil {
		lease.Finish(nil)
		tm.log.Warn("agent terminal could not start", "command", program, "error", err)
		return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: err.Error()}
	}
	tm.mu.Lock()
	tm.terms[t.id] = t
	tm.mu.Unlock()
	if owner != nil && owner.isDead() {
		// The process exited between launch and registration — forgetProc
		// sets dead before CloseFor, so either that check or CloseFor
		// ends this terminal; the id means nothing to a later process.
		// awaitExit still reaps it and finishes the lease.
		tm.kill(t)
		tm.mu.Lock()
		delete(tm.terms, t.id)
		tm.mu.Unlock()
		go tm.awaitExit(cmd, t, lease, stdout, stderr)
		return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: "the agent process has exited"}
	}
	if notify != nil {
		notify(TerminalUpdate{ID: t.id})
	}
	go tm.awaitExit(cmd, t, lease, stdout, stderr)
	return acp.TerminalCreateResponse{TerminalID: t.id}, nil
}

// awaitExit drains the command's output, reaps it, finishes its lease and
// publishes the exit — the same tail whether create answered or refused.
func (tm *TerminalManager) awaitExit(cmd *exec.Cmd, t *terminal, lease *workload.Lease, stdout, stderr io.Reader) {
	var wg sync.WaitGroup
	wg.Add(2)
	read := func(r io.Reader) {
		defer wg.Done()
		buf := make([]byte, 32*1024)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				t.append(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}
	go read(stdout)
	go read(stderr)
	wg.Wait()
	err := cmd.Wait()
	if lease.Finish(err) {
		// The slice's oom counters — not the bare signal — confirm the
		// kernel OOM killer ended this terminal under the shared cap.
		tm.log.Warn("agent terminal killed: out of memory", "id", t.id, "command", t.command)
	}
	status := exitStatus(cmd, err)
	t.mu.Lock()
	t.running = false
	t.exit = status
	t.version++
	update := TerminalUpdate{ID: t.id, Output: string(t.full), ExitStatus: status, Version: t.version}
	close(t.done)
	t.mu.Unlock()
	if t.notify != nil {
		t.notify(update)
	}
	tm.log.Debug("terminal exited", "id", t.id, "command", t.command, "status", status)
}

// TerminalCwd accepts a working directory inside any session root. An empty
// cwd uses the first root that exists — a deleted primary cwd falls back to
// another root rather than bricking every terminal. Paths outside every root
// are rejected.
func TerminalCwd(roots []string, cwd string) (string, error) {
	if len(roots) == 0 {
		return "", errors.New("session has no workspace root")
	}
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		var last error
		for _, root := range roots {
			if strings.TrimSpace(root) == "" || !filepath.IsAbs(root) {
				continue
			}
			abs, err := insideRoot(root, root, true)
			if err != nil {
				last = err
				continue
			}
			info, err := os.Stat(abs)
			if err != nil {
				last = err
				continue
			}
			if !info.IsDir() {
				last = fmt.Errorf("%s is not a directory", abs)
				continue
			}
			return abs, nil
		}
		if last != nil {
			return "", last
		}
		return "", errors.New("session has no workspace root")
	}
	if !filepath.IsAbs(cwd) {
		return "", errors.New("path must be absolute")
	}
	var last error
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		abs, err := insideRoot(root, cwd, true)
		if err == nil {
			return abs, nil
		}
		last = err
	}
	if last != nil {
		return "", last
	}
	return "", errors.New("session has no workspace root")
}

// terminalCommand builds the process for terminal/create. ACP sends a program
// and its args separately, which is what exec.Command expects. Some agents
// (e.g. Devin) send a whole shell line as command with no args, so when no
// args are given and the command does not resolve to a program, run it
// through the platform shell.
func terminalCommand(command string, args []string, loginPath string) *exec.Cmd {
	resolved, err := lookPathInLogin(command, loginPath)
	if len(args) == 0 && err != nil {
		if runtime.GOOS == "windows" {
			return windowsShellCommand(command)
		}
		return exec.Command("/bin/sh", "-c", command)
	}
	if err == nil {
		command = resolved
	}
	return exec.Command(command, args...)
}

func terminalEnv(extra []acp.EnvVar, loginPath string) []string {
	return filterEnv(os.Environ(), extra, loginPath)
}

// terminalAllowed is the environment an agent's terminal child inherits. It
// is an allowlist, not a copy: the child must not inherit the harness's own
// secrets (provider keys, channel tokens) just because it was spawned from
// the same process.
//
// Windows spellings are listed beside their Unix counterparts because the
// same child code runs on both. SYSTEMROOT and COMSPEC are how the platform
// locates itself and its shell, PATHEXT is how a bare name resolves to
// .exe/.cmd — without it `npm` is unresolvable — and USERPROFILE/APPDATA/
// TEMP are the Windows spelling of HOME and TMPDIR. A build that passes
// while the child starts stripped is the failure this list exists to stop.
var terminalAllowed = map[string]bool{
	"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "SHELL": true,
	"LANG": true, "LANGUAGE": true, "TERM": true, "TMPDIR": true, "TZ": true,
	"SYSTEMROOT": true, "SYSTEMDRIVE": true, "WINDIR": true, "COMSPEC": true,
	"PATHEXT": true, "USERPROFILE": true, "USERNAME": true, "USERDOMAIN": true,
	"APPDATA": true, "LOCALAPPDATA": true, "PROGRAMDATA": true,
	"TEMP": true, "TMP": true, "HOMEDRIVE": true, "HOMEPATH": true,
	"COMPUTERNAME": true, "OS": true,
	"NUMBER_OF_PROCESSORS": true, "PROCESSOR_ARCHITECTURE": true,
}

// filterEnv keeps the allowlisted variables from environ and appends extra.
// Names match case-insensitively: Windows stores them in whatever case they
// were first created — commonly `Path` and `SystemRoot` — so an exact-case
// lookup would drop PATH on the platform the list is meant to support. PATH
// is the one variable replaced rather than inherited: the runtime passes the
// current login PATH, every inherited case-variant is removed, and exactly
// one canonical PATH entry reaches the child. An explicit PATH in extra still
// wins because the agent asked for that terminal's own value.
func filterEnv(environ []string, extra []acp.EnvVar, loginPath string) []string {
	env := make([]string, 0, len(environ)+len(extra)+1)
	for _, e := range environ {
		k, _, _ := strings.Cut(e, "=")
		if strings.EqualFold(k, "PATH") {
			continue
		}
		upper := strings.ToUpper(k)
		if terminalAllowed[upper] || strings.HasPrefix(upper, "LC_") {
			env = append(env, e)
		}
	}
	path := loginPath
	for _, e := range extra {
		if e.Name == "" {
			continue
		}
		if strings.EqualFold(e.Name, "PATH") {
			path = e.Value
			continue
		}
		// The workload marker is the runtime's own fact — an agent may
		// not claim another thread's or another agent's name with it.
		if strings.EqualFold(e.Name, dservice.AgentPageWorkEnv) {
			continue
		}
		env = append(env, e.Name+"="+e.Value)
	}
	return append(env, "PATH="+path)
}

func exitStatus(cmd *exec.Cmd, err error) *acp.TerminalExitStatus {
	if cmd.ProcessState == nil {
		return nil
	}
	status := &acp.TerminalExitStatus{}
	if code := cmd.ProcessState.ExitCode(); code >= 0 {
		status.ExitCode = &code
	}
	if sig, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && sig.Signaled() {
		s := sig.Signal().String()
		status.Signal = &s
	}
	_ = err
	return status
}

func (tm *TerminalManager) get(raw json.RawMessage) (*terminal, *acp.RPCError) {
	var ref acp.TerminalRef
	if err := json.Unmarshal(raw, &ref); err != nil || ref.TerminalID == "" {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "terminaId is required"}
	}
	tm.mu.Lock()
	t := tm.terms[ref.TerminalID]
	tm.mu.Unlock()
	if t == nil {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "unknown terminal"}
	}
	if ref.SessionID != "" && ref.SessionID != t.sessionID {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "terminal belongs to another session"}
	}
	return t, nil
}

func (tm *TerminalManager) outputReq(raw json.RawMessage) (any, *acp.RPCError) {
	t, rpcErr := tm.get(raw)
	if rpcErr != nil {
		return nil, rpcErr
	}
	out, truncated, exit := t.output()
	return acp.TerminalOutputResponse{Output: out, Truncated: truncated, ExitStatus: exit}, nil
}

// waitForExitCap bounds one terminal/wait_for_exit call. It is the only
// terminal primitive that can hang a turn — a child that never exits would
// otherwise pin the session open forever — so the wait answers with an
// error instead: the process tree is killed and the terminal released,
// because an agent whose wait timed out cannot be counted on to clean up.
// A var, not a const, so tests can shrink it.
var waitForExitCap = 15 * time.Minute

func (tm *TerminalManager) waitReq(ctx context.Context, raw json.RawMessage) (any, *acp.RPCError) {
	t, rpcErr := tm.get(raw)
	if rpcErr != nil {
		return nil, rpcErr
	}
	timer := time.NewTimer(waitForExitCap)
	defer timer.Stop()
	select {
	case <-t.done:
	case <-timer.C:
		tm.kill(t)
		t.mu.Lock()
		t.released = true
		t.lastUsed = time.Now()
		t.mu.Unlock()
		return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: "wait_for_exit exceeded its time cap; the process was killed and the terminal released — for long-running commands, poll terminal/output instead of waiting, or re-run with shorter waits"}
	case <-ctx.Done():
		return nil, &acp.RPCError{Code: acp.CodeInternalError, Message: "wait cancelled"}
	}
	t.mu.Lock()
	status := t.exit
	t.mu.Unlock()
	if status == nil {
		status = &acp.TerminalExitStatus{}
	}
	return status, nil
}

func (tm *TerminalManager) killReq(raw json.RawMessage) (any, *acp.RPCError) {
	t, rpcErr := tm.get(raw)
	if rpcErr != nil {
		return nil, rpcErr
	}
	tm.kill(t)
	return map[string]any{}, nil
}

func (tm *TerminalManager) releaseReq(raw json.RawMessage) (any, *acp.RPCError) {
	t, rpcErr := tm.get(raw)
	if rpcErr != nil {
		return nil, rpcErr
	}
	tm.kill(t)
	t.mu.Lock()
	t.released = true
	t.lastUsed = time.Now()
	t.mu.Unlock()
	return map[string]any{}, nil
}

func (tm *TerminalManager) kill(t *terminal) {
	t.mu.Lock()
	running := t.running
	cmd := t.cmd
	t.mu.Unlock()
	if !running || cmd == nil || cmd.Process == nil {
		return
	}
	acp.KillGroup(cmd)
}

// CloseFor kills and forgets the terminals owner created in sessionID, or in
// every session when sessionID is empty. Terminal ids mean nothing to a later
// process or session, so nobody could poll or stop them after this.
func (tm *TerminalManager) CloseFor(owner *proc, sessionID string) {
	if owner == nil {
		return
	}
	tm.mu.Lock()
	var dead []*terminal
	for id, t := range tm.terms {
		if t.owner == owner && (sessionID == "" || t.sessionID == sessionID) {
			dead = append(dead, t)
			delete(tm.terms, id)
		}
	}
	tm.mu.Unlock()
	for _, t := range dead {
		tm.kill(t)
	}
}

// runningFor reports whether owner has a terminal still running — a process
// whose agent left one is not idle: the command may be doing the agent's
// work with no RPC in flight.
func (tm *TerminalManager) runningFor(owner *proc) bool {
	if owner == nil {
		return false
	}
	tm.mu.Lock()
	defer tm.mu.Unlock()
	for _, t := range tm.terms {
		if t.owner != owner {
			continue
		}
		t.mu.Lock()
		running := t.running
		t.mu.Unlock()
		if running {
			return true
		}
	}
	return false
}

func (tm *TerminalManager) cleanupLoop() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		tm.mu.Lock()
		for id, t := range tm.terms {
			t.mu.Lock()
			old := time.Since(t.lastUsed) > 30*time.Minute && !t.running
			t.mu.Unlock()
			if old {
				delete(tm.terms, id)
			}
		}
		tm.mu.Unlock()
	}
}

func (tm *TerminalManager) CloseAll() {
	tm.mu.Lock()
	terms := make([]*terminal, 0, len(tm.terms))
	for _, t := range tm.terms {
		terms = append(terms, t)
	}
	tm.mu.Unlock()
	for _, t := range terms {
		tm.kill(t)
	}
}

var _ = errors.New
var _ = fmt.Sprintf

func newTermID() string { return "term_" + strings.ToLower(rand.Text()[:12]) }

// insideRoot resolves p (absolute) to a real path inside root, following
// symlinks, so a link cannot lead out of the workspace. mustExist asks the
// path to exist.
func insideRoot(root, p string, mustExist bool) (string, error) {
	realRoot, err := filepath.EvalSymlinks(filepath.Clean(root))
	if err != nil {
		return "", err
	}
	clean := filepath.Clean(p)
	real, err := filepath.EvalSymlinks(clean)
	if err != nil {
		if mustExist || !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		// A file still to be written: its parent must be inside.
		parent, perr := filepath.EvalSymlinks(filepath.Dir(clean))
		if perr != nil {
			return "", perr
		}
		real = filepath.Join(parent, filepath.Base(clean))
	}
	rel, err := filepath.Rel(realRoot, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("path %q is outside the session workspace", p)
	}
	return real, nil
}
