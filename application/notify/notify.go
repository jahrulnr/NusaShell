// Package appnotify decides which happenings deserve a desktop
// notification on the machine NusaShell runs on: a web turn that ended, a
// permission request, an automation run, a newer release. Showing one is
// the Notifier's job.
package appnotify

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appcontact "github.com/jahrulnr/nusashell/application/contact"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Rooms reads thread titles.
type Rooms interface {
	Info(ctx context.Context, id string) (drepo.ConversationInfo, error)
}

// deliveryTimeout leaves the platform backend time to start. It starts at
// the backend call, not while a routine successor waits behind another send.
const deliveryTimeout = 20 * time.Second

var processEpoch = func() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("notification process epoch: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}()

var deliverySequence struct {
	sync.Mutex
	next uint64
}

func nextDeliverySequence() uint64 {
	deliverySequence.Lock()
	defer deliverySequence.Unlock()
	deliverySequence.next++
	return deliverySequence.next
}

// App sends desktop notifications.
type App struct {
	sender  dservice.Notifier
	enabled func() bool
	rooms   Rooms
	app     string
	log     *slog.Logger
	muted   atomic.Bool
	policy  Policy

	replies     replyRollup
	bossReports reportRollup
	automations automationRollup

	mu       sync.Mutex
	routines map[string]*routineState
}

type routineState struct {
	latest  uint64
	running bool
	pending *delivery
}

type delivery struct {
	category enum.NotificationCategory
	key      string
	revision uint64
	present  func(context.Context) dservice.Notification
	record   func()
}

type replyRollup struct {
	mu     sync.Mutex
	total  int
	counts map[string]int
	recent []string
}

type replyRollupSnapshot struct {
	total  int
	rooms  int
	ids    []string
	counts map[string]int
}

func (r *replyRollup) add(convID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.counts == nil {
		r.counts = make(map[string]int)
	}
	r.total++
	r.counts[convID]++
	for i, id := range r.recent {
		if id == convID {
			r.recent = append(r.recent[:i], r.recent[i+1:]...)
			break
		}
	}
	r.recent = append([]string{convID}, r.recent...)
}

func (r *replyRollup) snapshot(limit int) replyRollupSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := replyRollupSnapshot{total: r.total, rooms: len(r.counts), counts: make(map[string]int)}
	if limit > len(r.recent) {
		limit = len(r.recent)
	}
	out.ids = append([]string(nil), r.recent[:limit]...)
	for _, id := range out.ids {
		out.counts[id] = r.counts[id]
	}
	return out
}

type reportRollup struct {
	mu     sync.Mutex
	total  int
	latest []string
}

func (r *reportRollup) add(body string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.total++
	r.latest = append([]string{oneLine(body, 200)}, r.latest...)
	if len(r.latest) > 3 {
		r.latest = r.latest[:3]
	}
}

func (r *reportRollup) snapshot() (int, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.total, append([]string(nil), r.latest...)
}

type automationRollupEvent struct {
	name   string
	status enum.RunStatus
	note   string
}

type automationRollup struct {
	mu     sync.Mutex
	total  int
	failed int
	latest []automationRollupEvent
}

type automationRollupSnapshot struct {
	total  int
	failed int
	latest []automationRollupEvent
}

func (r *automationRollup) add(name string, status enum.RunStatus, note string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.total++
	if status == enum.RunFailed {
		r.failed++
	}
	r.latest = append([]automationRollupEvent{{name: oneLine(name, 120), status: status, note: oneLine(note, 200)}}, r.latest...)
	if len(r.latest) > 3 {
		r.latest = r.latest[:3]
	}
}

func (r *automationRollup) snapshot() automationRollupSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return automationRollupSnapshot{
		total: r.total, failed: r.failed,
		latest: append([]automationRollupEvent(nil), r.latest...),
	}
}

// New wires the use case. enabled reads the owner's setting each time, so
// a change applies without a restart.
func New(sender dservice.Notifier, enabled func() bool, rooms Rooms, appName string, log *slog.Logger) *App {
	if log == nil {
		log = slog.Default()
	}
	a := &App{
		sender: sender, enabled: enabled, rooms: rooms, app: appName,
		log: log.With("component", "notify"), routines: make(map[string]*routineState),
	}
	if !sender.Available() {
		a.log.Info("desktop notifications unavailable", "backend", sender.Name(), "reason", sender.Reason())
	}
	return a
}

