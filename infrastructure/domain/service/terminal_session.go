package service

import (
	"context"
	"errors"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ErrTerminalSessionGone reports an interaction against a session id that
// no longer resolves — the session was reaped, evicted, or its id reused
// while the call queued on the session's interaction lock.
var ErrTerminalSessionGone = errors.New("terminal session gone")

// ErrTerminalStdinClosed reports a Write against a session spawned without
// TTY — a pipes child gets a closed stdin (immediate EOF), so only
// Interrupt is accepted. Interactive input requires TerminalOpenRequest.TTY.
var ErrTerminalStdinClosed = errors.New("terminal session stdin is closed")

// ErrTerminalSessionsFull refuses a new session in a room that already runs
// as many as it may. Nothing that runs is ended to make room for another.
var ErrTerminalSessionsFull = errors.New("too many terminal sessions are running")

// StopActor is who ended a session on purpose; empty means nobody did, and the
// process ended by itself or by a signal from outside.
type StopActor string

const (
	StoppedByUser  StopActor = "user"
	StoppedByAgent StopActor = "agent"
)

// TerminalSessions owns the long-lived child processes tools open on behalf
// of a conversation — one registry per process, conversation-keyed, shared
// across rooms. Unlike CommandRunner's one-shot Run, sessions outlive the
// tool call that created them: ctx on Open covers the spawn only, never the
// session lifetime. Implementations reap through TerminateConversation when
// a room dies and TerminateAll on shutdown — sessions must never die with an
// arbitrary job ctx, or an interrupted turn would kill the background work
// the model just launched.
//
// A session has no time limit. It ends when its process exits, when Stop ends
// it, when its room dies, or with the server — never on a clock, and never to
// make room for another.
type TerminalSessions interface {
	Open(ctx context.Context, convID string, req TerminalOpenRequest) (TerminalSession, error)
	// Interact runs fn while holding the session's interaction lock —
	// calls against one session serialize because they share the draining
	// output buffer and stdin. After the lock lands, the registry is
	// re-checked: if the id was reaped or reused while the call queued,
	// fn never runs and ErrTerminalSessionGone is returned. A ctx that
	// dies while queued returns ctx.Err.
	Interact(ctx context.Context, convID string, id int, fn func(TerminalSession) error) error
	Terminate(convID string, id int) bool
	TerminateConversation(convID string)
	TerminateAll()
	// Live lists the room's sessions still running, oldest first — the
	// rows an owner's surface shows and a stop addresses. An exited
	// session stays collectible through Interact but is not live work.
	Live(convID string) []LiveExecSession
	// Stop ends one live session's process tree and waits for it to be
	// reaped. A missing, already-exited, or other-room id reports
	// ErrTerminalSessionGone; a kill that fails propagates its error and
	// the session stays live. by is told to everyone who reads the exit.
	// Terminate stays the best-effort reaper.
	Stop(convID string, id int, by StopActor) error
}

// TerminalSession is one running child process. Write feeds stdin — TTY
// sessions only, pipes sessions report ErrTerminalStdinClosed; Collect
// drains the buffered output since the previous Collect and waits up to
// maxWait for more — an empty drain is a poll, so there is no separate read
// verb. Interrupt delivers a Ctrl-C (SIGINT to the child's process group).
// Terminate SIGKILLs the group and reaps the session's goroutines; after it
// returns, no session resource may leak.
type TerminalSession interface {
	ID() int
	TTY() bool
	// Command is what the session was opened with: a shell runs the text
	// typed into it, a REPL or editor reads it as input.
	Command() string
	Write(p []byte) error
	Interrupt() error
	Collect(ctx context.Context, maxWait time.Duration, sink func(chunk string)) TerminalPoll
	Exited() (exit bool, code int)
	// AcknowledgeExit records that a tool result returned this session's exit
	// to the model. Call it only once that result is going back, and only for
	// an exit the result carries: the room is then not woken to hear it again.
	AcknowledgeExit()
	// Abandon marks a session no tool result will report, before it is killed,
	// so the kill's exit is not reported to the room either.
	Abandon()
	Terminate()
}

// TerminalOpenRequest is the spawn contract. TTY asks for a real
// pseudo-terminal — required by programs that probe isatty (password
// prompts, REPLs) and the only backend that keeps stdin open for Write;
// the default pipes backend is preferred for everything else because it
// needs no terminal emulation, and its closed stdin gives readers a
// deterministic EOF instead of blocking on input that can never arrive.
// Completion is one asynchronous finish a producer reports — a terminal session
// that ended, a media render that landed. It is data, never instruction: the
// record a model reads is rendered from these fields, and the wake it may trigger
// is a separate, rate-limited trigger. One completion, one record, ever.
// Completion is one asynchronous finish a room has not read yet. It is the
// value object itself: the sidecar that keeps it durable, the record a turn
// renders, and the session watcher that reports it all name one type.
type Completion = valueobject.Completion

// CompletionSink hears every completion a producer reports. It must never block
// the producer: an asynchronous exit reports and moves on.
type CompletionSink func(conversationID string, c Completion)

type TerminalOpenRequest struct {
	Command string
	Dir     string
	TTY     bool
	// Description is the agent's own label for the session — shown to the
	// owner, never executed. Live falls back to Command when it is empty.
	Description string
	// Wake opts this session in to reporting its exit: the room then reads the
	// completion on its next turn, and may be woken for it. Off by default — an
	// agent that says nothing wakes nothing.
	Wake bool
}

// LiveExecSession is one agent background session still running in a room —
// the exec_session processes that outlived their turn. It is the owner
// surface's row: the id write_stdin and the stop route address, the label
// the agent gave it (or its command), and when it started.
type LiveExecSession struct {
	ID        int       `json:"id"`
	Label     string    `json:"label"`
	StartedAt time.Time `json:"startedAt"`
	// Wake is the session's opt-in to waking the room when it exits — read
	// by the server only, never part of the row a client sees.
	Wake bool `json:"-"`
}

// TerminalPoll is one Collect result: the output drained since the previous
// Collect plus the process state at return. Output already carries an
// "... N bytes omitted ..." marker when the bounded buffer dropped bytes.
// TotalBytes counts everything the process emitted in the drained window —
// retained plus omitted — so callers report the honest pre-truncation
// scale even after the cap dropped head bytes.
type TerminalPoll struct {
	Output     string
	Running    bool
	ExitCode   int
	Signal     string // set when a signal reaped the process; ExitCode is then not a status
	TotalBytes int
	// KilledByMemoryLimit is set only when the session's memory boundary
	// confirms via its cgroup oom counters that the kernel OOM killer
	// ended the process.
	KilledByMemoryLimit bool
	// StoppedBy names who stopped the process, so a deliberate stop never
	// reads as a crash.
	StoppedBy StopActor
}
