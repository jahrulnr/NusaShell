package appagent

import (
	"context"
	"errors"
	"sync"
	"time"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// InstallStatus is where the install of one catalog harness stands.
type InstallStatus struct {
	State string `json:"state"`
	// Progress is the percentage the installer reports, nil when it reports none.
	Progress *int `json:"progress"`
	// ElapsedSeconds is how long the install has been running; 0 unless installing.
	ElapsedSeconds int `json:"elapsedSeconds"`
	// Message says why the last install failed; empty otherwise.
	Message string `json:"message"`
	// Output is the end of what a failed installer printed.
	Output string `json:"output"`
}

const (
	installIdle    = "idle"
	installRunning = "installing"
	installFailed  = "failed"
)

// installLimit bounds one installer run: several hundred MB on a slow
// connection still fit, a stalled download does not run forever.
const installLimit = time.Hour

// installRecord is one catalog install's live state. status, since, and
// ended are guarded by installState.mu; ctx, cancel, and done are fixed
// once the run starts.
type installRecord struct {
	status InstallStatus
	since  time.Time
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	ended  bool
}

func (r *installRecord) view() InstallStatus {
	v := r.status
	if v.State == installRunning {
		v.ElapsedSeconds = int(time.Since(r.since).Seconds())
	}
	if v.Progress != nil {
		p := *v.Progress
		v.Progress = &p
	}
	return v
}

// installState holds every catalog install's record behind its own mutex,
// like updateState. No lock is held while calling a port.
type installState struct {
	mu    sync.Mutex
	runs  map[string]*installRecord
	limit time.Duration
}

func newInstallState() *installState {
	return &installState{runs: map[string]*installRecord{}, limit: installLimit}
}

// view answers the id's present standing — idle when nothing ran — for
// reads that need no record handle.
func (s *installState) view(id string) InstallStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec := s.runs[id]; rec != nil {
		return rec.view()
	}
	return InstallStatus{State: installIdle}
}

// get returns the id's record for identity checks and its present view;
// running reports whether an installer is live.
func (s *installState) get(id string) (*installRecord, InstallStatus, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.runs[id]
	if rec == nil {
		return nil, InstallStatus{State: installIdle}, false
	}
	return rec, rec.view(), rec.status.State == installRunning
}

// begin claims the id for a new run and returns its record and view, or —
// when an install is already running — that record's view with started
// false. The run's context detaches from the request, like an update's:
// the owner may close the window while the download continues. A finished
// record — idle or failed — is replaced, which is how the next StartInstall
// clears a failure.
func (s *installState) begin(id string, parent context.Context) (*installRecord, InstallStatus, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec := s.runs[id]; rec != nil && rec.status.State == installRunning {
		return rec, rec.view(), false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), s.limit)
	rec := &installRecord{
		status: InstallStatus{State: installRunning},
		since:  time.Now(),
		ctx:    ctx,
		cancel: cancel,
		done:   make(chan struct{}),
	}
	s.runs[id] = rec
	return rec, rec.view(), true
}

// finish writes the run's terminal status, wakes anyone waiting on done,
// and releases the run's context. The record stays so a failed status
// keeps answering reads until the next StartInstall or CancelInstall.
func (s *installState) finish(rec *installRecord, status InstallStatus) {
	s.mu.Lock()
	rec.status = status
	if !rec.ended {
		rec.ended = true
		close(rec.done)
	}
	s.mu.Unlock()
	rec.cancel()
}

// setProgress stores the percentage the installer reported; -1 and any
// report after the run ended change nothing.
func (s *installState) setProgress(rec *installRecord, percent int) {
	if percent < 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.status.State != installRunning {
		return
	}
	p := percent
	rec.status.Progress = &p
}

// clearFailed resets a failed record to idle and answers the present
// view; anything else answers as it stands.
func (s *installState) clearFailed(id string) InstallStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.runs[id]
	if rec == nil {
		return InstallStatus{State: installIdle}
	}
	if rec.status.State == installFailed {
		rec.status = InstallStatus{State: installIdle}
	}
	return rec.view()
}

