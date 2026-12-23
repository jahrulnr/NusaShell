package agent

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

// heldQuietWindow is how long a held agent-initiated run may go without an
// update before it closes on its own — the generic end for adapters that
// send no origin marker. It closes only when no tool call is still
// pending, the sink's own notion of settled. Tests shrink it.
var heldQuietWindow = 60 * time.Second

// heldRequestTimeout bounds how long a permission or elicitation request
// that found a held run but no sink waits for a Follow or Prompt to
// attach before it is cancelled. Tests shrink it.
var heldRequestTimeout = 2 * time.Minute

// backgroundTaskIdleCeiling is how long after the last background-task
// sighting the idle reaper still leaves the process alone: an agent that
// launched background work may wake itself and report on it up to this
// long after the launch was last seen. A process whose agent left a
// terminal running gets the same window — the command may still be the
// agent's work. Tests shrink it.
var backgroundTaskIdleCeiling = 6 * time.Hour

// heldRunMaxUpdates bounds one held run's buffer. Past it the run keeps
// its close bookkeeping — the origin terminator and the quiet window
// still end it — but further updates drop with one warn.
const heldRunMaxUpdates = 2000

// heldRunMaxCount bounds the held-run queue per session. Past it a new
// run never opens: its updates drop with one warn, and the queue drains
// only through Follow and Prompt claims.
const heldRunMaxCount = 16

// heldRun buffers one agent-initiated run's session updates until a Follow
// or a Prompt claims it. The agent started the run itself — a background
// task it launched finished and it woke itself — so no session/prompt
// response delimits it; the run ends on the adapter's origin marker, on
// heldQuietWindow of silence with no tool call pending, or when the
// process exits. Updates keep arriving after a claim: claimed only stops
// the buffering, the close bookkeeping runs either way.
type heldRun struct {
	log    *slog.Logger
	convID string

	mu      sync.Mutex
	updates []acp.SessionUpdate
	seen    int
	claimed bool
	closed  bool
	end     string // "origin" or "quiet"
	capped  bool
	pending map[string]string // toolCallID -> last reported status
	lastAt  time.Time
	timer   *time.Timer
	wake    chan struct{}
}

func newHeldRun(log *slog.Logger, convID string) *heldRun {
	return &heldRun{log: log, convID: convID, pending: map[string]string{}, wake: make(chan struct{})}
}

// isClosed reports whether the run's terminator or quiet window already
// ended it.
func (h *heldRun) isClosed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed
}

// isClaimed reports whether a Follow already took this run.
func (h *heldRun) isClaimed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.claimed
}

// claim marks the run consumed-live: updates stop buffering and flow to
// the attached sink instead; the close bookkeeping continues so the
// claimant still learns when the run ends.
func (h *heldRun) claim() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.claimed = true
}

// buffered answers the updates held so far, in arrival order.
func (h *heldRun) buffered() []acp.SessionUpdate {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.updates)
}

// state answers the run's close flag and a channel that fires on the next
// change — what a waiting Follow selects on.
func (h *heldRun) state() (closed bool, wake <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed, h.wake
}

// observe records one update for an unclaimed run: it buffers the update
// and runs the close bookkeeping.
func (h *heldRun) observe(u acp.SessionUpdate) {
	h.fold(u, true)
}

// track records one update for a claimed run: the attached sink already
// has it live, so only the close bookkeeping runs.
func (h *heldRun) track(u acp.SessionUpdate) {
	h.fold(u, false)
}

// fold is the one arrival path. buffer says the update may join the held
// list — only while the run is unclaimed and under the cap; the pending
// tool calls, the quiet window, and the origin terminator are tracked
// either way.
func (h *heldRun) fold(u acp.SessionUpdate, buffer bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.seen++
	h.lastAt = time.Now()
	h.trackPendingLocked(u)
	h.armLocked()
	if buffer && !h.claimed {
		switch {
		case len(h.updates) >= heldRunMaxUpdates:
			if !h.capped {
				h.capped = true
				h.log.Warn("held agent run update cap reached; further updates drop", "conversation", h.convID, "cap", heldRunMaxUpdates)
			}
		default:
			h.updates = append(h.updates, u)
		}
	}
	if u.SessionUpdate == "usage_update" {
		if meta := parseClaudeMeta(u.Meta); meta.Origin != nil {
			h.closeLocked("origin")
			return
		}
	}
	h.signalLocked()
}

