package appllama

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Job kinds.
const (
	JobRuntime = "runtime" // an official build of llama.cpp
	JobSource  = "source"  // a build from git
	JobModel   = "model"   // a model download
)

// Job is one long piece of work the owner can watch and stop.
type Job struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Target  string `json:"target"` // the model id, or the build
	Label   string `json:"label"`
	Phase   string `json:"phase"`
	Done    int64  `json:"done"`
	Total   int64  `json:"total"`
	Message string `json:"message,omitempty"`
	Code    string `json:"code,omitempty"`
	Error   string `json:"error,omitempty"`
	Log     string `json:"log,omitempty"`
}

func (j Job) ended() bool {
	return j.Phase == dservice.LlamaPhaseDone || j.Phase == dservice.LlamaPhaseFailed || j.Phase == dservice.LlamaPhaseStopped
}

// work does a job's steps, reporting as it goes, and answers a closing line.
type work func(ctx context.Context, report func(dservice.LlamaProgress)) (string, error)

// jobs runs the queue. The engine and the models have a lane each, so a
// model downloads while llama.cpp does; inside a lane one job runs at a time.
type jobs struct {
	app *App

	mu   sync.Mutex
	next int
	list []*entry
	wg   sync.WaitGroup
	cond *sync.Cond
}

type entry struct {
	job    Job
	lane   string
	work   work
	cancel context.CancelFunc
	sent   time.Time
}

func (q *jobs) init(a *App) {
	q.app = a
	q.cond = sync.NewCond(&q.mu)
}

// snapshot lists what is queued, running, or failed.
func (q *jobs) snapshot() []Job {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]Job, 0, len(q.list))
	for _, e := range q.list {
		out = append(out, e.job)
	}
	return out
}

// active finds the job working on target that has not ended.
func (q *jobs) active(match func(Job) bool) (Job, bool) {
	for _, j := range q.snapshot() {
		if !j.ended() && match(j) {
			return j, true
		}
	}
	return Job{}, false
}

// add queues a job. A failed one on the same target makes way for it.
func (q *jobs) add(lane string, j Job, w work) Job {
	q.mu.Lock()
	q.next++
	j.ID, j.Phase = "j"+strconv.Itoa(q.next), dservice.LlamaPhaseQueued
	e := &entry{job: j, lane: lane, work: w}
	kept := q.list[:0]
	for _, old := range q.list {
		if !(old.job.ended() && old.job.Kind == j.Kind && (old.job.Target == j.Target || lane == laneRuntime)) {
			kept = append(kept, old)
		}
	}
	q.list = append(kept, e)
	q.startNext(lane)
	out := e.job
	q.mu.Unlock()
	q.app.notify(Event{Job: &out})
	return out
}

const (
	laneRuntime = "runtime"
	laneModel   = "model"
)

// startNext runs the lane's first waiting job when the lane is free. Callers
// hold mu.
func (q *jobs) startNext(lane string) {
	var next *entry
	for _, e := range q.list {
		if e.lane != lane || e.job.ended() {
			continue
		}
		if e.cancel != nil {
			return
		}
		if next == nil {
			next = e
		}
	}
	if next == nil || q.app.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(q.app.ctx)
	next.cancel = cancel
	next.job.Phase = dservice.LlamaPhasePrepare
	q.wg.Go(func() { defer cancel(); q.run(ctx, next) })
}

// frameEvery bounds the progress frames one job sends.
const frameEvery = 250 * time.Millisecond

func (q *jobs) run(ctx context.Context, e *entry) {
	line, err := e.work(ctx, func(p dservice.LlamaProgress) {
		q.mu.Lock()
		changed := e.job.Phase != p.Phase
		e.job.Phase, e.job.Done, e.job.Total, e.job.Message = p.Phase, p.Done, p.Total, p.Message
		if !changed && time.Since(e.sent) < frameEvery {
			q.mu.Unlock()
			return
		}
		e.sent = time.Now()
		out := e.job
		q.mu.Unlock()
		q.app.notify(Event{Job: &out})
	})
	q.mu.Lock()
	switch {
	case err == nil:
		e.job.Phase, e.job.Message, e.job.Error = dservice.LlamaPhaseDone, line, ""
	case ctx.Err() != nil || errors.Is(err, context.Canceled):
		e.job.Phase, e.job.Message = dservice.LlamaPhaseStopped, ""
	default:
		e.job.Phase, e.job.Message = dservice.LlamaPhaseFailed, ""
		e.job.Error, e.job.Code = sentence(err), codeOf(err)
		if q.app.d.BuildLog != nil {
			e.job.Log = q.app.d.BuildLog(err)
		}
	}
	out := e.job
	// A failure stays listed until it is retried or dismissed.
	if out.Phase != dservice.LlamaPhaseFailed {
		q.drop(e)
	}
	q.startNext(e.lane)
	q.cond.Broadcast()
	q.mu.Unlock()
	q.app.notify(Event{Job: &out})
}

func (q *jobs) drop(e *entry) {
	for i, x := range q.list {
		if x == e {
			q.list = append(q.list[:i:i], q.list[i+1:]...)
			return
		}
	}
}

// cancel stops a job, or dismisses one that failed. wait blocks until the
// work has let go of its files.
func (q *jobs) cancel(id string, wait bool) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, e := range q.list {
		if e.job.ID != id {
			continue
		}
		if e.cancel == nil || e.job.ended() {
			q.drop(e)
			out := e.job
			out.Phase = dservice.LlamaPhaseStopped
			go q.app.notify(Event{Job: &out})
			return true
		}
		e.cancel()
		for wait && !e.job.ended() {
			q.cond.Wait()
		}
		return true
	}
	return false
}

// waitLane blocks until no job of the lane is left to run.
func (q *jobs) waitLane(ctx context.Context, lane string) error {
	stop := context.AfterFunc(ctx, func() { q.mu.Lock(); q.cond.Broadcast(); q.mu.Unlock() })
	defer stop()
	q.mu.Lock()
	defer q.mu.Unlock()
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		busy := false
		for _, e := range q.list {
			busy = busy || (e.lane == lane && !e.job.ended())
		}
		if !busy {
			return nil
		}
		q.cond.Wait()
	}
}

func (q *jobs) wait() { q.wg.Wait() }

// sentence is what the screen shows for an error.
func sentence(err error) string {
	if app, ok := errors.AsType[apperror.IAppError](err); ok && app.StatusCode() != apperror.StatusInternalServerError {
		return app.Error()
	}
	return err.Error()
}

func codeOf(err error) string {
	if app, ok := errors.AsType[apperror.IAppError](err); ok {
		return app.Code()
	}
	return ""
}

// dismiss drops ended jobs that match.
func (q *jobs) dismiss(match func(Job) bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	kept := q.list[:0]
	for _, e := range q.list {
		if !(e.job.ended() && match(e.job)) {
			kept = append(kept, e)
		}
	}
	q.list = kept
}
