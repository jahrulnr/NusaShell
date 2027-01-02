package appboss

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	appcontact "github.com/jahrulnr/nusashell/application/contact"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// A broken NusaBoss cannot report that it is broken: the harness does.
//
// When an event turn of the resident room fails — or the event never became a
// turn — the harness writes the owner a fixed message itself, through the same
// alert and chat delivery a report takes, without asking a model. An urgent
// event that was not handled is reported every time: what it says is news. A
// routine one is counted, and reported once, when failingRoutineReport have
// failed in a row; after that the harness stays quiet until an event turn
// succeeds, and then says NusaBoss works again. The count is the incident
// failingKey, so it survives a restart and NusaBoss reads it on the first
// heartbeat that works.
const (
	failingKey           = "nusaboss.failing"
	failingRoutineReport = 3
)

// Other threads: a runtime whose turns fail threadFailingAfter times in a row,
// in any room, or an automation whose runs do, is a routine event for
// NusaBoss to diagnose — once per incident; a success closes it.
const (
	threadFailingAfter       = 3
	failureSamples           = 5
	internalFailureSampleTag = "[internal NusaShell error, not the provider]"
)

// Sources of the failure incidents.
const (
	SourceNusaBoss   = "nusaboss"
	SourceThreads    = "threads"
	SourceAutomation = "automation"
	// SourceHarness marks an incident the harness itself detected — a fact
	// the finished-turn pipeline lost — rather than a runtime's failures.
	SourceHarness = "harness"
)

// failureStreak is consecutive failures of one runtime or automation.
type failureStreak struct {
	count   int
	samples []string
}

// reportable says whether a failed turn is a failure at all. The owner's stop,
// a restart cutting a turn, a caller that went away, and a chat sender the
// owner no longer admits are not.
func reportable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, dservice.ErrInterruptedByUser) || errors.Is(err, dservice.ErrServerRestarted) || errors.Is(err, context.Canceled) {
		return false
	}
	ae := apperror.As(err)
	if ae.Code() == appcontact.CodeSenderRefused {
		return false
	}
	return ae.StatusCode() != 408 || ae.IsUpstream()
}

// eventFailed is the harness's answer to an event NusaBoss could not handle.
// messageID is the event's line in the room, "" when it never got one.
func (a *App) eventFailed(ctx context.Context, ev valueobject.SystemEvent, _ string, err error) {
	if !reportable(err) {
		return
	}
	reason := firstLine(apperror.As(err).Error())
	title := ev.Title
	if title == "" {
		title = ev.Key
	}
	urgent := ev.Severity == enum.EventUrgent
	now := a.now()
	a.mu.Lock()
	in := a.incidents[failingKey]
	if in != nil && now.Sub(in.LastSeen) > a.staleAfterLocked() {
		in = nil
	}
	if in == nil {
		in = &Incident{Key: failingKey, Source: SourceNusaBoss, Severity: enum.EventRoutine, Since: now}
		a.incidents[failingKey] = in
	}
	// Severity only rises: once an urgent failure was reported, the owner
	// knows NusaBoss is broken and a routine count adds nothing.
	reported := in.Severity == enum.EventUrgent || in.Count >= failingRoutineReport
	in.Count++
	in.LastSeen = now
	if urgent {
		in.Severity = enum.EventUrgent
	}
	in.Title = fmt.Sprintf("NusaBoss failed to handle %d event(s) in a row; last %q: %s", in.Count, title, reason)
	count := in.Count
	a.mu.Unlock()
	a.save(ctx)
	a.log.Warn("NusaBoss could not handle an event", "key", ev.Key, "severity", ev.Severity, "error", err)
	var text string
	switch {
	case urgent:
		text = fmt.Sprintf("⚠️ NusaBoss could not handle an urgent event: %s\n\nIts model failed: %s\n\nThe event waits in the NusaBoss thread; nothing has looked at it yet.", title, reason)
	case !reported && count >= failingRoutineReport:
		text = fmt.Sprintf("⚠️ NusaBoss failed %d checks in a row (last: %s).\n\nError: %s\n\nUntil it works again it cannot watch this machine. This message is not repeated; you hear again when NusaBoss recovers.", count, title, reason)
	default:
		return
	}
	a.writeHarnessNote(ctx, text)
	if a.alerts != nil {
		a.alerts.Report(a.ConversationID(), firstLine(text), urgent)
	}
}

