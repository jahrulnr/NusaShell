package appmemory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ErrMaintenanceRunning refuses a second pass while one runs: the
// scheduler's check and the owner's Run now share the one slot.
var ErrMaintenanceRunning = errors.New("the memory pass is already running")

// MaintenanceView is the nightly pass as the owner reads it.
type MaintenanceView struct {
	At            string // "off" or HH:MM
	LastRunAt     time.Time
	LastRunStatus enum.MaintenanceStatus
	LastRunError  string
	NextRunAt     time.Time // zero when at is off
}

// maintenancePendingMax bounds one pass's read of unrated replies.
const maintenancePendingMax = 200

func (a *App) maintainSetting() string { return a.maintainAt() }

// maintainSchedule reads the setting into its daily time; "off" answers
// on=false.
func (a *App) maintainSchedule() (valueobject.DailyTime, bool, error) {
	return valueobject.ParseMaintainAt(a.maintainSetting())
}

func (a *App) maintenanceState(ctx context.Context) (*aggregate.MemoryMaintenance, error) {
	if a.maintenance == nil {
		return nil, errors.New("memory maintenance is not wired")
	}
	return a.maintenance.Load(ctx)
}

// MaintenanceDue reports whether the scheduler should run the pass now:
// maintain.at is on, the aggregate says Due, memory is on.
func (a *App) MaintenanceDue(ctx context.Context, now time.Time) (bool, error) {
	at, on, err := a.maintainSchedule()
	if err != nil {
		return false, err
	}
	if !on || !a.enabled() {
		return false, nil
	}
	m, err := a.maintenanceState(ctx)
	if err != nil {
		return false, err
	}
	return m.Due(now, at), nil
}

// Maintenance answers the pass's state for the status route.
func (a *App) Maintenance(ctx context.Context, now time.Time) (MaintenanceView, error) {
	m, err := a.maintenanceState(ctx)
	if err != nil {
		return MaintenanceView{}, err
	}
	at, on, err := a.maintainSchedule()
	if err != nil {
		return MaintenanceView{}, err
	}
	v := MaintenanceView{
		At:            a.maintainSetting(),
		LastRunAt:     m.LastOKAt(),
		LastRunStatus: m.Status(),
		LastRunError:  m.LastError(),
	}
	if on {
		v.NextRunAt = m.NextRun(now, at)
	}
	return v, nil
}

// RunMaintenance runs the nightly pass now. It returns
// ErrMaintenanceRunning when a pass is running. It holds a try-lock for
// the pass's whole length, so the scheduler and the owner's Run now
// cannot overlap.
func (a *App) RunMaintenance(ctx context.Context, now time.Time) error {
	if !a.maintMu.TryLock() {
		return ErrMaintenanceRunning
	}
	defer a.maintMu.Unlock()
	return a.maintenancePass(ctx, now)
}

// StartMaintenance runs the pass in the background on ctx — the server's
// lifecycle context, so a client disconnect cannot cancel an accepted
// pass. It answers ErrMaintenanceRunning when one is already running.
func (a *App) StartMaintenance(ctx context.Context, now time.Time) error {
	if !a.maintMu.TryLock() {
		return ErrMaintenanceRunning
	}
	go func() {
		defer a.maintMu.Unlock()
		if err := a.maintenancePass(ctx, now); err != nil {
			a.log.Warn("memory maintenance pass failed", "error", err)
		}
	}()
	return nil
}

