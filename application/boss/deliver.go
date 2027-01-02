package appboss

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The finished-turn hook decides in memory and enqueues here; this worker —
// one goroutine, started with Start and drained by Close — performs every
// repository and turn-start the decision implied, in the order the hook
// sealed. A delivery may lag; it cannot overtake another from the hook.
//
// deliverDrainBound is Close's own budget for the last drain — not the
// hub's turn grace: the worker gets its own bound there.
const (
	deliverDrainBound    = 5 * time.Second
	deliverQueueLogDepth = 64
)

// incidentWork is one Emit the hook already noted: the worker persists the
// note and delivers, exactly the tail of Emit the hook no longer runs.
type incidentWork struct {
	ev   valueobject.SystemEvent
	body string
}

// outcomeWork is a resident or watch room's finished event turn: the hook
// knows only the seal-time facts, so the worker re-reads the room for what
// the fact does not carry and reports through the same paths the hook ran.
type outcomeWork struct {
	convID string
	watch  bool
	origin valueobject.TurnOrigin
	err    error
	fact   valueobject.TurnFact
}

// deliverWork is one queued instruction. Exactly one field is set: an
// incident to note-and-deliver, an outcome to report, a resolve whose
// in-memory removal the worker persists, or a model to share. The nil/empty discriminator keeps
// the shapes honest.
type deliverWork struct {
	incident *incidentWork
	outcome  *outcomeWork
	resolve  string
	// shareModel lets the heartbeat take the model NusaBoss's turn ran on.
	shareModel bool
}

// noteIncident is the hook's whole share of Emit: note the sample in memory,
// and only when it is news — the first sample or an escalation — queue its
// delivery. Repeats update the incident and enqueue nothing.
func (a *App) noteIncident(ev valueobject.SystemEvent, body string) {
	if !a.note(ev) {
		return
	}
	a.enqueueDeliver(deliverWork{incident: &incidentWork{ev: ev, body: body}})
}

// enqueueDeliver is the hook's only write to the worker: append, signal,
// return. It never waits on the store — depth is logged, never dropped.
func (a *App) enqueueDeliver(w deliverWork) {
	a.deliverQMu.Lock()
	if a.deliverClosed {
		a.deliverQMu.Unlock()
		a.log.Warn("a finished-turn instruction arrived after NusaBoss closed; it is lost")
		return
	}
	a.deliverQ = append(a.deliverQ, w)
	depth := len(a.deliverQ)
	a.deliverQMu.Unlock()
	if depth == deliverQueueLogDepth {
		a.log.Warn("NusaBoss delivery queue is deep; the worker may be wedged", "pending", depth)
	}
	select {
	case a.deliverSig <- struct{}{}:
	default:
	}
}

// deliverDepth is the queued instruction count, for shutdown honesty.
func (a *App) deliverDepth() int {
	a.deliverQMu.Lock()
	defer a.deliverQMu.Unlock()
	return len(a.deliverQ)
}

// deliverWorker is the queue's single consumer. It exits on the start
// context's end or once Close has drained what was queued; Close waits on
// deliverDone within its own bound and drains the remainder itself when the
// worker is already gone.
func (a *App) deliverWorker(ctx context.Context) {
	defer close(a.deliverDone)
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.deliverSig:
		}
		a.drainDeliverQueue(ctx)
		a.deliverQMu.Lock()
		done := a.deliverClosed && len(a.deliverQ) == 0
		a.deliverQMu.Unlock()
		if done {
			return
		}
	}
}

// drainDeliverQueue runs every queued instruction FIFO. deliverDrain
// serializes it against Close's own drain, so the queue still has one
// consumer at a time; a dead context stops the pass and leaves the rest
// queued for Close.
func (a *App) drainDeliverQueue(ctx context.Context) {
	a.deliverDrain.Lock()
	defer a.deliverDrain.Unlock()
	for ctx.Err() == nil {
		a.deliverQMu.Lock()
		if len(a.deliverQ) == 0 {
			a.deliverQMu.Unlock()
			return
		}
		w := a.deliverQ[0]
		a.deliverQ = a.deliverQ[1:]
		a.deliverQMu.Unlock()
		a.runDeliverWork(ctx, w)
	}
}

func (a *App) runDeliverWork(ctx context.Context, w deliverWork) {
	switch {
	case w.incident != nil:
		a.deliverIncident(ctx, w.incident)
	case w.outcome != nil:
		a.eventOutcome(ctx, *w.outcome)
	case w.resolve != "":
		// The hook already removed the incident in memory; this persists
		// that resolution. A save snapshots current state, so an incident
		// re-noted since stays noted.
		a.save(ctx)
	case w.shareModel:
		a.shareModel(ctx)
	}
}

// deliverIncident is the worker half of Emit for an instruction the hook
// already noted: the same enabled gate, the save Emit would have done, then
// Deliver with every store read it always had.
func (a *App) deliverIncident(ctx context.Context, w *incidentWork) {
	if !a.refreshEnabled(ctx) {
		return
	}
	if !a.watching(w.ev.Source) {
		return
	}
	a.save(ctx)
	if _, err := a.Deliver(ctx, w.ev, w.body); err != nil {
		a.log.Warn("a failing streak was not delivered to NusaBoss", "key", w.ev.Key, "error", err)
	}
}

