package entity

import (
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// AutomationRun is one firing of an automation: when it was due, when it
// started and ended, the thread its turn ran in, and how it ended.
type AutomationRun struct {
	id             string
	automationID   string
	scheduledAt    time.Time
	startedAt      time.Time
	endedAt        time.Time
	conversationID string
	// event is the event that fired a webhook run; empty for a scheduled or
	// manual run.
	event  string
	status enum.RunStatus
	// note says why a run failed, or what went wrong after it finished
	// (the reply could not reach its chat).
	note string
	// quiet snapshots the automation's quiet flag when the run ended: a
	// quiet completed run sends no chat message but stays visible here.
	quiet bool
	// skipped marks a completed run whose effect the changed gate
	// suppressed — it ran, but sent no chat message and started no chain.
	skipped bool
	// finalHash fingerprints the run's final text for the next run's
	// changed-gate comparison; empty until a run completes.
	finalHash string
	// causeRunID names the run whose output started this one — set on a
	// chained run; nextRunID is its mirror on the run that chained here.
	causeRunID string
	nextRunID  string
}

// NewAutomationRun starts a run of automationID.
func NewAutomationRun(automationID string, scheduledAt, startedAt time.Time) (*AutomationRun, error) {
	id, err := valueobject.NewID("run", "")
	if err != nil {
		return nil, err
	}
	return &AutomationRun{id: id.String(), automationID: automationID, scheduledAt: scheduledAt, startedAt: startedAt, status: enum.RunRunning}, nil
}

// RestoreAutomationRun hydrates a stored run.
func RestoreAutomationRun(id, automationID string, scheduledAt, startedAt, endedAt time.Time, conversationID, event string, status enum.RunStatus, note string,
	quiet, skipped bool, finalHash, causeRunID, nextRunID string) *AutomationRun {
	return &AutomationRun{id: id, automationID: automationID, scheduledAt: scheduledAt, startedAt: startedAt, endedAt: endedAt,
		conversationID: conversationID, event: event, status: status, note: note,
		quiet: quiet, skipped: skipped, finalHash: finalHash, causeRunID: causeRunID, nextRunID: nextRunID}
}

// Bind records the thread the run's turn runs in.
func (r *AutomationRun) Bind(convID string) { r.conversationID = convID }

// SetEvent records the event that fired a webhook run.
func (r *AutomationRun) SetEvent(event string) { r.event = strings.TrimSpace(event) }

// SetQuiet records the automation's quiet flag at the run's end.
func (r *AutomationRun) SetQuiet(quiet bool) { r.quiet = quiet }

// MarkSkipped records that the changed gate suppressed this completed
// run's effect.
func (r *AutomationRun) MarkSkipped() { r.skipped = true }

// SetFinalHash records the fingerprint of the run's final text.
func (r *AutomationRun) SetFinalHash(hash string) { r.finalHash = hash }

// SetCauseRun records the run whose output started this one.
func (r *AutomationRun) SetCauseRun(runID string) { r.causeRunID = runID }

// SetNextRun records the run this one's output started.
func (r *AutomationRun) SetNextRun(runID string) { r.nextRunID = runID }

// Finish ends the run. A run already ended keeps its outcome.
func (r *AutomationRun) Finish(status enum.RunStatus, note string, at time.Time) {
	if r.status.Terminal() || !status.Terminal() {
		return
	}
	r.status, r.note, r.endedAt = status, strings.TrimSpace(note), at
}

// AddNote appends a later problem, such as a reply that could not reach
// its chat, without changing the outcome.
func (r *AutomationRun) AddNote(note string) {
	note = strings.TrimSpace(note)
	if note == "" {
		return
	}
	if r.note != "" {
		r.note += "; "
	}
	r.note += note
}

func (r AutomationRun) ID() string             { return r.id }
func (r AutomationRun) AutomationID() string   { return r.automationID }
func (r AutomationRun) ScheduledAt() time.Time { return r.scheduledAt }
func (r AutomationRun) StartedAt() time.Time   { return r.startedAt }
func (r AutomationRun) EndedAt() time.Time     { return r.endedAt }
func (r AutomationRun) ConversationID() string { return r.conversationID }
func (r AutomationRun) Event() string          { return r.event }
func (r AutomationRun) Status() enum.RunStatus { return r.status }
func (r AutomationRun) Note() string           { return r.note }
func (r AutomationRun) Quiet() bool            { return r.quiet }
func (r AutomationRun) Skipped() bool          { return r.skipped }
func (r AutomationRun) FinalHash() string      { return r.finalHash }
func (r AutomationRun) CauseRunID() string     { return r.causeRunID }
func (r AutomationRun) NextRunID() string      { return r.nextRunID }
