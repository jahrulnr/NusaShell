package aggregate

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ErrAutomationChanged rejects a write based on an out-of-date read of an
// automation: it was saved or fired in between.
var ErrAutomationChanged = errors.New("automation was changed elsewhere")

// MaxAutomationPrompt bounds the prompt an automation sends each run.
const MaxAutomationPrompt = 100_000

// MaxWebhookEvents bounds one webhook automation's event filter.
const MaxWebhookEvents = 20

// MaxWebhookRunsGoing bounds concurrent runs one webhook automation takes.
const MaxWebhookRunsGoing = 3

// MaxChainDepth bounds how many `next` hops a chain may hold: an automation
// may hand its result to at most five successors before the chain must end.
// The limit is enforced when the link is saved, where the whole chain is
// visible — a cycle or an over-deep chain is refused with a coded error.
const MaxChainDepth = 5

var webhookEventPattern = regexp.MustCompile(`^[A-Za-z0-9_:/-]+(\.[A-Za-z0-9_:/-]+)*$`)

// Automation sends a prompt to a runtime on a schedule. Each firing is one
// run: a turn in a thread, either a new thread per run or one thread the
// automation keeps. A run's final reply can also go to a chat.
type Automation struct {
	id      string
	name    string
	prompt  string
	agentID string
	// providerID/modelID name the model for a provider run; for an agent
	// run modelID is the agent's model, empty for the agent's default.
	// fusionID names the fusion a run leads instead; the three explicit
	// picks stay empty on it.
	providerID string
	modelID    string
	fusionID   string
	schedule   valueobject.Schedule
	// events is a webhook automation's event filter; empty takes every event.
	events []string
	thread enum.AutomationThread
	// conversationID is the thread a "same" automation keeps; empty until
	// its first run opens one.
	conversationID string
	projectID      string
	notify         *valueobject.ChatRef
	// next is the automation a successful run hands its final reply to;
	// empty ends the chain. gate decides post-run whether the reply's
	// effect — chat notification and the chain — is suppressed; quiet
	// silences only the chat notification.
	next  string
	gate  valueobject.AutomationGate
	quiet bool
	// check is the pre-run check a repeating automation looks at before
	// the model; the zero value runs every firing.
	check AutomationCheck
	// sandboxed confines every run to the project's folders (ADR-0019 §8);
	// off by default because many automations need credentials and tools
	// under the home folder.
	sandboxed bool
	expiresAt time.Time
	enabled   bool
	// nextRunAt is the next firing; zero when nothing is left to fire.
	nextRunAt time.Time
	createdAt time.Time
	updatedAt time.Time
	// version is the write concurrency token: the repository bumps it on
	// every stored change and refuses a write based on an older one.
	version int64
}

// NewAutomation builds an enabled automation. An empty id mints one.
// Runtime and schedule are set before it is saved.
func NewAutomation(id, name, prompt string, now time.Time) (*Automation, error) {
	vo, err := valueobject.NewID("au", id)
	if err != nil {
		return nil, err
	}
	a := &Automation{id: vo.String(), thread: enum.AutomationThreadNew, enabled: true, createdAt: now, updatedAt: now}
	if err := a.Describe(name, prompt); err != nil {
		return nil, err
	}
	return a, nil
}

// Describe sets the name and the prompt every run sends.
func (a *Automation) Describe(name, prompt string) error {
	name, prompt = strings.TrimSpace(name), strings.TrimSpace(prompt)
	if name == "" {
		return errors.New("an automation needs a name")
	}
	if prompt == "" {
		return errors.New("an automation needs a prompt")
	}
	if len(prompt) > MaxAutomationPrompt {
		return errors.New("the prompt is too long")
	}
	a.name, a.prompt = name, prompt
	return nil
}

