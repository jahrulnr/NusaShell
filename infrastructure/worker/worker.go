// Package worker provides a serial executor for interruptible jobs: one
// goroutine drains a bounded queue and runs a single Job at a time, so
// shared state behind the worker stays single-writer by construction.
//
// The split between interruption and termination is deliberate. Interrupt
// is a soft request — the running Job's own Interrupt hook decides how to
// stop early (cancel a context, signal a subprocess, close a transport) —
// while Terminate is the hard stop: it kills the job's execution context,
// drains the queue, and hands unstarted jobs back to the caller. Both a
// multi-step turn loop and a background tool fit the same Job contract.
package worker

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system/serverlog"
)

// Job is a unit of scheduled work. Execute runs on the worker's own
// goroutine and must converge — promptly after Interrupt, and always
// after its ctx dies (Terminate cancels it). Results travel on channels
// the job owns; Execute's return is a control signal — returning
// ErrTerminate retires the worker after the job completes.
//
// Interrupt may be called from any goroutine, possibly more than once,
// and must not block. A Job that runs longer than a moment should give
// its ctx a cancel path inside Interrupt.
type Job interface {
	Execute(ctx context.Context) error
	Interrupt()
}

// Steerable is the optional mid-run input contract a Job may implement.
// The worker delivers input out of band — it never interrupts Execute to
// deliver, so the job folds input at its own safe point. RecallSteer
// withdraws the newest un-fired input so the caller can take it back
// before it lands; ok=false means nothing was pending.
//
// Steer runs while the worker holds its state lock so the
// refuse-or-buffer decision is atomic against Interrupt: it must be a
// leaf-lock, non-blocking buffer append — never I/O, never a call back
// into the worker, the application, or the job's own execution state.
type Steerable interface {
	// Steer buffers the text and reports whether the job's mailbox took it.
	// False means the mailbox is already closed and nothing was buffered.
	Steer(text string) bool
	RecallSteer() (text string, ok bool)
}

// InputSteerable is a Steerable that also takes the full input form: text plus
// the selections, uploads, marks and relay record a prompt carries. The worker
// delivers it the same way — the job folds it at its own safe point.
type InputSteerable interface {
	Steerable
	// SteerInput buffers the input and returns the mailbox receipt the
	// caller shares with the job. The receipt and refusal are untyped here so
	// this package does not depend on the job layer that owns them.
	SteerInput(in valueobject.UserInput, record *entity.Message) (receipt any, err error)
	RecallInput(inputID string) bool
	// SteerInputAvailable reports whether the job's mailbox is open and has
	// room right now. open=false means the owning turn stopped reading it.
	SteerInputAvailable() (open, available bool)
}

var (
	// ErrClosed rejects Submit/Preempt on a terminated worker — the
	// caller respawns or re-routes.
	ErrClosed = errors.New("worker closed")
	// ErrFull rejects Submit when the queue is at capacity.
	ErrFull = errors.New("worker queue full")
	// ErrNotRunning answers Interrupt when nothing is running.
	ErrNotRunning = errors.New("no job running")
	// ErrTerminate is the Execute return that retires the worker — the
	// job finishes, the queue drains to the OnTerminate hook, and the
	// loop exits.
	ErrTerminate = errors.New("terminate worker")
)

const defaultQueueCap = 128

// Options tunes a Worker.
type Options struct {
	// QueueCap bounds queued jobs; Submit beyond it returns ErrFull.
	// Preempt bypasses the cap — control jobs are few by design.
	QueueCap int
	// OnIdle runs (off-lock) whenever the queue drains with nothing
	// running — the hook for idle reaping. The caller re-checks Idle()
	// before retiring the worker.
	OnIdle func(w *Worker)
	// OnTerminate runs after the loop exits via a job's ErrTerminate,
	// receiving the drained queue — the caller decides their fate.
	OnTerminate func(w *Worker, drained []Job)
}

// Worker is a serial job executor. Constructed workers start consuming
// immediately; Terminate or a job returning ErrTerminate stops the loop.
type Worker struct {
	opts     Options
	doorbell chan struct{}
	done     chan struct{}

	mu      sync.Mutex
	queue   []Job
	running Job
	runKill context.CancelCauseFunc
	runGID  uint64 // goroutine executing the running job — 0 when idle
	unwind  bool   // the running job was asked to stop — refuse new steer
	dead    bool
}

// New spawns a worker whose loop is live before New returns.
func New(opts Options) *Worker {
	if opts.QueueCap <= 0 {
		opts.QueueCap = defaultQueueCap
	}
	w := &Worker{
		opts:     opts,
		doorbell: make(chan struct{}, 1),
		done:     make(chan struct{}),
	}
	go w.loop()
	return w
}

