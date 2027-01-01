package toolexec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
	"github.com/jahrulnr/nusashell/infrastructure/system/pty"
)

const (
	// sessionBufferCap bounds undrained output per session — the rolling
	// tail keeps the newest bytes; dropped head bytes are counted into
	// the omitted marker, same contract as codex's HeadTailBuffer.
	sessionBufferCap = 1 << 20
	// collectRetain bounds each half of one Collect's retained window —
	// head and tail alike — so a flooding process cannot grow the
	// returned output past 2*collectRetain no matter how long the wait.
	collectRetain = sessionBufferCap
	// postExitDrainWait gives the reader goroutine a beat after the
	// process exits so trailing output is collected, mirroring codex's
	// POST_EXIT_CLOSE_WAIT_CAP.
	postExitDrainWait = 50 * time.Millisecond
)

// scrubEnv keeps session output textual and deterministic — codex's
// UNIFIED_EXEC_ENV set: a dumb TERM and cat pagers stop escape-heavy
// interactive UI, the C.UTF-8 locale pins output encoding, and
// NUSASHELL_CI marks the environment the way CODEX_CI marks codex's.
var scrubEnv = map[string]string{
	"NO_COLOR":     "1",
	"TERM":         "dumb",
	"LANG":         "C.UTF-8",
	"LC_CTYPE":     "C.UTF-8",
	"LC_ALL":       "C.UTF-8",
	"COLORTERM":    "",
	"PAGER":        "cat",
	"GIT_PAGER":    "cat",
	"GH_PAGER":     "cat",
	"NUSASHELL_CI": "1",
}

// terminalSession is one long-lived child. Its reader and waiter
// goroutines belong to the session — never to a caller ctx — so an
// interrupted turn leaves the process running. Terminate is the only
// reaper; it is idempotent and safe to call from any goroutine.
type terminalSession struct {
	id  int
	tty bool
	// command is what the session was opened with — write_stdin reads it to
	// tell a shell (typed lines are commands) from a REPL or editor (they are
	// input).
	command string
	// label is the owner's live-list row: the agent's description, or the
	// command itself when it gave none. startedAt orders the list.
	label     string
	startedAt time.Time
	child     child
	// wake is the session's opt-in to reporting its exit; stoppedBy names
	// who asked for its end, so a reader hears "stopped" rather than a
	// signal failure. It is written under mu and settles under stopMu, which
	// serializes stops against the reaper.
	wake      bool
	stoppedBy dservice.StopActor
	// exitRead is set once a tool result has returned this session's exit to
	// the model (AcknowledgeExit). onExitRead acknowledges the exit completion
	// in the session's room; the store sets it at open, nil outside the store.
	exitRead   bool
	onExitRead func()
	stopMu     sync.Mutex

	done      chan struct{} // closed when Wait() returns
	readerEOF chan struct{} // closed when the output stream hits EOF
	notify    chan struct{} // cap 1 — output appended
	// interaction is a cap-1 semaphore serializing store-level
	// write/poll interactions — codex's interaction_lock: calls on one
	// session share the draining buffer, so they queue instead of racing.
	interaction chan struct{}
	exitCode    int    // written before done closes
	signal      string // set instead of a negative code when a signal reaped the process
	oomKilled   bool   // the lease slice's oom counters confirmed an out-of-memory kill
	exited      atomic.Bool
	lastUsed    atomic.Int64 // unixnano — store's LRU clock
	terminated  atomic.Bool

	mu      sync.Mutex // pending + omitted
	writeMu sync.Mutex // serialize stdin/master writes
	pending []byte     // undrained output — rolling tail window
	omitted int        // bytes dropped from pending's head
}

// sessionEnv builds the child environment: the daemon env minus the
// scrubbed keys, then the scrub values — explicit overwrites beat relying
// on last-entry-wins semantics — and last the thread's page-watch marker.
func sessionEnv(parent []string, convID string) []string {
	if parent == nil {
		parent = system.LoginEnviron(os.Environ())
	}
	env := make([]string, 0, len(parent)+len(scrubEnv))
	for _, kv := range parent {
		key, _, _ := strings.Cut(kv, "=")
		if _, scrubbed := scrubEnv[key]; !scrubbed {
			env = append(env, kv)
		}
	}
	for k, v := range scrubEnv {
		env = append(env, k+"="+v)
	}
	return agentPageMarkerEnv(env, convID)
}