// Policy is the owner's per-event switchboard, read live like enabled.
// Category nil means every category is on; SidekickOn nil means the role
// rule applies — a turn the owner did not ask for stays silent in a
// sidekick or watch room.
type Policy struct {
	Category   func(enum.NotificationCategory) bool
	SidekickOn func() bool
}

// UsePolicy wires the policy before the finished-turn hooks read it.
func (a *App) UsePolicy(p Policy) { a.policy = p }

// Status is the notification state for the settings page.
type StatusCategory struct {
	ID string `json:"id"`
	On bool   `json:"on"`
}

type Status struct {
	Enabled    bool             `json:"enabled"`
	Available  bool             `json:"available"`
	Backend    string           `json:"backend"`
	Reason     string           `json:"reason,omitempty"`
	Sidekick   bool             `json:"sidekick"`
	Categories []StatusCategory `json:"categories"`
}

// Status reports whether notifications are on and can be shown here.
func (a *App) Status() Status {
	st := Status{
		Enabled: a.enabled(), Available: a.sender.Available(), Backend: a.sender.Name(),
		Reason: a.sender.Reason(), Sidekick: a.sidekickEnabled(),
	}
	for _, category := range enum.NotificationCategories() {
		on := true
		if a.policy.Category != nil {
			on = a.policy.Category(category)
		}
		st.Categories = append(st.Categories, StatusCategory{ID: string(category), On: on})
	}
	return st
}

// Test shows a sample notification, whatever the setting says.
func (a *App) Test(ctx context.Context) error {
	if a.muted.Load() || !a.sender.Available() {
		return apperror.New(409, "desktop notifications are not available here: "+a.sender.Reason(), nil)
	}
	n := dservice.Notification{Title: a.app, Body: "Desktop notifications are working."}
	n.Category = enum.NotificationTest
	n.Key = notificationKey(n.Category, "", nextDeliverySequence())
	ctx, cancel := context.WithTimeout(ctx, deliveryTimeout)
	defer cancel()
	if _, err := a.sender.Notify(ctx, n); err != nil {
		return apperror.New(502, err.Error(), err)
	}
	return nil
}

// Mute stops all notifications, for shutdown: turns cancelled by a
// restart should not raise alerts.
func (a *App) Mute() { a.muted.Store(true) }

// ContactRequest tells the owner someone the guard turned away wants to
// talk. It always stands alone; the channel admission path throttles repeats.
func (a *App) ContactRequest(channel, name string) {
	label := strings.TrimSpace(channel)
	switch label {
	case "whatsapp":
		label = "WhatsApp"
	case "telegram":
		label = "Telegram"
	default:
		if label != "" {
			label = strings.ToUpper(label[:1]) + label[1:]
		}
	}
	name = strings.TrimSpace(name)
	body := name + " on " + label + " wants to talk to you — add them in Contacts."
	a.send(enum.NotificationContactRequest, "", func(context.Context) dservice.Notification {
		return dservice.Notification{Title: "NusaShell", Body: body, Urgency: dservice.UrgencyNormal}
	}, nil)
}

// Report tells the owner the resident assistant has something to say: a
// result of a heartbeat or a system event that was not quiet. An urgent
// event's report is critical and protected.
func (a *App) Report(_, body string, urgent bool) {
	if urgent {
		a.send(enum.NotificationBossUrgent, "", func(context.Context) dservice.Notification {
			return dservice.Notification{Title: "NusaBoss", Body: body, Urgency: dservice.UrgencyCritical}
		}, nil)
		return
	}
	a.send(enum.NotificationBossReport, "", func(context.Context) dservice.Notification {
		return a.bossReportNotification()
	}, func() {
		a.bossReports.add(body)
	})
}