// SetRuntime picks what runs: an agent (with an optional model), a
// provider and one of its models, or a fusion whose lead is the runtime.
// A fusion excludes the explicit picks. Changing it starts a new kept
// thread, since a thread's history belongs to how it was run.
func (a *Automation) SetRuntime(agentID, providerID, modelID, fusionID string) error {
	agentID, providerID, modelID, fusionID = strings.TrimSpace(agentID), strings.TrimSpace(providerID), strings.TrimSpace(modelID), strings.TrimSpace(fusionID)
	switch {
	case fusionID != "" && agentID != "":
		return errors.New("fusion cannot be combined with agent")
	case fusionID != "" && providerID != "":
		return errors.New("fusion cannot be combined with provider")
	case fusionID != "" && modelID != "":
		return errors.New("fusion cannot be combined with model")
	case agentID != "" && providerID != "":
		return errors.New("an automation runs on an agent or a provider, not both")
	case agentID == "" && providerID == "" && fusionID == "":
		return errors.New("an automation needs an agent, a provider and model, or a fusion")
	case providerID != "" && modelID == "":
		return errors.New("a provider run needs a model")
	case a.sandboxed && (agentID != "" || fusionID != ""):
		// A sandboxed run confines the harness's own tools; an agent
		// runs tools the sandbox does not cover, and a fusion may lead
		// or delegate to one — the runtime can never move onto them.
		return errors.New("a sandboxed automation cannot run on an agent or a fusion")
	}
	if agentID != a.agentID || providerID != a.providerID || modelID != a.modelID || fusionID != a.fusionID {
		a.conversationID = ""
	}
	a.agentID, a.providerID, a.modelID, a.fusionID = agentID, providerID, modelID, fusionID
	return nil
}

// SetSchedule replaces when the automation fires and plans its next run
// from now; an unchanged schedule keeps its plan. A new one-time moment
// more than a minute in the past is refused:
// it would fire at once, which is what Run now is for.
func (a *Automation) SetSchedule(s valueobject.Schedule, now time.Time) error {
	if s.IsZero() {
		return errors.New("an automation needs a schedule")
	}
	if a.schedule.Same(s) {
		return nil // an unchanged schedule keeps its plan, even a spent one
	}
	if s.Kind() == valueobject.ScheduleOnce && s.At().Before(now.Add(-time.Minute)) {
		return errors.New("that time has already passed")
	}
	a.schedule = s
	a.plan(now)
	return nil
}

// SetEvents replaces the webhook event filter. Entries are trimmed, empty
// ones dropped, and duplicates compare case-insensitively while the first
// spelling stays. An empty filter takes every event.
func (a *Automation) SetEvents(events []string) error {
	clean := make([]string, 0, len(events))
	seen := map[string]bool{}
	for _, event := range events {
		event = strings.TrimSpace(event)
		if event == "" {
			continue
		}
		if key := strings.ToLower(event); !seen[key] {
			seen[key] = true
			clean = append(clean, event)
		}
	}
	if len(clean) > 0 && a.schedule.Kind() != valueobject.ScheduleWebhook {
		return errors.New("only a webhook automation filters events")
	}
	if len(clean) > MaxWebhookEvents {
		return fmt.Errorf("a webhook automation filters at most %d events", MaxWebhookEvents)
	}
	for _, event := range clean {
		if len(event) > 100 || !webhookEventPattern.MatchString(event) {
			return fmt.Errorf("invalid webhook event %q", event)
		}
	}
	if len(clean) == 0 {
		a.events = nil
	} else {
		a.events = clean
	}
	return nil
}

// Accepts reports whether a webhook delivery passes the automation's filter.
// An "event.action" entry matches a sender that names the two separately;
// a dotted event name also matches itself.
func (a Automation) Accepts(event, action string) bool {
	if len(a.events) == 0 {
		return true
	}
	for _, entry := range a.events {
		if strings.EqualFold(entry, event) || (action != "" && strings.EqualFold(entry, event+"."+action)) {
			return true
		}
	}
	return false
}