// child is the process behind one session: here or on another machine.
type child interface {
	io.Reader // merged output; an error is its end
	io.Writer // terminal input, tty children only
	Interrupt() error
	// Wait blocks until the process itself has ended. A descendant that
	// keeps the output open never holds it back.
	Wait() dservice.ProcessExit
	// Kill ends the process tree on a deliberate stop and reports a signal
	// that could not be delivered; the session then stays live for a
	// retry. It releases the streams once the end was signaled.
	Kill() error
	// ForceKill is the best-effort reaper: it ends the tree and
	// releases the streams even when the signal fails, reporting
	// whether the end was signaled so a reap wait can finish.
	ForceKill() error
}

// startSession runs a started child as a session. A session must outlive
// the tool call that opened it, so nothing here is bound to a caller ctx.
func startSession(req dservice.TerminalOpenRequest, c child) *terminalSession {
	label := strings.TrimSpace(req.Description)
	if label == "" {
		label = req.Command
	}
	s := &terminalSession{
		tty:         req.TTY,
		command:     req.Command,
		label:       label,
		startedAt:   time.Now(),
		wake:        req.Wake,
		child:       c,
		done:        make(chan struct{}),
		readerEOF:   make(chan struct{}),
		notify:      make(chan struct{}, 1),
		interaction: make(chan struct{}, 1),
	}
	s.touch()
	go s.read()
	go s.wait()
	return s
}

// read drains the child into the pending buffer. EOF lands when the last
// writer in the tree is gone — a descendant can outlive the leader, so the
// reader ends independently of wait().
func (s *terminalSession) read() {
	buf := make([]byte, 8192)
	for {
		n, err := s.child.Read(buf)
		if n > 0 {
			s.append(buf[:n])
		}
		if err != nil {
			close(s.readerEOF)
			return
		}
	}
}

// wait publishes the exit before closing done: Collect can never observe
// Running=false with a stale zero. An end nobody can put a code on — a
// signal, a lost connection — is told in words, never as code -1.
func (s *terminalSession) wait() {
	exit := s.child.Wait()
	s.exitCode, s.signal, s.oomKilled = exit.Code, exit.Signal, exit.KilledByMemoryLimit
	if exit.Err != nil {
		s.signal = exit.Err.Error()
	}
	s.exited.Store(true)
	close(s.done)
}

// localChild runs on this machine.
type localChild struct {
	cmd *exec.Cmd
	// handle carries the lifecycle gate (unix) or the Job Object close
	// (windows) from construction through wait — every group signal and
	// the reap serialize on it, so no signal lands on a recycled group id.
	handle *procHandle
	tty    bool
	// stream is the pty master, which also takes input, or the read end of
	// the output pipe.
	stream *os.File
}

// startLocal starts the child detached from any caller ctx, so
// exec.CommandContext is deliberately not used. Kill is the only reaper.
//
// Without a tty, stdout and stderr merge on one os.Pipe. Giving os/exec an
// *os.File means no copy goroutine: Wait is just the leader's reap, so a
// descendant inheriting the write end can stall the output's EOF but never
// exit publication. Stdin stays nil — codex's stdin_open=false for
// non-tty: the child gets /dev/null, so a program reading stdin hits EOF
// instead of blocking on a pipe Write would refuse to feed anyway.
//
// With one, the child gets a real pseudo-terminal's slave on 0/1/2 inside a
// fresh session with the pty as controlling terminal, so isatty probes
// answer true and the kernel owns job control.
func startLocal(req dservice.TerminalOpenRequest, env []string, convID string) (child, error) {
	var stream, far *os.File
	var cmd *exec.Cmd
	var handle *procHandle
	var err error
	if req.TTY {
		if stream, far, err = pty.Open(); err == nil {
			cmd, handle, err = ptyCommand(req.Command, far)
		}
	} else if stream, far, err = os.Pipe(); err == nil {
		cmd, handle = sessionCommand(req.Command)
		cmd.Stdout, cmd.Stderr = far, far
	}
	if err == nil {
		cmd.Dir, cmd.Env = req.Dir, sessionEnv(env, convID)
		err = launch(cmd, handle)
	}
	// The child holds its own copy of the far end — the parent copy must
	// close or reads never see EOF after the child exits.
	if far != nil {
		_ = far.Close()
	}
	if err != nil {
		if stream != nil {
			_ = stream.Close()
		}
		return nil, err
	}
	return &localChild{cmd: cmd, handle: handle, tty: req.TTY, stream: stream}, nil
}