// eventOutcome is the resident/watch room's finished event turn, run where
// the store reads are allowed. The fact names the event line and carries the
// reply; the room is read only for what the fact does not hold — the line's
// timestamp for occurrence resolution, and the fallback scan for a turn whose
// fact never got that far.
func (a *App) eventOutcome(ctx context.Context, o outcomeWork) {
	failed := valueobject.NewSystemEvent(o.origin.Name, o.origin.Name, enum.EventRoutine, o.origin.Name+" event")
	conv, lerr := a.rooms.Load(ctx, o.convID)
	if lerr != nil {
		if o.err != nil {
			a.eventFailed(ctx, failed, "", o.err)
		}
		return
	}
	msgs := conv.Messages()
	if o.err != nil {
		ev, lineID := failed, ""
		if o.fact.EventLineID != "" {
			// The fact's line only: a later Load must not rename the event
			// the turn answered, and a line the room no longer shows is no
			// reason to report a different one.
			for _, m := range msgs {
				if m.ID() == o.fact.EventLineID {
					lineID = m.ID()
					if e := m.Event(); e.Set() {
						ev = e
					}
					break
				}
			}
		} else {
			// A fact that never reached its line keeps the hook's old read:
			// the room's last event message.
			for _, m := range slices.Backward(msgs) {
				if m.Role() != enum.RoleUser {
					continue
				}
				if e := m.Event(); e.Set() {
					ev, lineID = e, m.ID()
					break
				}
				if m.UserType() != enum.LLMUserTypeSystem {
					break
				}
			}
		}
		a.eventFailed(ctx, ev, lineID, o.err)
		return
	}
	a.eventSucceeded(ctx, o.convID)
	// TurnOrigin carries only the source, not the incident keys. The event
	// line's acceptance time is the turn start; occurrences last seen at or
	// before it are the ones this successful turn carried.
	started := time.Time{}
	if o.fact.EventLineID != "" {
		for _, m := range msgs {
			if m.ID() == o.fact.EventLineID {
				started = m.CreatedAt()
				break
			}
		}
	} else {
		for _, m := range slices.Backward(msgs) {
			if m.Role() == enum.RoleUser {
				if m.Event().Set() {
					started = m.CreatedAt()
				}
				break
			}
		}
	}
	if !started.IsZero() {
		a.resolveOccurrences(ctx, started)
	}
	// The reply and its urgency come from the fact — this turn's own answer,
	// not whatever the tail holds by delivery time. A fact that reached its
	// line and carries no reply is authoritative silence; only a fact that
	// never got that far falls back to the room's last reply, as the hook
	// read it.
	replyText, replyID := o.fact.ReplyText, o.fact.ReplyID
	urgent := enum.ParseEventSeverity(o.fact.EventSeverity) == enum.EventUrgent
	if o.fact.EventLineID == "" {
		replyText, replyID = "", ""
		var reply *entity.Message
		for i := len(msgs) - 1; i >= 0; i-- {
			m := msgs[i]
			if reply == nil && m.Role() == enum.RoleAssistant && strings.TrimSpace(m.Closing()) != "" {
				reply = &msgs[i]
				continue
			}
			if reply != nil && m.Role() == enum.RoleUser {
				if e := m.Event(); e.Set() {
					urgent = e.Severity == enum.EventUrgent
					break
				}
				if m.UserType() != enum.LLMUserTypeSystem && !m.Reminder() {
					break
				}
			}
		}
		if reply != nil {
			replyText, replyID = reply.Closing(), reply.ID()
		}
	}
	text := strings.TrimSpace(replyText)
	if text == "" {
		return
	}
	routine := valueobject.IsQuietReply(text)
	if o.watch {
		// A heartbeat's report reaches the owner as a copy in the resident
		// thread, marked with the run it came from; the watch room keeps
		// the original. A routine acknowledgement is copied too — flagged
		// so the transcript folds it and the model never replays it — but
		// only a finding alerts. A later owner turn in NusaBoss replays
		// this text.
		hb := valueobject.HeartbeatRef{Room: o.convID, Run: replyID, Routine: routine}
		bossID := a.ConversationID()
		if hb.Set() && bossID != "" {
			if m, merr := entity.NewMessage(enum.RoleAssistant, text); merr == nil {
				m.SetHeartbeat(hb)
				if _, err := a.rooms.AppendMessage(ctx, bossID, m); err != nil {
					a.log.Warn("a heartbeat report could not be copied into the NusaBoss thread", "error", err)
				} else {
					a.runner.RoomChanged(bossID)
				}
			}
		}
		if routine {
			return
		}
		if a.alerts != nil {
			a.alerts.Report(bossID, firstLine(text), urgent)
		}
		return
	}
	if routine {
		return
	}
	if a.alerts != nil {
		a.alerts.Report(o.convID, firstLine(text), urgent)
	}
}