// eventSucceeded closes the failing incident once an event turn works, and
// tells the owner when a failure was reported to them.
func (a *App) eventSucceeded(ctx context.Context, convID string) {
	a.mu.Lock()
	in := a.incidents[failingKey]
	if in == nil {
		a.mu.Unlock()
		return
	}
	reported := in.Severity == enum.EventUrgent || in.Count >= failingRoutineReport
	count := in.Count
	delete(a.incidents, failingKey)
	a.mu.Unlock()
	a.save(ctx)
	if reported {
		text := fmt.Sprintf("✅ NusaBoss works again, after %d failed event(s).", count)
		a.writeHarnessNote(ctx, text)
		if a.alerts != nil {
			a.alerts.Report(convID, fmt.Sprintf("NusaBoss works again, after %d failed event(s).", count), false)
		}
	}
}

// writeHarnessNote leaves the harness's fixed failure message in the resident
// room. It is deliberately an assistant line: the owner reads it where the
// missed analysis would have appeared, but it never goes to a chat by itself.
func (a *App) writeHarnessNote(ctx context.Context, text string) {
	id := a.ConversationID()
	if id == "" {
		return
	}
	conv, err := a.rooms.Load(ctx, id)
	if err != nil {
		return
	}
	m, err := entity.NewMessage(enum.RoleAssistant, text)
	if err != nil {
		return
	}
	conv.Append(m)
	if err := a.rooms.Save(ctx, conv); err != nil {
		a.log.Warn("could not write the harness report in the NusaBoss room", "error", err)
	}
}

// supersedePendingLocked fails the oldest routine pending record for a chat
// once that chat already has a full backlog. Urgent reports are never
// superseded: they are the ones the owner must not lose in a failure storm.
func (a *App) supersedePendingLocked(chat valueobject.ChatRef) {
	pending := 0
	var oldest *drepo.BossDelivery
	for _, d := range a.deliveries {
		if d.State != DeliveryPending || d.Chat.Channel() != chat.Channel() || d.Chat.ChatID() != chat.ChatID() || d.Chat.Thread() != chat.Thread() {
			continue
		}
		pending++
		if !d.Urgent && (oldest == nil || d.CreatedAt.Before(oldest.CreatedAt)) {
			oldest = d
		}
	}
	if pending < deliveryPendingPerChat || oldest == nil {
		return
	}
	oldest.State, oldest.NextAt, oldest.Reason = DeliveryFailed, time.Time{}, "superseded by newer reports; this chat's report backlog was full"
}

// report tells the owner: a desktop alert, and a delivery record per linked
// chat on the retry ladder. With no linked chat it stays in the room. It
// makes no send: the records are saved pending — so a restart resumes them —
// and the delivery worker sends them, so the finished-turn hook that reports
// never waits on a chat.
func (a *App) report(ctx context.Context, convID, messageID, text string, urgent bool) {
	if a.alerts != nil {
		a.alerts.Report(convID, firstLine(text), urgent)
	}
	if a.chats == nil || a.sender == nil {
		return
	}
	links, err := a.chats.ListByConversation(ctx, convID)
	if err != nil || len(links) == 0 {
		// No chat registered: the report stays in the room, and no retry
		// record is made.
		return
	}
	now := a.now()
	var fresh []*drepo.BossDelivery
	for _, l := range links {
		fresh = append(fresh, &drepo.BossDelivery{ID: rand.Text()[:12], MessageID: messageID, Chat: l.Chat(), Display: l.Display(),
			State: DeliveryPending, Urgent: urgent, CreatedAt: now, NextAt: now, Text: text})
	}
	a.mu.Lock()
	for _, l := range links {
		a.supersedePendingLocked(l.Chat())
	}
	a.deliveries = append(a.deliveries, fresh...)
	if len(a.deliveries) > 50 {
		excess := len(a.deliveries) - 50
		kept := make([]*drepo.BossDelivery, 0, len(a.deliveries))
		for _, d := range a.deliveries {
			terminal := d.State == DeliverySent || d.State == DeliveryFailed || d.State == DeliveryUnknown
			if excess > 0 && terminal {
				excess--
				continue
			}
			kept = append(kept, d)
		}
		a.deliveries = kept
	}
	a.mu.Unlock()
	a.save(ctx)
	a.wakeDeliveries()
}