// send classifies and admits one delivery before any presentation or backend
// work. Routine revisions share a per-key ordered lane; every standalone
// delivery starts independently.
func (a *App) send(category enum.NotificationCategory, source string, present func(context.Context) dservice.Notification, record func()) {
	if a.muted.Load() || !a.sender.Available() || !a.enabled() {
		return
	}
	// A category the owner switched off is gated like the global switch:
	// nothing is queued and no rollup counts it.
	if a.policy.Category != nil && !a.policy.Category(category) {
		return
	}

	// Sequence allocation and routine admission share this lock so concurrent
	// callers cannot install an older revision after a newer one.
	deliverySequence.Lock()
	deliverySequence.next++
	seq := deliverySequence.next
	key := notificationKey(category, source, seq)
	d := delivery{category: category, key: key, present: present, record: record}
	if category.Replaceable() {
		a.mu.Lock()
		if d.record != nil {
			d.record()
		}
		state := a.routines[key]
		if state == nil {
			state = &routineState{}
			a.routines[key] = state
		}
		d.revision = seq
		state.latest = seq
		if state.running {
			state.pending = &d
			a.mu.Unlock()
			deliverySequence.Unlock()
			return
		}
		state.running = true
		a.mu.Unlock()
	}
	deliverySequence.Unlock()

	if category.Replaceable() {
		go a.deliverRoutine(d)
		return
	}
	go a.deliver(d)
}

func notificationKey(category enum.NotificationCategory, source string, seq uint64) string {
	switch category {
	case enum.NotificationReplyReady:
		return "reply-ready"
	case enum.NotificationAutomation:
		return "automation"
	case enum.NotificationUpdate:
		return "update"
	case enum.NotificationBossReport:
		return "boss-report"
	}
	identity := fmt.Sprintf("%s:%d", processEpoch, seq)
	switch category {
	case enum.NotificationApproval:
		return "approval:" + source + ":" + identity
	case enum.NotificationTurnFailed:
		return "turn-failed:" + source + ":" + identity
	case enum.NotificationBossUrgent:
		return "boss-urgent:" + identity
	case enum.NotificationContactRequest:
		return "contact-request:" + identity
	case enum.NotificationTest:
		return "test:" + identity
	default:
		return ""
	}
}

func (a *App) deliverRoutine(d delivery) {
	for {
		a.deliver(d)
		a.mu.Lock()
		state := a.routines[d.key]
		if state == nil {
			a.mu.Unlock()
			return
		}
		next := state.pending
		if next == nil {
			delete(a.routines, d.key)
			a.mu.Unlock()
			return
		}
		state.pending = nil
		d = *next
		a.mu.Unlock()
	}
}

func (a *App) current(d delivery) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	state := a.routines[d.key]
	return state != nil && state.latest == d.revision
}

func (a *App) deliver(d delivery) {
	if a.muted.Load() || (d.revision != 0 && !a.current(d)) {
		return
	}
	presentationCtx, cancel := context.WithTimeout(context.Background(), deliveryTimeout)
	out := d.present(presentationCtx)
	cancel()
	// A queued routine may have been superseded during its presentation. Once
	// the backend call starts, however, its effect is uncertain until return.
	if a.muted.Load() || (d.revision != 0 && !a.current(d)) {
		return
	}
	out.Category = d.category
	out.Key = d.key
	ctx, cancel := context.WithTimeout(context.Background(), deliveryTimeout)
	defer cancel()
	if _, err := a.sender.Notify(ctx, out); err != nil {
		a.log.Warn("desktop notification failed", "title", out.Title, "error", err)
	}
}

func (a *App) roomPresentation(convID string, build func(room string) dservice.Notification) func(context.Context) dservice.Notification {
	return func(ctx context.Context) dservice.Notification {
		room := ""
		if convID != "" {
			room = a.title(ctx, convID)
		}
		return build(room)
	}
}

func (a *App) title(ctx context.Context, convID string) string {
	info, err := a.rooms.Info(ctx, convID)
	if err != nil || strings.TrimSpace(info.Title) == "" {
		return "Untitled thread"
	}
	return oneLine(info.Title, 120)
}