// Read reports a pty's far side closing as EIO — that is its end, like EOF.
func (c *localChild) Read(b []byte) (int, error)  { return c.stream.Read(b) }
func (c *localChild) Write(b []byte) (int, error) { return c.stream.Write(b) }

// Interrupt delivers Ctrl-C. On a pty the byte goes through the line
// discipline — the kernel signals the foreground group; on pipes there
// is no line discipline, so the process group gets SIGINT directly.
func (c *localChild) Interrupt() error {
	if c.tty {
		_, err := c.stream.Write([]byte{3})
		return err
	}
	return c.interruptGroup()
}

func (c *localChild) Wait() dservice.ProcessExit {
	err := wait(c.cmd, c.handle)
	exit := dservice.ProcessExit{}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		// ExitCode is -1 when a signal reaped the process: not an exit
		// status, so the signal is recorded instead.
		if code := exitErr.ExitCode(); code > 0 {
			exit.Code = code
		} else {
			exit.Signal = exitErr.Error()
		}
	} else {
		exit.Err = err
	}
	return exit
}

func (c *localChild) Kill() error {
	if err := c.killTree(); err != nil {
		return err
	}
	_ = c.stream.Close()
	return nil
}

// ForceKill ends the tree even when the signal fails — the stream
// closes regardless, and the error tells the reaper there is no exit
// to wait for.
func (c *localChild) ForceKill() error {
	err := c.killTree()
	_ = c.stream.Close()
	return err
}