// Submit queues a job FIFO. ErrFull when the queue is at capacity,
// ErrClosed once the worker is dead.
func (w *Worker) Submit(j Job) error {
	_, err := w.SubmitWithPosition(j)
	return err
}

// SubmitWithPosition is Submit plus the job's accepted position, decided in the
// same critical section as the append: zero when nothing is ahead of it (the
// next turn), otherwise its one-based waiting position. Reading Depth after the
// append cannot say that — the loop may already have taken the job, or not yet.
func (w *Worker) SubmitWithPosition(j Job) (int, error) {
	w.mu.Lock()
	switch {
	case w.dead:
		w.mu.Unlock()
		return 0, ErrClosed
	case len(w.queue) >= w.opts.QueueCap:
		w.mu.Unlock()
		return 0, ErrFull
	}
	position := 0
	if w.running != nil || len(w.queue) != 0 {
		position = len(w.queue) + 1
	}
	w.queue = append(w.queue, j)
	w.mu.Unlock()
	w.signal()
	return position, nil
}

// Preempt queues a job ahead of everything waiting and interrupts the
// running job — the job that "couldn't wait" runs next. Queue capacity
// does not apply: control traffic is rare by contract. Two preempts in
// flight run newest-first — the latest control intent wins.
func (w *Worker) Preempt(j Job) error {
	w.mu.Lock()
	if w.dead {
		w.mu.Unlock()
		return ErrClosed
	}
	w.queue = append([]Job{j}, w.queue...)
	running := w.running
	if running != nil {
		w.unwind = true
	}
	w.mu.Unlock()
	w.signal()
	if running != nil {
		running.Interrupt()
	}
	return nil
}

// Steer delivers mid-run input to the running job. False means nothing
// is running, the job takes no input, or the job is already unwinding —
// the caller decides what the undelivered text becomes. Delivery only
// buffers; the job folds input at its own safe point, so Steer never
// races the job's execution. Input handed to an unwinding job would be
// lost when it exits — the worker refuses instead.
func (w *Worker) Steer(text string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.unwind || w.dead {
		return false
	}
	// Buffer under the lock: an Interrupt landing between the check and
	// the push would otherwise take input the job will never fold.
	if s, ok := w.running.(Steerable); ok {
		return s.Steer(text)
	}
	return false
}

// RecallSteer withdraws the newest un-fired input from the running job.
// ok=false — nothing pending (or already consumed, or nothing running).
func (w *Worker) RecallSteer() (string, bool) {
	w.mu.Lock()
	running := w.running
	w.mu.Unlock()
	if s, ok := running.(Steerable); ok {
		return s.RecallSteer()
	}
	return "", false
}

// SteerInput buffers a full input on the running job. found is false when the
// running job takes no steering at all — the caller falls back to its queue.
// receipt is the mailbox entry the caller can share with that job, and err is
// the mailbox's refusal when it buffered nothing.
func (w *Worker) SteerInput(in valueobject.UserInput, record *entity.Message) (found bool, receipt any, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.unwind || w.dead {
		return false, nil, nil
	}
	s, ok := w.running.(InputSteerable)
	if !ok {
		return false, nil, nil
	}
	receipt, err = s.SteerInput(in, record)
	return true, receipt, err
}

// RecallInput withdraws one pending input by the id it was submitted under.
// False means nothing pending carries that id.
func (w *Worker) RecallInput(inputID string) bool {
	w.mu.Lock()
	running := w.running
	w.mu.Unlock()
	s, ok := running.(InputSteerable)
	if !ok {
		return false
	}
	return s.RecallInput(inputID)
}

// SteerInputAvailable reports whether the running job both takes full input and
// has mailbox room right now. It is only a preflight: SteerInput makes the final
// atomic decision. found=false also means the job's mailbox is already sealed —
// a dead turn is not a steering target.
func (w *Worker) SteerInputAvailable() (found, available bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.unwind || w.dead {
		return false, false
	}
	s, ok := w.running.(InputSteerable)
	if !ok {
		return false, false
	}
	open, available := s.SteerInputAvailable()
	if !open {
		return false, false
	}
	return true, available
}

// OnWorkerGoroutine reports whether the CALLER is the goroutine currently
// executing this worker's job. A job's own event handler runs on that
// goroutine — a synchronous same-worker post from inside it would queue
// behind the very job that hosts the handler and deadlock until the
// caller's ctx dies. Callers refuse such posts instead.
func (w *Worker) OnWorkerGoroutine() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.running != nil && w.runGID != 0 && w.runGID == goroutineID()
}

// Interrupt asks the running job to stop early — the job's own hook runs.
// ErrNotRunning when idle, nil when the signal was delivered (the job may
// still be unwinding). The unwinding marker refuses new steer input — a
// job asked to stop will not fold it.
func (w *Worker) Interrupt() error {
	w.mu.Lock()
	running := w.running
	if running != nil {
		w.unwind = true
	}
	w.mu.Unlock()
	if running == nil {
		return ErrNotRunning
	}
	running.Interrupt()
	return nil
}