func (a *App) replyNotification(ctx context.Context) dservice.Notification {
	snapshot := a.replies.snapshot(3)
	if snapshot.total <= 1 {
		room := "Untitled thread"
		if len(snapshot.ids) != 0 {
			room = a.title(ctx, snapshot.ids[0])
		}
		return dservice.Notification{Title: "Reply ready", Body: room, Urgency: dservice.UrgencyNormal}
	}

	lines := make([]string, 0, len(snapshot.ids)+2)
	for _, id := range snapshot.ids {
		line := a.title(ctx, id)
		if count := snapshot.counts[id]; count > 1 {
			line += fmt.Sprintf(" ×%d", count)
		}
		lines = append(lines, line)
	}
	if more := snapshot.rooms - len(snapshot.ids); more > 0 {
		lines = append(lines, fmt.Sprintf("+%d more rooms", more))
	}
	roomWord := "rooms"
	if snapshot.rooms == 1 {
		roomWord = "room"
	}
	lines = append(lines, fmt.Sprintf("%d replies across %d %s since startup", snapshot.total, snapshot.rooms, roomWord))
	return dservice.Notification{
		Title:   fmt.Sprintf("%d replies ready", snapshot.total),
		Body:    strings.Join(lines, "\n"),
		Urgency: dservice.UrgencyNormal,
	}
}

func (a *App) bossReportNotification() dservice.Notification {
	total, latest := a.bossReports.snapshot()
	body := ""
	if len(latest) != 0 {
		body = latest[0]
	}
	if total > 1 {
		body = fmt.Sprintf("%d routine reports since startup", total)
		if len(latest) != 0 && latest[0] != "" {
			body += "\n\nLatest: " + latest[0]
		}
	}
	return dservice.Notification{Title: "NusaBoss", Body: body, Urgency: dservice.UrgencyNormal}
}

func (a *App) automationNotification() dservice.Notification {
	snapshot := a.automations.snapshot()
	if snapshot.total <= 1 && len(snapshot.latest) != 0 {
		run := snapshot.latest[0]
		body := run.name
		if run.note != "" {
			body += "\n" + run.note
		}
		if run.status == enum.RunFailed {
			return dservice.Notification{Title: "Automation failed", Body: body, Urgency: dservice.UrgencyNormal}
		}
		return dservice.Notification{Title: "Automation finished", Body: body, Urgency: dservice.UrgencyNormal}
	}

	summary := fmt.Sprintf("%d automation runs since startup", snapshot.total)
	if snapshot.failed == 1 {
		summary += " · 1 failed"
	} else if snapshot.failed > 1 {
		summary += fmt.Sprintf(" · %d failed", snapshot.failed)
	}
	lines := []string{summary}
	for _, run := range snapshot.latest {
		status := "finished"
		if run.status == enum.RunFailed {
			status = "failed"
		}
		line := run.name + " " + status
		if run.note != "" {
			line += " — " + run.note
		}
		lines = append(lines, line)
	}
	if earlier := snapshot.total - len(snapshot.latest); earlier > 0 {
		lines = append(lines, fmt.Sprintf("+%d earlier runs", earlier))
	}
	return dservice.Notification{Title: "Automation runs", Body: strings.Join(lines, "\n"), Urgency: dservice.UrgencyNormal}
}