// threadFinished watches the turns of every other room: one runtime failing
// threadFailingAfter turns in a row is an incident NusaBoss is told about.
// The streak key and the sample come from the turn's fact — what its job
// reported about the binding it ran — never a fresh read of the room's store
// projection, which by seal time may already belong to a different turn. A
// none-before-load fact is the one silent case: the room was never read, so
// there is no binding to count; a factsLost one counts nothing either, but
// its loss is loud — one harness incident naming the room and kind.
func (a *App) threadFinished(convID, kind string, origin valueobject.TurnOrigin, err error, fact valueobject.TurnFact) {
	if fact.FactsLost {
		room := fact.Title
		if fact.LocalOnly {
			// The room's project keeps its content on this machine: the
			// incident keeps its notice and drops the title (ADR-0021).
			room = "a thread in a local-models-only project"
		} else if room == "" {
			room = convID
		}
		title := fmt.Sprintf("A finished %s turn's fact was lost in %s", kind, room)
		body := fmt.Sprintf("A %s turn in %s (%s) finished but the fact its job published never reached the journal — the turn was already sealed or evicted. This is a NusaShell defect, not a provider failure: the turn counted nothing toward any streak, and the loss is logged and counted on the job side.",
			kind, room, convID)
		a.noteIncident(valueobject.NewSystemEvent("turn.fact.lost."+slug(convID), SourceHarness, enum.EventRoutine, title), body)
		return
	}
	if err != nil && !reportable(err) {
		return
	}
	if fact.Resolution == enum.TurnFactNoneBeforeLoad {
		return
	}
	key, name := "", ""
	switch {
	case fact.ComboID != "":
		// One member failing is what a combo is for. Only a turn nobody
		// answered counts, and it counts against the combo.
		key, name = "runtime.failing.combo."+slug(fact.ComboID), "the model combo “"+cmp.Or(fact.ComboName, fact.ComboID)+"”"
	case fact.Runtime == enum.RuntimeAgent:
		key, name = "runtime.failing.agent."+slug(fact.AgentID), "agent "+fact.AgentID
	case fact.ProviderID != "":
		key, name = "runtime.failing.provider."+slug(fact.ProviderID), "provider "+fact.ProviderID
	default:
		return
	}
	if err == nil {
		a.streakEnded(key)
		return
	}
	room := fact.Title
	if fact.LocalOnly {
		// The room's project keeps its content on this machine: the
		// incident keeps its notice and drops the title (ADR-0021).
		room = "a thread in a local-models-only project"
	} else if room == "" {
		room = "Untitled thread"
	}
	originKind := string(origin.Kind)
	if originKind == "" {
		originKind = "web"
	}
	appErr := apperror.As(err)
	classTag := ""
	switch {
	case appErr.StatusCode() >= 500 && !appErr.IsUpstream():
		classTag = " " + internalFailureSampleTag
	case appErr.IsUpstream():
		classTag = fmt.Sprintf(" [upstream %d]", appErr.StatusCode())
	}
	// classTag stays the sample's tail: the diagnosis reads the internal
	// marker by suffix, so nothing may be appended after it.
	sample := fmt.Sprintf("%s (%s, %s): %s", room, convID, originKind, firstLine(appErr.Error()))
	if fact.ModelID != "" && fact.Runtime != enum.RuntimeAgent {
		sample = "model " + fact.ModelID + " in " + sample
	}
	if fact.Resolution == enum.TurnFactFallback && fact.FallbackModelID != "" {
		sample += " (answered by fallback " + fact.FallbackModelID + ")"
	}
	if fact.BindingSource == enum.TurnBindingOverride {
		sample += " (picked for this turn)"
	}
	sample += classTag
	a.streakFailed(key, SourceThreads, sample, func(count int, samples []string) (string, string) {
		title := fmt.Sprintf("Turns on %s failed %d times in a row", name, count)
		diagnosis := "Find out why — credentials, quota, the upstream, the binding — and tell the owner what to do."
		for _, sample := range samples {
			if strings.HasSuffix(sample, internalFailureSampleTag) {
				diagnosis = "Samples marked internal are NusaShell's own failure, not the provider's: read the panic and stack in `journalctl --user -u nusashell` by the conversation id, and report it as a NusaShell bug; credentials and quota are not the cause."
				break
			}
		}
		body := fmt.Sprintf("Turns on %s failed %d times in a row across NusaShell threads, with no success in between. Latest:\n- %s\n\n%s A success on %s closes this.",
			name, count, strings.Join(samples, "\n- "), diagnosis, name)
		return title, body
	})
}