// StartInstall answers POST /agents/catalog/:id/install: it runs the
// catalog entry's install command for this host's platform in the
// background and answers with the install's standing. The checks run in
// order — unknown id, unavailable detector, already running, already
// installed, no command for this platform — and the claim under the state
// mutex keeps two concurrent calls from starting two installers.
func (app *AgentApp) StartInstall(ctx context.Context, id string) (InstallStatus, error) {
	entry, ok := Get(id)
	if !ok {
		return InstallStatus{}, apperror.New(404, "no such agent in the catalog", nil)
	}
	if app.detector == nil {
		return InstallStatus{}, apperror.New(503, "agent installs are unavailable", nil)
	}
	if _, view, running := app.installs.get(id); running {
		return view, nil
	}
	for _, c := range app.detector.Detect() {
		if c.ID == id {
			return InstallStatus{}, apperror.NewCoded(409, "agent_installed", "This agent is already installed.", nil)
		}
	}
	command := entry.Install.For(PlatformOf(app.hostOS))
	if command == "" {
		return InstallStatus{}, apperror.NewCoded(409, "agent_install_unavailable", "There is no installer for this agent on this system.", nil)
	}
	rec, view, started := app.installs.begin(id, ctx)
	if !started {
		return view, nil
	}
	go app.runInstall(rec, entry, command)
	return view, nil
}

// runInstall is the background half of StartInstall: it runs the vendor's
// command through the detector, then writes the terminal status — idle on
// a cancel or a verified install, failed with the reason and the output's
// tail otherwise.
func (app *AgentApp) runInstall(rec *installRecord, entry HarnessEntry, command string) {
	output, runErr := app.detector.RunInstall(rec.ctx, command, func(percent int) {
		app.installs.setProgress(rec, percent)
	})
	switch cause := context.Cause(rec.ctx); {
	case errors.Is(cause, context.Canceled):
		// Only CancelInstall cancels the run's context; the request's own
		// cancellation was detached in begin.
		app.installs.finish(rec, InstallStatus{State: installIdle})
	case errors.Is(cause, context.DeadlineExceeded):
		app.log.Warn("catalog install did not finish in time", "agent", entry.ID, "error", runErr)
		app.installs.finish(rec, InstallStatus{State: installFailed, Message: "The installer did not finish in an hour.", Output: output})
	case runErr != nil && output != "":
		app.log.Warn("catalog install failed", "agent", entry.ID, "error", runErr)
		app.installs.finish(rec, InstallStatus{State: installFailed, Message: "The installer failed.", Output: output})
	case runErr != nil:
		app.log.Warn("catalog install failed", "agent", entry.ID, "error", runErr)
		app.installs.finish(rec, InstallStatus{State: installFailed, Message: "The installer failed: " + trimPeriod(runErr.Error()) + "."})
	default:
		found := false
		for _, c := range app.detector.Detect() {
			if c.ID == entry.ID {
				found = true
				break
			}
		}
		if found {
			app.installs.finish(rec, InstallStatus{State: installIdle})
			return
		}
		app.log.Warn("catalog install finished but the agent was not found", "agent", entry.ID)
		app.installs.finish(rec, InstallStatus{State: installFailed,
			Message: "The installer finished, but NusaShell cannot find " + entry.Label + " on this machine.",
			Output:  output})
	}
}

// CancelInstall answers DELETE /agents/catalog/:id/install: it stops a
// running install — the run ends as a cancel, state idle — and waits for
// it to end or the request to. A failed record clears to idle; anything
// else answers its present standing.
func (app *AgentApp) CancelInstall(ctx context.Context, id string) (InstallStatus, error) {
	if _, ok := Get(id); !ok {
		return InstallStatus{}, apperror.New(404, "no such agent in the catalog", nil)
	}
	rec, _, running := app.installs.get(id)
	if !running {
		return app.installs.clearFailed(id), nil
	}
	rec.cancel()
	select {
	case <-rec.done:
	case <-ctx.Done():
	}
	_, st, _ := app.installs.get(id)
	return st, nil
}
