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

	mu       sync.Mutex
	routines map[string]*routineState
}

type routineState struct {
	latest  uint64
	running bool
	pending *delivery
}

type delivery struct {
	convID   string
	category dservice.NotificationCategory
	key      string
	revision uint64
	build    func(room string) dservice.Notification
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

// Status is the notification state for the settings page.
type Status struct {
	Enabled   bool   `json:"enabled"`
	Available bool   `json:"available"`
	Backend   string `json:"backend"`
	Reason    string `json:"reason,omitempty"`
}

// Status reports whether notifications are on and can be shown here.
func (a *App) Status() Status {
	return Status{Enabled: a.enabled(), Available: a.sender.Available(), Backend: a.sender.Name(), Reason: a.sender.Reason()}
}

// Test shows a sample notification, whatever the setting says.
func (a *App) Test(ctx context.Context) error {
	if a.muted.Load() || !a.sender.Available() {
		return apperror.New(409, "desktop notifications are not available here: "+a.sender.Reason(), nil)
	}
	n := dservice.Notification{Title: a.app, Body: "Desktop notifications are working."}
	n.Category = dservice.CategoryTest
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

// Report tells the owner the resident assistant has something to say: a
// result of a heartbeat or a system event that was not quiet. An urgent
// event's report is critical and protected.
func (a *App) Report(convID, body string, urgent bool) {
	category := dservice.CategoryBossReport
	if urgent {
		category = dservice.CategoryBossUrgent
	}
	a.send(convID, category, "", func(room string) dservice.Notification {
		urgency := dservice.UrgencyNormal
		if urgent {
			urgency = dservice.UrgencyCritical
		}
		return dservice.Notification{Title: "NusaBoss", Body: body, Urgency: urgency}
	})
}

// send classifies and admits one delivery before any title lookup or backend
// work. Routine revisions share a per-key ordered lane; every standalone
// delivery starts independently.
func (a *App) send(convID string, category dservice.NotificationCategory, source string, build func(room string) dservice.Notification) {
	if a.muted.Load() || !a.sender.Available() || !a.enabled() {
		return
	}

	// Sequence allocation and routine admission share this lock so concurrent
	// callers cannot install an older revision after a newer one.
	deliverySequence.Lock()
	deliverySequence.next++
	seq := deliverySequence.next
	key := notificationKey(category, source, seq)
	d := delivery{convID: convID, category: category, key: key, build: build}
	if category.Replaceable() {
		a.mu.Lock()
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

func notificationKey(category dservice.NotificationCategory, source string, seq uint64) string {
	if category == dservice.CategoryReplyReady {
		return "reply-ready:" + source
	}
	identity := fmt.Sprintf("%s:%d", processEpoch, seq)
	switch category {
	case dservice.CategoryApproval:
		return "approval:" + source + ":" + identity
	case dservice.CategoryTurnFailed:
		return "turn-failed:" + source + ":" + identity
	case dservice.CategoryAutomation:
		return "automation:" + identity
	case dservice.CategoryUpdate:
		return "update:" + source + ":" + identity
	case dservice.CategoryBossReport:
		return "boss-report:" + identity
	case dservice.CategoryBossUrgent:
		return "boss-urgent:" + identity
	case dservice.CategoryTest:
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
	room := ""
	if d.convID != "" {
		titleCtx, cancel := context.WithTimeout(context.Background(), deliveryTimeout)
		room = a.title(titleCtx, d.convID)
		cancel()
	}
	// A queued routine may have been superseded during its title lookup. Once
	// the backend call starts, however, its effect is uncertain until return.
	if a.muted.Load() || (d.revision != 0 && !a.current(d)) {
		return
	}
	out := d.build(room)
	out.Category = d.category
	out.Key = d.key
	ctx, cancel := context.WithTimeout(context.Background(), deliveryTimeout)
	defer cancel()
	if _, err := a.sender.Notify(ctx, out); err != nil {
		a.log.Warn("desktop notification failed", "title", out.Title, "error", err)
	}
}

func (a *App) title(ctx context.Context, convID string) string {
	info, err := a.rooms.Info(ctx, convID)
	if err != nil || strings.TrimSpace(info.Title) == "" {
		return "Untitled thread"
	}
	return oneLine(info.Title, 120)
}

// TurnFinished notifies when a turn started from the web ends, whatever
// opened it — send, edit, or resume. Chat and automation turns report
// through their own paths; a stopped turn is the owner's own doing.
func (a *App) TurnFinished(convID, _ string, origin valueobject.TurnOrigin, external bool, err error, _ valueobject.TurnFact) {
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
	if origin.Kind == enum.TurnOriginCompletion || origin.Kind == enum.TurnOriginAutomation || origin.Kind == enum.TurnOriginEvent || origin.Kind == enum.TurnOriginContinue {
		return
	}
	if err == nil {
		a.send(convID, dservice.CategoryReplyReady, convID, func(room string) dservice.Notification {
			return dservice.Notification{Title: "Reply ready", Body: room, Urgency: dservice.UrgencyNormal}
		})
		return
	}
	if apperror.As(err).StatusCode() == 408 {
		return
	}
	a.send(convID, dservice.CategoryTurnFailed, convID, func(room string) dservice.Notification {
		return dservice.Notification{Title: "Turn failed", Body: room + "\n" + oneLine(apperror.As(err).Error(), 200),
			Urgency: dservice.UrgencyNormal}
	})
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
	a.send(convID, dservice.CategoryApproval, r.ID(), func(room string) dservice.Notification {
		return dservice.Notification{Title: "Approval needed", Body: oneLine(what, 200) + "\n" + room,
			Urgency: dservice.UrgencyCritical}
	})
}

// AutomationRan notifies when an automation run completes or fails. A
// failing schedule fires often, so failure is normal urgency — it must
// not stack sticky notifications.
func (a *App) AutomationRan(name string, status enum.RunStatus, note string) {
	switch status {
	case enum.RunCompleted:
		a.send("", dservice.CategoryAutomation, "", func(string) dservice.Notification {
			body := name
			if note != "" {
				body += "\n" + oneLine(note, 200)
			}
			return dservice.Notification{Title: "Automation finished", Body: body, Urgency: dservice.UrgencyNormal}
		})
	case enum.RunFailed:
		a.send("", dservice.CategoryAutomation, "", func(string) dservice.Notification {
			return dservice.Notification{Title: "Automation failed", Body: name + "\n" + oneLine(note, 200),
				Urgency: dservice.UrgencyNormal}
		})
	}
}

// UpdateAvailable notifies once per release the update check newly sees.
func (a *App) UpdateAvailable(version string) {
	a.send("", dservice.CategoryUpdate, version, func(string) dservice.Notification {
		return dservice.Notification{Title: "Update available", Body: a.app + " " + version + " is ready to install — open Settings → About",
			Urgency: dservice.UrgencyLow, Icon: "system-software-update"}
	})
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		s = string(r[:max-1]) + "…"
	}
	return s
}
