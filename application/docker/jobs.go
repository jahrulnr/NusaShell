package appdocker

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Job phases.
const (
	PhaseRunning = "running"
	PhaseDone    = "done"
	PhaseFailed  = "failed"
	PhaseStopped = "stopped"
)

// setupJob is the id of the installation's job; every other id is a
// template's.
const setupJob = "setup"

// Job is one long piece of work the owner can watch and stop.
type Job struct {
	ID    string `json:"id"`
	Phase string `json:"phase"`
	// Step is what it does now, in a few words.
	Step      string    `json:"step,omitempty"`
	Log       string    `json:"log"`
	Error     string    `json:"error,omitempty"`
	Code      string    `json:"code,omitempty"`
	StartedAt time.Time `json:"startedAt"`
}

type job struct {
	mu     sync.Mutex
	state  Job
	cancel context.CancelFunc
	sent   time.Time
	notify func(Job)
	due    *time.Timer
}

const (
	logMax = 48 << 10
	// frameEvery bounds the progress frames one job sends.
	frameEvery = 250 * time.Millisecond
)

// Write adds to the job's log.
func (j *job) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	log := j.state.Log + strings.ToValidUTF8(strings.ReplaceAll(string(p), "\r\n", "\n"), "")
	if over := len(log) - logMax; over > 0 {
		// Cut at a line, so the first one shown is whole.
		if i := strings.IndexByte(log[over:], '\n'); i >= 0 {
			over += i + 1
		}
		log = log[over:]
	}
	j.state.Log = log
	j.send(false)
	return len(p), nil
}

func (j *job) step(text string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.state.Step = text
	j.send(true)
}

// send reports the job now, or a little later when it just did. Callers
// hold mu.
func (j *job) send(now bool) {
	if wait := frameEvery - time.Since(j.sent); !now && wait > 0 {
		if j.due == nil {
			j.due = time.AfterFunc(wait, func() {
				j.mu.Lock()
				defer j.mu.Unlock()
				j.due = nil
				j.send(true)
			})
		}
		return
	}
	j.sent = time.Now()
	j.notify(j.state)
}

func (j *job) snapshot() Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.state
}

func (j *job) running() bool { return j.snapshot().Phase == PhaseRunning }

// job answers the job of an id, nil when none was started.
func (a *App) job(id string) *Job {
	a.mu.Lock()
	j := a.jobs[id]
	a.mu.Unlock()
	if j == nil {
		return nil
	}
	s := j.snapshot()
	return &s
}

// start runs work as the job of id. One that runs already is answered as it
// is.
func (a *App) start(id string, work func(ctx context.Context, j *job) error) Job {
	a.mu.Lock()
	if old := a.jobs[id]; old != nil && old.running() {
		a.mu.Unlock()
		return old.snapshot()
	}
	ctx, cancel := context.WithCancel(a.ctx)
	j := &job{cancel: cancel, notify: a.d.Notify, state: Job{ID: id, Phase: PhaseRunning, StartedAt: time.Now().UTC()}}
	a.jobs[id] = j
	a.mu.Unlock()
	a.wg.Go(func() {
		defer cancel()
		err := work(ctx, j)
		j.mu.Lock()
		defer j.mu.Unlock()
		switch {
		case err == nil:
			j.state.Phase = PhaseDone
		case ctx.Err() != nil:
			j.state.Phase = PhaseStopped
		default:
			j.state.Phase, j.state.Error, j.state.Code = PhaseFailed, sentence(err), codeOf(err)
		}
		j.state.Step = ""
		j.send(true)
	})
	return j.snapshot()
}

// Cancel stops a job. Docker keeps what it has fetched, so another try goes
// on from there.
func (a *App) Cancel(id string) error {
	a.mu.Lock()
	j := a.jobs[id]
	a.mu.Unlock()
	if j == nil {
		return apperror.New(404, "nothing is running", errors.New("docker job "+id))
	}
	j.cancel()
	return nil
}

func codeOf(err error) string {
	if app, ok := errors.AsType[apperror.IAppError](err); ok && app.Code() != "" {
		return app.Code()
	}
	return dservice.DockerCode(err)
}

// sentence is the part of an error a person reads: a build's whole log is
// shown beside it.
func sentence(err error) string {
	s := strings.TrimSpace(err.Error())
	if code := dservice.DockerCode(err); code != "" {
		return s
	}
	lines := strings.Split(s, "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

var _ io.Writer = (*job)(nil)