// TurnFinished notifies when a turn started from the web ends, whatever
// opened it — send, edit, or resume. Chat and automation turns report
// through their own paths; a stopped turn is the owner's own doing.
func (a *App) TurnFinished(convID, _ string, origin valueobject.TurnOrigin, external bool, err error, fact valueobject.TurnFact) {
	if external {
		return
	}
	// A machine turn the owner never asked for stays silent: a wake the
	// server raised so a room reads its completions — or an automation
	// firing on its schedule — is not a reply, and notifying for it is the
	// noise that makes an owner switch notifications off, taking the real
	// ones with them.
	// An event turn belongs to the resident assistant, which reports its
	// own results (Report) and keeps a quiet heartbeat silent.
	// An agent's own run is the exception: it is the result the agent
	// promised the owner, so it notifies like any reply.
	if origin.Kind == enum.TurnOriginAutomation || (origin.Kind.Machine() && origin.Kind != enum.TurnOriginAgent) {
		return
	}
	// A turn the owner did not ask for, in a room that is not owner-facing,
	// stays silent: a sidekick's handoff answer, the boss watch room's
	// turn. The lead learns about a
	// failed sidekick from the handoff result, not from a toast. Only an
	// owner-asked origin (web, channel) or a room the owner faces skips
	// the check; notifications.sidekick restores the old behaviour.
	if !a.ownerAsked(origin) && !fact.OwnerFacing() && !a.sidekickEnabled() {
		return
	}
	if err == nil {
		if fact.Channel != nil && fact.Channel.Silent() {
			return
		}
		a.send(enum.NotificationReplyReady, convID, func(ctx context.Context) dservice.Notification {
			return a.replyNotification(ctx)
		}, func() {
			a.replies.add(convID)
		})
		return
	}
	ae := apperror.As(err)
	if ae.StatusCode() == 408 && !ae.IsUpstream() {
		return
	}
	// A sender the owner no longer admits was turned away, as asked.
	if ae.Code() == appcontact.CodeSenderRefused {
		return
	}
	a.send(enum.NotificationTurnFailed, convID, a.roomPresentation(convID, func(room string) dservice.Notification {
		return dservice.Notification{Title: "Turn failed", Body: room + "\n" + oneLine(apperror.As(err).Error(), 200),
			Urgency: dservice.UrgencyNormal}
	}), nil)
}

// ownerAsked reports whether the turn's origin is the owner typing — the
// web UI or a linked chat. Every other origin a finished turn can carry is
// the harness asking on the owner's behalf.
func (a *App) ownerAsked(origin valueobject.TurnOrigin) bool {
	return origin.Kind == enum.TurnOriginWeb || origin.Kind == enum.TurnOriginChannel
}

// sidekickEnabled reports the owner's choice for role-room turns; no
// policy wired means the role rule is on and they stay silent.
func (a *App) sidekickEnabled() bool {
	return a.policy.SidekickOn != nil && a.policy.SidekickOn()
}

// TurnEvent notifies when an agent asks permission, in any thread — an
// unattended run waits on the answer, so the notification stays up until
// dismissed.
func (a *App) TurnEvent(convID string, ev event.TurnEvent) {
	if ev.Kind() != enum.TurnEventApproval {
		return
	}
	r := ev.Approval()
	what := r.Title()
	if what == "" {
		what = r.Action().String()
	}
	a.send(enum.NotificationApproval, r.ID(), a.roomPresentation(convID, func(room string) dservice.Notification {
		return dservice.Notification{Title: "Approval needed", Body: oneLine(what, 200) + "\n" + room,
			Urgency: dservice.UrgencyCritical}
	}), nil)
}

// AutomationRan notifies when an automation run completes or fails. A
// failing schedule fires often, so failure is normal urgency — it must
// not stack sticky notifications.
func (a *App) AutomationRan(name string, status enum.RunStatus, note string) {
	switch status {
	case enum.RunCompleted, enum.RunFailed:
		a.send(enum.NotificationAutomation, "", func(context.Context) dservice.Notification {
			return a.automationNotification()
		}, func() {
			a.automations.add(name, status, note)
		})
	}
}

// AutomationCheckBroke notifies once when an automation's pre-run check
// stops being able to look. It stands alone — it is not part of the run
// rollup.
func (a *App) AutomationCheckBroke(name, detail string) {
	a.send(enum.NotificationAutomation, "", func(context.Context) dservice.Notification {
		return dservice.Notification{Title: "Automation check stopped working",
			Body: oneLine(name+": "+detail, 200), Urgency: dservice.UrgencyNormal}
	}, nil)
}

// UpdateAvailable notifies once per release the update check newly sees.
func (a *App) UpdateAvailable(version string) {
	a.send(enum.NotificationUpdate, version, func(context.Context) dservice.Notification {
		return dservice.Notification{Title: "Update available", Body: a.app + " " + version + " is ready to install — open Settings → About",
			Urgency: dservice.UrgencyLow, Icon: "system-software-update"}
	}, nil)
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		s = string(r[:max-1]) + "…"
	}
	return s
}