// AutomationRan watches how automation runs end: one failing
// threadFailingAfter runs in a row is an incident NusaBoss is told about.
func (a *App) AutomationRan(name string, status enum.RunStatus, note string) {
	if !a.refreshEnabled(context.Background()) {
		return
	}
	if !a.watching(SourceAutomation) {
		return
	}
	key := "automation.failing." + slug(name)
	switch status {
	case enum.RunCompleted:
		a.streakEnded(key)
	case enum.RunFailed:
		sample := a.now().Format("2006-01-02 15:04") + ": " + firstLine(note)
		a.streakFailed(key, SourceAutomation, sample, func(count int, samples []string) (string, string) {
			title := fmt.Sprintf("Automation %q failed %d runs in a row", name, count)
			body := fmt.Sprintf("The automation %q failed %d runs in a row. Latest:\n- %s\n\nFind out why and tell the owner what to change. Its next successful run closes this.",
				name, count, strings.Join(samples, "\n- "))
			return title, body
		})
	}
}

// streakFailed counts one failure and, from the threshold on, notes the
// incident and queues its delivery — only news reaches the worker; the
// incident's save and Deliver run there, never in the hook.
func (a *App) streakFailed(key, source, sample string, describe func(count int, samples []string) (title, body string)) {
	a.mu.Lock()
	s := a.streaks[key]
	if s == nil {
		s = &failureStreak{}
		a.streaks[key] = s
	}
	s.count++
	s.samples = append(s.samples, sample)
	if len(s.samples) > failureSamples {
		s.samples = s.samples[len(s.samples)-failureSamples:]
	}
	count, samples := s.count, append([]string(nil), s.samples...)
	a.mu.Unlock()
	if count < threadFailingAfter {
		return
	}
	title, body := describe(count, samples)
	a.noteIncident(valueobject.NewSystemEvent(key, source, enum.EventRoutine, title), body)
}

// streakEnded resets a streak on a success and closes its incident in
// memory — which a restart may have kept without the count that opened it.
// The save is queued for the delivery worker like every other hook-side
// write, so the finished-turn hook never waits on the store.
func (a *App) streakEnded(key string) {
	a.mu.Lock()
	delete(a.streaks, key)
	_, open := a.incidents[key]
	delete(a.incidents, key)
	a.mu.Unlock()
	if open {
		a.enqueueDeliver(deliverWork{resolve: key})
	}
}