// MaxRunsGoing is how many runs of the automation may be going at once:
// one for a clock schedule, so a manual run cannot overlap a firing. A
// webhook takes a few concurrent deliveries so a burst of events is not
// dropped, bounded so a flood cannot start unbounded turns.
func (a Automation) MaxRunsGoing() int {
	if a.schedule.Kind() == valueobject.ScheduleWebhook {
		return MaxWebhookRunsGoing
	}
	return 1
}

func (a *Automation) plan(now time.Time) {
	if a.schedule.Kind() == valueobject.ScheduleOnce {
		a.nextRunAt = a.schedule.At()
		return
	}
	a.nextRunAt = a.schedule.Next(now)
}

// SetThread picks a new thread per run or one kept thread.
func (a *Automation) SetThread(t enum.AutomationThread) {
	if t != a.thread {
		a.conversationID = ""
	}
	a.thread = t
}

// SetProject runs new threads inside a project; "" runs them outside any.
// A sandboxed automation's kept thread is a marked room bound to its
// project, and a marked room cannot move: changing the project starts a
// new kept thread, since confined history never follows the old folders
// (ADR-0019 §8).
func (a *Automation) SetProject(projectID string) {
	projectID = strings.TrimSpace(projectID)
	if a.sandboxed && projectID != a.projectID {
		a.conversationID = ""
	}
	a.projectID = projectID
}

// SetSandboxed switches the run's confinement (ADR-0019 §8). It needs a
// project — the project's folders are what the run may touch — and a
// runtime the harness drives itself: an agent runs its own tools the
// sandbox does not cover, and a fusion may lead or delegate to one.
// Flipping it starts a new kept thread: confined and unconfined history
// never share a room.
func (a *Automation) SetSandboxed(on bool) error {
	if on {
		switch {
		case a.agentID != "":
			return errors.New("a sandboxed automation cannot run on an agent")
		case a.fusionID != "":
			return errors.New("a sandboxed automation cannot run on a fusion")
		case a.projectID == "":
			return errors.New("a sandboxed automation needs a project")
		}
	}
	if on != a.sandboxed {
		a.conversationID = ""
	}
	a.sandboxed = on
	return nil
}

// Sandboxed reports whether runs are confined to the project's folders.
func (a Automation) Sandboxed() bool { return a.sandboxed }

// SetNotify sends each run's final reply to chat too; nil keeps results
// in the thread only.
func (a *Automation) SetNotify(chat *valueobject.ChatRef) { a.notify = chat }

// SetNext chains a successful run's final reply into another automation;
// "" ends the chain. Whether the target exists and the chain stays acyclic
// and shallow is the save path's check — it needs the stored automations.
func (a *Automation) SetNext(id string) { a.next = strings.TrimSpace(id) }

// SetGate replaces the post-run suppression rule.
func (a *Automation) SetGate(g valueobject.AutomationGate) { a.gate = g }

// SetQuiet marks completed runs to skip the chat notification; failures
// still notify.
func (a *Automation) SetQuiet(quiet bool) { a.quiet = quiet }

// SetExpiry stops the automation from firing after at; zero never expires.
// A new non-zero expiry already passed is refused; an unchanged one is
// kept, so an expired automation can still be edited. When an automation expired
// at now is un-expired — a later expiry or none — its next firing is
// re-planned from now, so a stale nextRunAt cannot fire a catch-up run.
func (a *Automation) SetExpiry(at, now time.Time) error {
	if !at.IsZero() && !at.Equal(a.expiresAt) && !at.After(now) {
		return errors.New("the expiry has already passed")
	}
	wasExpired := a.Expired(now)
	a.expiresAt = at
	if wasExpired && !a.schedule.IsZero() {
		a.plan(now)
	}
	return nil
}