// trackPendingLocked mirrors the sink's settled() bookkeeping: a tool
// call is pending until an update reports it completed or failed.
// Callers hold h.mu.
func (h *heldRun) trackPendingLocked(u acp.SessionUpdate) {
	if u.ToolCallID == "" || (u.SessionUpdate != "tool_call" && u.SessionUpdate != "tool_call_update") {
		return
	}
	status := h.pending[u.ToolCallID]
	if u.Status != "" {
		status = u.Status
	}
	h.pending[u.ToolCallID] = status
}

// pendingOpenLocked reports whether any tracked tool call has no terminal
// status — the quiet window closes only once none is open.
// Callers hold h.mu.
func (h *heldRun) pendingOpenLocked() bool {
	for _, status := range h.pending {
		if status != "completed" && status != "failed" {
			return true
		}
	}
	return false
}

// armLocked (re)arms the quiet-window timer on every arrival.
// Callers hold h.mu.
func (h *heldRun) armLocked() {
	h.armInLocked(heldQuietWindow)
}

// armInLocked replaces the pending quiet check with one d from now.
// Callers hold h.mu.
func (h *heldRun) armInLocked(d time.Duration) {
	if h.timer != nil {
		h.timer.Stop()
	}
	h.timer = time.AfterFunc(d, h.quietCheck)
}

// quietCheck is the generic end for runs whose adapter sends no origin
// marker: heldQuietWindow of silence with no tool call pending closes the
// run. A timer that fired early re-arms for the remainder; one that finds
// work still open waits for the next arrival to re-arm.
func (h *heldRun) quietCheck() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	if remaining := heldQuietWindow - time.Since(h.lastAt); remaining > 0 {
		h.armInLocked(remaining)
		return
	}
	if h.pendingOpenLocked() {
		return
	}
	h.closeLocked("quiet")
}

// closeLocked ends the run and wakes its waiters. Callers hold h.mu.
func (h *heldRun) closeLocked(end string) {
	if h.closed {
		return
	}
	h.closed = true
	h.end = end
	h.log.Debug("held agent run closed", "conversation", h.convID, "updates", h.seen, "end", end)
	h.signalLocked()
}

// signalLocked wakes everyone selecting on wake. Callers hold h.mu.
func (h *heldRun) signalLocked() {
	close(h.wake)
	h.wake = make(chan struct{})
}

// signalLocked wakes request waiters on a turn or held-run transition.
// Callers hold s.mu.
func (s *session) signalLocked() {
	if s.wake == nil {
		s.wake = make(chan struct{})
		return
	}
	close(s.wake)
	s.wake = make(chan struct{})
}

// heldTailLocked returns the queue's last run — the only one that can
// still be open, since a new run opens only once the tail closed.
// Callers hold s.mu.
func (s *session) heldTailLocked() *heldRun {
	if len(s.held) == 0 {
		return nil
	}
	return s.held[len(s.held)-1]
}

// heldUpdate routes one session update into the held-run machinery while
// no live turn owns it. The open tail run takes everything; once it
// closed, agent work opens the next run — a lone usage_update never
// opens. Callers hold s.mu.
func (r *Runtime) heldUpdate(s *session, u acp.SessionUpdate) {
	if tail := s.heldTailLocked(); tail != nil && !tail.isClosed() {
		tail.observe(u)
		return
	}
	if !agentUpdateKind(u.SessionUpdate) {
		return
	}
	if len(s.held) >= heldRunMaxCount {
		if !s.heldCapped {
			s.heldCapped = true
			r.log.Warn("held agent run queue is full; further runs' updates drop", "conversation", s.convID, "cap", heldRunMaxCount)
		}
		return
	}
	run := newHeldRun(r.log, s.convID)
	s.held = append(s.held, run)
	s.heldCapped = false
	r.log.Debug("held agent run opened", "conversation", s.convID, "queued", len(s.held))
	if cb := r.opts.OnAgentRun; cb != nil {
		go cb(s.convID)
	}
	run.observe(u)
}