// maintenancePass is the pass itself: record the attempt first so a
// crash mid-pass still counts the day, then finish with the outcome. A
// pass failure is recorded on the state row, not returned.
func (a *App) maintenancePass(ctx context.Context, now time.Time) error {
	m, err := a.maintenanceState(ctx)
	if err != nil {
		return err
	}
	// The window the short-memory step reads starts at the last ok this
	// pass found — read before Attempt and Finish can move it.
	lastOK := m.LastOKAt()
	m.Attempt(now)
	if err := a.maintenance.Save(ctx, m); err != nil {
		return err
	}
	a.genMu.Lock()
	generate := a.generate
	a.genMu.Unlock()
	status, stored := enum.MaintenanceSkipped, 0
	var passErr error
	switch {
	case !a.enabled():
		// Memory is off: nothing to read or suggest.
	case generate == nil:
		// No utility model is assigned.
	default:
		status = enum.MaintenanceOK
		stored, passErr = a.feedbackStep(ctx, now, generate)
		if err := a.shortStep(ctx, now, lastOK, generate); err != nil && passErr == nil {
			passErr = err
		}
		learned, err := a.learnStep(ctx, now, lastOK, generate)
		stored += learned
		if err != nil && passErr == nil {
			passErr = err
		}
		if passErr != nil {
			status = enum.MaintenanceFailed
		}
	}
	m.Finish(now, status, passErr)
	if err := a.maintenance.Save(ctx, m); err != nil {
		return err
	}
	if passErr != nil {
		a.log.Info("memory maintenance pass", "status", status.String(), "suggestions", stored, "error", passErr)
	} else {
		a.log.Info("memory maintenance pass", "status", status.String(), "suggestions", stored)
	}
	return nil
}

// feedbackStep reads the owner's rated replies and asks the utility model
// for memory suggestions, once per thread. A thread's failure is
// remembered as the first error and the next thread still runs; the
// pending rows of a failed thread stay for the next pass.
func (a *App) feedbackStep(ctx context.Context, now time.Time, generate Generator) (int, error) {
	if a.consolidation() != "suggest" || a.feedbacks == nil || a.proposals == nil {
		return 0, nil
	}
	rows, err := a.feedbacks.Pending(ctx, maintenancePendingMax)
	if err != nil {
		return 0, err
	}
	// Group by thread, keeping the order of each group's first row —
	// Pending answers oldest first.
	var order []string
	groups := map[string][]drepo.MessageFeedbackRow{}
	for _, row := range rows {
		id := row.Key.ConversationID
		if _, ok := groups[id]; !ok {
			order = append(order, id)
		}
		groups[id] = append(groups[id], row)
	}
	stored := 0
	var firstErr error
	for _, convID := range order {
		n, err := a.feedbackGroup(ctx, convID, groups[convID], now, generate, &firstErr)
		stored += n
		if err != nil {
			return stored, err
		}
	}
	return stored, firstErr
}