// append drops bytes into pending under the cap — the oldest bytes go and
// the omitted counter keeps the drain honest.
func (s *terminalSession) append(p []byte) {
	s.mu.Lock()
	s.pending = append(s.pending, p...)
	if len(s.pending) > sessionBufferCap {
		drop := len(s.pending) - sessionBufferCap
		// A drop that lands on a continuation byte splits a rune. Skip
		// the rest of that rune so the retained head stays valid UTF-8;
		// those bytes count as omitted, not as text.
		for drop < len(s.pending) && s.pending[drop]&0xC0 == 0x80 {
			drop++
		}
		s.omitted += drop
		// Reslice instead of copying: a full window under flood would
		// otherwise copy the whole cap on every read. The next growing
		// append moves only the live window, so the backing array stays
		// bounded and the copy cost is amortized.
		s.pending = s.pending[drop:]
	}
	s.mu.Unlock()
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

// drain empties pending — the "chars since last Collect" window — and
// prepends the omission marker when the cap dropped bytes. The returned
// count is the bytes that flowed through this drain (retained + omitted)
// so a Collect can report the honest pre-truncation total.
func (s *terminalSession) drain() (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	flowed := len(s.pending) + s.omitted
	if len(s.pending) == 0 {
		if s.omitted > 0 {
			marker := fmt.Sprintf("... %d bytes omitted ...\n", s.omitted)
			s.omitted = 0
			return marker, flowed
		}
		return "", 0
	}
	out := string(s.pending)
	s.pending = nil
	if s.omitted > 0 {
		out = fmt.Sprintf("... %d bytes omitted ...\n", s.omitted) + out
		s.omitted = 0
	}
	return out, flowed
}

func (s *terminalSession) ID() int         { return s.id }
func (s *terminalSession) Command() string { return s.command }

func (s *terminalSession) TTY() bool { return s.tty }
func (s *terminalSession) touch()    { s.lastUsed.Store(time.Now().UnixNano()) }

// tryInteraction mirrors codex's try_lock_owned on the interaction lock:
// true means the semaphore was free (acquired then released here), false
// means a write/poll interaction currently holds it — the store's
// eviction uses this to leave in-flight sessions alone.
func (s *terminalSession) tryInteraction() bool {
	select {
	case s.interaction <- struct{}{}:
		<-s.interaction
		return true
	default:
		return false
	}
}

// Exited reports process death with the code published before done
// closed — the pair is always consistent.
func (s *terminalSession) Exited() (bool, int) {
	if !s.exited.Load() {
		return false, 0
	}
	return true, s.exitCode
}

// Write feeds the terminal — TTY sessions only. Pipes
// sessions report ErrTerminalStdinClosed, matching codex: interactive
// input requires the tty backend, and \x03 goes through Interrupt. A dead
// process reports "session exited"; a live one that ignores stdin may
// block the write until Terminate lands.
func (s *terminalSession) Write(p []byte) error {
	if len(p) == 0 {
		return nil
	}
	// A dead pipes session has a closed stdin too. Death is the fact the
	// caller needs; the tty remedy is only for a live pipes child.
	if s.exited.Load() {
		return errors.New("session exited")
	}
	if !s.tty {
		return dservice.ErrTerminalStdinClosed
	}
	s.touch()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.child.Write(p)
	return err
}

// Interrupt delivers Ctrl-C to what the session runs.
func (s *terminalSession) Interrupt() error {
	if s.exited.Load() {
		return errors.New("session exited")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.child.Interrupt()
}

// Collect drains pending and waits up to maxWait for more output or the
// process exit. ctx cancel returns the accumulated output with the
// session left running — interruption never kills background work.
// Retention is a head+tail window: the sink sees every drained chunk,
// but the assembled Output keeps only the first and last collectRetain
// bytes, the dropped middle counted into an omission marker — a flood
// cannot turn one poll into an unbounded allocation.
func (s *terminalSession) Collect(ctx context.Context, maxWait time.Duration, sink func(string)) dservice.TerminalPoll {
	s.touch()
	deadline := time.NewTimer(maxWait)
	defer deadline.Stop()
	var head, tail []byte
	var omitted, total int
	collect := func(chunk string) {
		// The head fills only until the first byte reaches the tail —
		// tail bytes are chronologically newer, so a head still growing
		// after that would reorder the stream.
		if len(tail) == 0 && len(head) < collectRetain {
			n := min(collectRetain-len(head), len(chunk))
			// A cut inside a multibyte rune leaves its dangling bytes at
			// the head's end — keep the head valid and hand the whole
			// split rune to the tail instead.
			for n > 0 && n < len(chunk) && chunk[n]&0xC0 == 0x80 {
				n--
			}
			head = append(head, chunk[:n]...)
			chunk = chunk[n:]
		}
		if len(chunk) == 0 {
			return
		}
		tail = append(tail, chunk...)
		if len(tail) > collectRetain {
			// Same rune rule as the pending drop in append: skip the
			// rest of the split rune so the retained tail stays valid.
			drop := len(tail) - collectRetain
			for drop < len(tail) && tail[drop]&0xC0 == 0x80 {
				drop++
			}
			omitted += drop
			tail = tail[drop:]
		}
	}
	flush := func() {
		chunk, n := s.drain()
		total += n
		if chunk != "" {
			if sink != nil {
				sink(chunk)
			}
			collect(chunk)
		}
	}
	output := func() string {
		if omitted == 0 {
			return string(head) + string(tail)
		}
		return fmt.Sprintf("%s... %d bytes omitted ...\n%s", head, omitted, tail)
	}
	for {
		flush()
		if s.exited.Load() {
			// Drain until the stream ends or goes quiet. Bytes written
			// just before death can still be in flight, and a reader busy
			// delivering them keeps the window open; postExitDrainWait
			// bounds only silence, so an escaped inheritor holding the
			// stream without writing cannot pin the poll.
			quiet := time.NewTimer(postExitDrainWait)
			defer quiet.Stop()
			for {
				select {
				case <-s.notify:
					flush()
					quiet.Reset(postExitDrainWait)
					continue
				case <-s.readerEOF:
				case <-quiet.C:
				case <-ctx.Done():
				case <-deadline.C:
				}
				flush()
				return s.finishedPoll(output(), total)
			}
		}
		select {
		case <-s.notify:
		case <-s.done:
		case <-ctx.Done():
			return s.pollState(output(), total)
		case <-deadline.C:
			return s.pollState(output(), total)
		}
	}
}

func (s *terminalSession) pollState(out string, total int) dservice.TerminalPoll {
	if s.exited.Load() {
		return s.finishedPoll(out, total)
	}
	return dservice.TerminalPoll{Output: out, Running: true, TotalBytes: total}
}

// stopActor answers who ended an exited session on purpose. A process that
// still finished cleanly keeps its own outcome: only a killed or failed end is
// a stop. Taking stopMu waits out a stop whose signal landed but whose claim
// is not written yet; stop never holds it while the exit is unknown to a
// reader that already saw it.
func (s *terminalSession) stopActor() dservice.StopActor {
	s.stopMu.Lock()
	defer s.stopMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.signal == "" && s.exitCode == 0 {
		return ""
	}
	return s.stoppedBy
}

func (s *terminalSession) finishedPoll(out string, total int) dservice.TerminalPoll {
	return dservice.TerminalPoll{
		Output:              out,
		ExitCode:            s.exitCode,
		Signal:              s.signal,
		TotalBytes:          total,
		KilledByMemoryLimit: s.oomKilled,
		StoppedBy:           s.stopActor(),
	}
}

// AcknowledgeExit records that a tool result returned this session's exit to
// the model. Its completion, if it has one, is then acknowledged, and
// watchExit reports nothing for it. Only an exited session has an exit to
// acknowledge.
func (s *terminalSession) AcknowledgeExit() {
	if !s.exited.Load() {
		return
	}
	s.markExitRead()
}

// Abandon marks a session no tool result will ever report — its start was
// canceled before the id reached the model — so the exit that the kill causes
// is not reported either, whether or not it already parked.
func (s *terminalSession) Abandon() {
	s.markExitRead()
}

// markExitRead sets exitRead once and acknowledges the session's exit
// completion in its room.
func (s *terminalSession) markExitRead() {
	s.mu.Lock()
	first := !s.exitRead
	s.exitRead = true
	// Only these two kinds of exit ever become a completion.
	reported := s.wake || s.stoppedBy == dservice.StoppedByUser
	s.mu.Unlock()
	if first && reported && s.onExitRead != nil {
		s.onExitRead()
	}
}

// Terminate kills the process tree and waits out the goroutines. The
// session stays usable for a final Exited check; Write and Interrupt
// report the exited error.
func (s *terminalSession) Terminate() {
	if !s.terminated.CompareAndSwap(false, true) {
		return
	}
	s.stopMu.Lock()
	// ForceKill reports whether the end was signaled; a signal that
	// failed leaves the process running, so there is no reap to wait
	// for — waiting on done would hang until it exits on its own.
	err := s.child.ForceKill()
	s.stopMu.Unlock()
	if err == nil {
		<-s.done
	}
	// Reap the reader goroutine — bounded in case it is parked on a
	// stream whose far end an escaped process still holds.
	select {
	case <-s.readerEOF:
	case <-time.After(waitDelay):
	}
}

// stop is the deliberate end of a live session: it signals the process
// tree, claims the exit only once the signal landed, and waits for the
// reap. A kill that fails claims nothing — the exit then reads as
// whatever it naturally was — and leaves the session live for a retry.
// Unlike Terminate it reports the failure instead of swallowing it.
func (s *terminalSession) stop(by dservice.StopActor) error {
	s.stopMu.Lock()
	defer s.stopMu.Unlock()
	// A reaper that already owns the end — Terminate's CAS or a natural
	// exit — leaves nothing for a stop to claim.
	if s.exited.Load() || s.terminated.Load() {
		return dservice.ErrTerminalSessionGone
	}
	if err := s.child.Kill(); err != nil {
		return err
	}
	// The claim lands under the mutex the exit watcher reads it with,
	// and only on a delivered signal — never set-then-cleared, so a
	// failed kill cannot leave a stale claim behind.
	s.mu.Lock()
	s.stoppedBy = by
	s.mu.Unlock()
	<-s.done
	// Same bounded reader reap as Terminate.
	select {
	case <-s.readerEOF:
	case <-time.After(waitDelay):
	}
	return nil
}