// turnForRequest answers the session's live turn for an agent request —
// a permission question or an elicitation — that arrived while held runs
// wait for a sink. While any run is held it waits for a Follow or Prompt
// to attach, bounded by heldRequestTimeout and the request's own ctx;
// without one the answer is immediate, as before.
func (s *session) turnForRequest(ctx context.Context) *turnSink {
	s.mu.Lock()
	t, held, wake := s.turn, len(s.held) > 0, s.wake
	s.mu.Unlock()
	if t != nil || !held {
		return t
	}
	timer := time.NewTimer(heldRequestTimeout)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			return nil
		case <-wake:
			s.mu.Lock()
			t, held, wake = s.turn, len(s.held) > 0, s.wake
			s.mu.Unlock()
			if t != nil || !held {
				return t
			}
		}
	}
}

// observeBackground keeps the session's set of agent-launched background
// tasks the reaper watches: a tool_call_update naming a backgroundTaskId
// adds it once — launches repeat the update as it streams — and each
// task-notification run terminator retires the oldest, since the
// terminator does not name its task. lastBackground stamps the freshest
// sighting for the idle ceiling. The live sink path and the held-run
// path both feed it here, once per update.
func (r *Runtime) observeBackground(s *session, u acp.SessionUpdate) {
	meta := parseClaudeMeta(u.Meta)
	taskID := ""
	if u.SessionUpdate == "tool_call_update" && meta.ClaudeCode.ToolResponse != nil {
		taskID = meta.ClaudeCode.ToolResponse.BackgroundTaskID
	}
	notification := u.SessionUpdate == "usage_update" && meta.Origin != nil && meta.Origin.Kind == "task-notification"
	if taskID == "" && !notification {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bgSeen == nil {
		s.bgSeen = map[string]bool{}
	}
	switch {
	case taskID != "":
		if !s.bgSeen[taskID] {
			s.bgSeen[taskID] = true
			s.bgTasks = append(s.bgTasks, taskID)
		}
		s.lastBackground = time.Now()
	case len(s.bgTasks) > 0:
		delete(s.bgSeen, s.bgTasks[0])
		s.bgTasks = s.bgTasks[1:]
		s.lastBackground = time.Now()
	}
}

// holdsAgentWork reports whether any session on the process still owes
// the agent work the reaper must not interrupt: an agent-launched
// background task inside the idle ceiling, or a held run no Follow has
// claimed yet — held updates never touch lastUse, and the Follow job
// queued for the run has no deadline, so only a claim or a drain frees
// the process.
func (p *proc) holdsAgentWork() bool {
	p.mu.Lock()
	sessions := make([]*session, 0, len(p.sessions))
	for _, s := range p.sessions {
		sessions = append(sessions, s)
	}
	p.mu.Unlock()
	for _, s := range sessions {
		s.mu.Lock()
		held := false
		for _, run := range s.held {
			if !run.isClaimed() {
				held = true
				break
			}
		}
		busy := len(s.bgTasks) > 0 && time.Since(s.lastBackground) < backgroundTaskIdleCeiling
		s.mu.Unlock()
		if held || busy {
			return true
		}
	}
	return false
}

// Follow attaches to a run the agent started on its own — a background
// task it launched finished and it woke itself — on the room's live
// session, and records it like a prompted turn: events stream through
// onEvent, permissions go to approve, and the assistant message is
// appended — partial and stamped interrupted when ctx ends first. With
// no such run held for the room it returns nil and appends nothing.
func (r *Runtime) Follow(ctx context.Context, p dservice.AgentFollow, onEvent event.TurnEventHandler, approve dservice.Approver) (err error) {
	defer func() { err = classifyPromptError(err) }()
	if p.Agent == nil || p.Conversation == nil {
		return apperror.NewInternalError("agent follow is incomplete", nil)
	}
	r.mu.Lock()
	s := r.sessions[p.Conversation.ID()]
	if s == nil {
		r.mu.Unlock()
		return nil
	}
	proc := s.proc
	end := proc.begin()
	r.mu.Unlock()
	defer end()

	sink := newTurnSink(ctx, onEvent, approve)
	sink.folders = s.folders
	sink.workspace = p.Workspace
	sink.elicit = p.Elicit
	if r.opts.Uploads != nil {
		sink.save = func(ctx context.Context, name, mediaType string, data []byte) (valueobject.Attachment, error) {
			_, a, err := r.opts.Uploads.Save(ctx, name, mediaType, data)
			return a, err
		}
	}
	sink.cost = &s.cost

	// The claim and the buffer drain share the session lock with the
	// notification router, so an update lands either in the held buffer
	// before the drain or in the sink after it — never between, never
	// twice. The oldest unclaimed run goes first: runs are recorded in
	// the order the agent started them.
	s.mu.Lock()
	runIdx := -1
	for i, held := range s.held {
		if !held.isClaimed() {
			runIdx = i
			break
		}
	}
	if runIdx < 0 {
		s.mu.Unlock()
		if len(s.held) == 0 {
			return nil
		}
		return apperror.New(409, "agent session is already running a turn", nil)
	}
	if s.turn != nil {
		s.mu.Unlock()
		return apperror.New(409, "agent session is already running a turn", nil)
	}
	run := s.held[runIdx]
	run.claim()
	for _, u := range run.buffered() {
		sink.update(u)
	}
	s.turn = sink
	s.turnRun = run
	s.signalLocked()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.turn = nil
		s.turnRun = nil
		for i, held := range s.held {
			if held == run {
				s.held = slices.Delete(s.held, i, i+1)
				break
			}
		}
		s.signalLocked()
		s.mu.Unlock()
	}()

	var callErr error
	var cancelled bool
	ctxDone := ctx.Done()
	var graceC <-chan time.Time
	var grace *time.Timer
wait:
	for {
		closed, wake := run.state()
		if closed {
			break
		}
		select {
		case <-wake:
		case <-ctxDone:
			// Like a cancelled prompt: ask the agent to stop, then keep
			// waiting — bounded by cancelGrace — for the run's close, so
			// its post-cancel frames land on this sink instead of
			// opening a phantom held run.
			cancelled = true
			ctxDone = nil
			_ = proc.client.Cancel(s.acpID)
			grace = time.NewTimer(cancelGrace)
			graceC = grace.C
		case <-graceC:
			break wait
		case <-proc.client.Done():
			callErr = acp.ErrProcessExited
			break wait
		}
	}
	if grace != nil {
		grace.Stop()
	}

	msg, buildErr := sink.finish(acp.PromptResult{StopReason: "end_turn"}, callErr, cancelled || ctx.Err() != nil)
	if buildErr != nil {
		return buildErr
	}
	if msg != nil {
		// The model the session reports is the one that answered; like a
		// prompted turn, an agent that reports none leaves it empty.
		s.mu.Lock()
		_, current, _ := modelOption(s.configs)
		s.mu.Unlock()
		msg.SetAuthor(valueobject.Author{AgentID: p.Agent.ID(), ModelID: current})
		p.Conversation.Append(*msg)
	}
	switch {
	case ctx.Err() != nil:
		return apperror.New(408, "turn canceled", ctx.Err())
	case callErr != nil:
		r.forgetProc(proc)
		return apperror.New(502, "agent process exited", processError(proc, callErr))
	}
	return nil
}