// feedbackGroup runs the pass for one thread's ratings. A thread kept out
// of memory has its rows marked processed unread; any other place failure
// fails the pass. Model and parse failures stay pending and are remembered
// through firstErr.
func (a *App) feedbackGroup(ctx context.Context, convID string, rows []drepo.MessageFeedbackRow, now time.Time, generate Generator, firstErr *error) (int, error) {
	p, err := a.place(ctx, convID)
	if err == errThreadOff {
		return 0, a.markRows(ctx, rows, now)
	}
	if err != nil {
		return 0, err
	}
	// A room in a local-models-only project is read and marked, never
	// sent to the model: its suggestions would surface in every thread's
	// memory review (ADR-0021 point 5).
	if p.localOnly {
		return 0, a.markRows(ctx, rows, now)
	}
	msgs, err := a.rooms.LoadAt(ctx, convID, 0, 0)
	if err != nil {
		return 0, a.groupError(firstErr, err)
	}
	// Index the history once: message id → position, and the nearest
	// earlier message a sender wrote before each position — the owner, a
	// contact, or an automation. It is context only; the owner's reason is
	// the evidence.
	byID := make(map[string]int, len(msgs))
	nearestInput := make([]int, len(msgs))
	lastInput := -1
	for i, m := range msgs {
		byID[m.ID()] = i
		if m.Role() == enum.RoleUser && m.UserType().OwnerSide() {
			lastInput = i
		}
		nearestInput[i] = lastInput
	}
	// A rating whose reply left the history is done: mark it, send nothing.
	var sendable, gone []drepo.MessageFeedbackRow
	for _, row := range rows {
		if _, ok := byID[row.Key.MessageID]; ok {
			sendable = append(sendable, row)
		} else {
			gone = append(gone, row)
		}
	}
	if err := a.markRows(ctx, gone, now); err != nil {
		return 0, err
	}
	if len(sendable) == 0 {
		return 0, nil
	}
	index, err := a.suggestionIndex(ctx, p)
	if err != nil {
		return 0, a.groupError(firstErr, err)
	}
	var in strings.Builder
	in.WriteString("<memory_index>\n" + index + "\n</memory_index>\n\n<feedback>\n")
	// owners is the evidence the suggestions quote: the owner's reason,
	// keyed by reply id. The prompt shows the scrubbed copy.
	owners := make(map[string]string, len(sendable))
	for i, row := range sendable {
		msg := msgs[byID[row.Key.MessageID]]
		owners[row.Key.MessageID] = row.Feedback.Reason()
		inputText := ""
		if oi := nearestInput[byID[row.Key.MessageID]]; oi >= 0 {
			inputText = a.scrub(clipRunes(msgs[oi].Content(), consolidateContextMax))
		}
		if i > 0 {
			in.WriteString("\n")
		}
		fmt.Fprintf(&in, "[reply #%s %s]\n%s\n[context] message: %s\n[context] reply: %s\n",
			row.Key.MessageID, row.Feedback.Verdict().String(), a.scrub(strings.TrimSpace(row.Feedback.Reason())),
			inputText, a.scrub(clipRunes(msg.Content(), consolidateContextMax)))
	}
	in.WriteString("</feedback>\n")

	answer, err := generate(ctx, appconversation.TextCall{Task: enum.TextTaskMemory, Variant: "feedback", ConversationID: convID, User: in.String()})
	raw := answer.Text
	if err != nil {
		return 0, a.groupError(firstErr, err)
	}
	var reply struct {
		Ops []suggestion `json:"ops"`
	}
	text := strings.TrimSpace(raw)
	if i, j := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}'); i >= 0 && j > i {
		text = text[i : j+1] // past a code fence or a sentence the model added
	}
	if err := json.Unmarshal([]byte(text), &reply); err != nil {
		return 0, a.groupError(firstErr, apperror.New(502, "the utility model answered no suggestions document", err))
	}
	if len(reply.Ops) > consolidateOpsMax {
		a.log.Info("memory: dropped suggestions past the limit", "conversation", convID, "dropped", len(reply.Ops)-consolidateOpsMax)
		reply.Ops = reply.Ops[:consolidateOpsMax]
	}
	stored := 0
	for _, s := range reply.Ops {
		prop, why := a.suggest(ctx, p, owners, s)
		if prop == nil {
			a.log.Debug("memory: suggestion skipped", "conversation", convID, "op", s.Op, "name", s.Name, "why", why)
			continue
		}
		if err := a.proposals.Add(ctx, prop); err != nil {
			a.log.Warn("memory: could not store a suggestion", "conversation", convID, "err", err)
			continue
		}
		stored++
	}
	// The model answered, so the group's ratings are read — refused ops
	// do not send them back.
	return stored, a.markRows(ctx, sendable, now)
}

func (a *App) markRows(ctx context.Context, rows []drepo.MessageFeedbackRow, now time.Time) error {
	if len(rows) == 0 || a.feedbacks == nil {
		return nil
	}
	keys := make([]drepo.MessageFeedbackKey, len(rows))
	for i, row := range rows {
		keys[i] = row.Key
	}
	return a.feedbacks.MarkProcessed(ctx, keys, now)
}

// groupError records the group's first failure and answers nil: the
// group's rows stay pending and the next thread still runs.
func (a *App) groupError(firstErr *error, err error) error {
	if *firstErr == nil {
		*firstErr = err
	}
	return nil
}