// SetEnabled pauses or resumes. Resuming a repeating schedule plans from
// now, so runs missed while paused do not fire; a one-time run missed
// while paused fires on resume.
func (a *Automation) SetEnabled(enabled bool, now time.Time) {
	if enabled && !a.enabled && a.schedule.Kind() == valueobject.ScheduleCron {
		a.plan(now)
	}
	a.enabled = enabled
}

// Expired reports whether the automation is past its expiry at now.
func (a Automation) Expired(now time.Time) bool {
	return !a.expiresAt.IsZero() && now.After(a.expiresAt)
}

// Due reports whether a run should start at now.
func (a Automation) Due(now time.Time) bool {
	return a.enabled && !a.nextRunAt.IsZero() && !a.nextRunAt.After(now) && !a.Expired(now)
}

// Claim takes the due firing and plans the one after it. A repeating
// schedule that missed several firings runs once and moves past them.
// It returns the moment the run was scheduled for. Claiming is not an
// owner edit: updatedAt stays.
func (a *Automation) Claim(now time.Time) time.Time {
	scheduled := a.nextRunAt
	a.nextRunAt = a.schedule.Next(now)
	return scheduled
}

// KeepConversation records the thread a "same" automation continues.
func (a *Automation) KeepConversation(convID string) {
	if a.thread == enum.AutomationThreadSame {
		a.conversationID = convID
	}
}

// Touch records an owner edit at now. A save based on a read whose
// updatedAt is not the stored one is refused with ErrAutomationChanged by
// the repository.
func (a *Automation) Touch(now time.Time) { a.updatedAt = now }

// BumpVersion marks the write that just persisted this automation; the
// repository calls it after a successful guarded write so the next one is
// based on the version now stored.
func (a *Automation) BumpVersion() { a.version++ }

// Restore hydrates stored state without re-planning or re-validating it —
// the check comes back as stored, even one the current rules would refuse.
func (a *Automation) Restore(s valueobject.Schedule, enabled bool, nextRunAt time.Time, conversationID string,
	events []string, next string, gate valueobject.AutomationGate, quiet bool, check AutomationCheck, sandboxed bool, expiresAt, createdAt, updatedAt time.Time, version int64) {
	a.schedule, a.enabled, a.nextRunAt, a.conversationID = s, enabled, nextRunAt, conversationID
	a.events, a.next, a.gate, a.quiet, a.check = events, next, gate, quiet, check
	a.sandboxed = sandboxed
	a.expiresAt, a.createdAt, a.updatedAt, a.version = expiresAt, createdAt, updatedAt, version
}

func (a Automation) ID() string                       { return a.id }
func (a Automation) Name() string                     { return a.name }
func (a Automation) Prompt() string                   { return a.prompt }
func (a Automation) AgentID() string                  { return a.agentID }
func (a Automation) ProviderID() string               { return a.providerID }
func (a Automation) ModelID() string                  { return a.modelID }
func (a Automation) FusionID() string                 { return a.fusionID }
func (a Automation) Schedule() valueobject.Schedule   { return a.schedule }
func (a Automation) Events() []string                 { return append([]string(nil), a.events...) }
func (a Automation) Thread() enum.AutomationThread    { return a.thread }
func (a Automation) ConversationID() string           { return a.conversationID }
func (a Automation) ProjectID() string                { return a.projectID }
func (a Automation) Notify() *valueobject.ChatRef     { return a.notify }
func (a Automation) Next() string                     { return a.next }
func (a Automation) Gate() valueobject.AutomationGate { return a.gate }
func (a Automation) Quiet() bool                      { return a.quiet }
func (a Automation) ExpiresAt() time.Time             { return a.expiresAt }
func (a Automation) Enabled() bool                    { return a.enabled }
func (a Automation) NextRunAt() time.Time             { return a.nextRunAt }
func (a Automation) CreatedAt() time.Time             { return a.createdAt }
func (a Automation) UpdatedAt() time.Time             { return a.updatedAt }
func (a Automation) Version() int64                   { return a.version }