// Terminate is the hard stop: marks the worker dead, kills the running
// job's context with the restart cause and interrupts it, then returns the
// drained queue so the caller decides what unstarted jobs deserve. Idempotent — a second
// call returns nil. The loop exits as soon as the running job unwinds.
func (w *Worker) Terminate() []Job {
	w.mu.Lock()
	if w.dead {
		w.mu.Unlock()
		return nil
	}
	w.dead = true
	drained := w.queue
	w.queue = nil
	running := w.running
	kill := w.runKill
	w.mu.Unlock()
	// Kill the context first: it is the cause the job sees, and a cause is
	// set once — an Interrupt arriving first would label a restart as the
	// owner's Stop for every tool it cuts. A job's own ctx inherits this
	// cause through Cancellable.
	if kill != nil {
		kill(dservice.ErrServerRestarted)
	}
	if running != nil {
		// The soft hook still fires, for a job that unwinds on it rather
		// than on its context; by now the cause is already the restart.
		running.Interrupt()
	}
	w.signal()
	return drained
}

// Dead reports whether the worker has been terminated — by Terminate or
// by a job returning ErrTerminate.
func (w *Worker) Dead() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dead
}

// Running answers the job executing right now, nil when the worker is between
// jobs. A caller that cares what is running reads it from the job itself.
func (w *Worker) Running() Job {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.running
}

// Idle reports whether nothing is running and the queue is empty.
func (w *Worker) Idle() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return !w.dead && w.running == nil && len(w.queue) == 0
}

// Depth is how many jobs wait in the queue — the number a room surface shows
// for accepted-but-not-yet-running work. Read at emit time, never counted
// beside the queue, so a drained queue reports zero instead of a stale count.
func (w *Worker) Depth() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.queue)
}

// Done closes when the loop exits — after the OnTerminate hook ran —
// so waiters observe a fully retired worker, not a dying one.
func (w *Worker) Done() <-chan struct{} { return w.done }

func (w *Worker) signal() {
	select {
	case w.doorbell <- struct{}{}:
	default:
	}
}

// safeCall runs a lifecycle hook — a hook panic must not kill the loop
// goroutine, or every job queued behind it is orphaned.
func safeCall(f func()) {
	defer func() {
		if r := recover(); r != nil {
			serverlog.ReportPanic("worker.safeCall", r)
		}
	}()
	f()
}

// loop is the executor: wake on the doorbell, drain the queue serially.
// Dead workers flush whatever is left to OnTerminate and exit; idle ones
// announce themselves and go back to sleep.
func (w *Worker) loop() {
	for range w.doorbell {
		for {
			w.mu.Lock()
			if w.dead || len(w.queue) == 0 {
				dead := w.dead
				var drained []Job
				if dead {
					drained = w.queue
					w.queue = nil
				}
				w.mu.Unlock()
				if dead {
					if w.opts.OnTerminate != nil {
						safeCall(func() { w.opts.OnTerminate(w, drained) })
					}
					close(w.done)
					return
				}
				if w.opts.OnIdle != nil {
					safeCall(func() { w.opts.OnIdle(w) })
				}
				break
			}
			j := w.queue[0]
			w.queue = w.queue[1:]
			w.running = j
			w.runGID = goroutineID()
			w.unwind = false
			ctx, kill := context.WithCancelCause(context.Background())
			w.runKill = kill
			w.mu.Unlock()

			// A panicking job must not wedge the worker — running would
			// stay set forever, done would never close, and the queue
			// would fill to a permanent ErrFull. The panic becomes an
			// error return; the job's own result channel still delivers.
			err := func() (err error) {
				defer func() {
					if r := recover(); r != nil {
						serverlog.ReportPanic("worker.loop", r)
						err = fmt.Errorf("job panicked: %v", r)
					}
				}()
				return j.Execute(ctx)
			}()

			kill(nil)
			w.mu.Lock()
			w.running = nil
			w.runKill = nil
			w.runGID = 0
			w.unwind = false
			if errors.Is(err, ErrTerminate) {
				w.dead = true
			}
			w.mu.Unlock()
		}
	}
}

// goroutineID reads the calling goroutine's id from its own stack header
// ("goroutine N […]:"). The worker stamps the executor goroutine at
// dequeue so OnWorkerGoroutine can refuse a reentrant post that would
// queue behind the very job running the caller. 0 on a malformed header.
func goroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	fields := strings.Fields(string(buf[:n]))
	if len(fields) < 2 || fields[0] != "goroutine" {
		return 0
	}
	id, _ := strconv.ParseUint(fields[1], 10, 64)
	return id
}
