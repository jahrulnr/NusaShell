// Package appboss runs NusaBoss, the installation's resident assistant: one
// permanent room with its own workspace, a heartbeat that wakes it on a
// schedule, system events that reach it by turn, steer, or follow-up, and
// the delivery of what it reports to the owner's linked chats.
//
// NusaBoss gets no tools of its own. What differs is its lifecycle, its role
// prompt, and the typed events the harness hands it.
package appboss

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Title and Label name the resident room when it is created.
const (
	Title = "NusaBoss"
	Label = "nusaboss"
)

// Rooms is the conversation store the resident room lives in.
type Rooms interface {
	List(ctx context.Context) ([]drepo.ConversationInfo, error)
	Info(ctx context.Context, convID string) (drepo.ConversationInfo, error)
	Load(ctx context.Context, convID string) (*aggregate.Conversation, error)
	Save(ctx context.Context, conv *aggregate.Conversation) error
}

// Inbox is the room's input side: the accept-then-deliver path a relay uses.
type Inbox interface {
	AcceptEvent(ctx context.Context, convID, body string, ev valueobject.SystemEvent) (*entity.Message, error)
	SteerInput(ctx context.Context, convID string, in valueobject.UserInput) (bool, *entity.Message, error)
	Enqueue(ctx context.Context, convID, providerID, modelID, text string, attachments []valueobject.Attachment, opts appjob.SendOptions) (int, error)
	QueueDepth(convID string) int
	TurnActive(convID string) bool
}

// Runner opens a turn every web tab can watch, and says whether one runs.
type Runner interface {
	Run(ctx context.Context, convID, providerID, modelID, content string, attachments []valueobject.Attachment, opts appjob.SendOptions, observe event.TurnEventHandler) (string, appconversation.SendResult, error)
	Busy(convID string) bool
}

// Chats are the owner's linked chats: where a report goes when the resident
// room has any.
type Chats interface {
	ListByConversation(ctx context.Context, conversationID string) ([]aggregate.ChannelLink, error)
}

// Sender writes text to a chat; Available says whether the chat's channel
// runs now, so an attempt that cannot reach anyone is never made.
type Sender interface {
	Available(channel string) bool
	Send(ctx context.Context, chat valueobject.ChatRef, text string) error
}

// Alerts tells the owner on the desktop.
type Alerts interface {
	Report(convID, body string, urgent bool)
}

// Delivery retry policy: the initial attempt, then these waits, inside the
// record's maximum age. Only an attempt that provably sent nothing retries.
var retryDelays = []time.Duration{30 * time.Second, 60 * time.Second, 5 * time.Minute}

const deliveryMaxAge = 10 * time.Minute

// incidentStale closes an incident no sample has refreshed for this long: a
// producer that stopped reporting a condition is taken to have seen it clear.
const incidentStale = time.Hour

// Disk thresholds: below either one, the data directory is about to stop
// accepting writes — an urgent event. It resolves once free space is back
// above twice the threshold, so a value hovering at the edge does not
// alert on every sample.
const (
	diskUrgentBytes   = 1 << 30
	diskUrgentPercent = 2.0
)

// Delivery states.
const (
	DeliveryPending = "pending"
	DeliverySent    = "sent"
	DeliveryFailed  = "failed"
	DeliveryUnknown = "unknown"
)

// Heartbeat outcomes.
const (
	HeartbeatRan     = "ran"
	HeartbeatSkipped = "skipped_busy"
	HeartbeatFailed  = "failed"
)

// Delivery is one report's trip to one chat.
type Delivery struct {
	MessageID string    `json:"messageId"`
	Chat      string    `json:"chat"`
	Channel   string    `json:"channel"`
	State     string    `json:"state"`
	Attempts  int       `json:"attempts"`
	Reason    string    `json:"reason,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	NextAt    time.Time `json:"nextAt,omitzero"`

	chat valueobject.ChatRef
	text string
}

// Incident is an open condition a source reported, keyed so repeated samples
// update it instead of alerting again.
type Incident struct {
	Key      string             `json:"key"`
	Source   string             `json:"source"`
	Severity enum.EventSeverity `json:"severity"`
	Title    string             `json:"title"`
	Since    time.Time          `json:"since"`
	LastSeen time.Time          `json:"lastSeen"`
}

// Status is what the web shows about NusaBoss.
type Status struct {
	ConversationID string `json:"conversationId"`
	Workspace      string `json:"workspace"`
	// WorkspaceError says why the configured workspace could not be bound.
	WorkspaceError string     `json:"workspaceError,omitempty"`
	Heartbeat      Heartbeat  `json:"heartbeat"`
	Incidents      []Incident `json:"incidents"`
	Deliveries     []Delivery `json:"deliveries"`
}

// Heartbeat is the schedule's state.
type Heartbeat struct {
	On          bool      `json:"on"`
	Interval    string    `json:"interval"`
	LastAt      time.Time `json:"lastAt,omitzero"`
	LastOutcome string    `json:"lastOutcome,omitempty"`
	LastError   string    `json:"lastError,omitempty"`
	NextAt      time.Time `json:"nextAt,omitzero"`
}

// App is the NusaBoss use case.
type App struct {
	rooms    Rooms
	inbox    Inbox
	runner   Runner
	chats    Chats
	sender   Sender
	alerts   Alerts
	settings func() (config.BossConfig, error)
	route    func() Route
	dataDir  string
	log      *slog.Logger
	now      func() time.Time
	tick     time.Duration

	mu         sync.Mutex
	convID     string
	wsError    string
	beat       Heartbeat
	interval   time.Duration
	incidents  map[string]*Incident
	deliveries []*Delivery
}

// Route is a runtime binding: an agent, or a provider and model.
type Route struct {
	Agent, Provider, Model string
}

// Deps wires the app.
type Deps struct {
	Rooms    Rooms
	Inbox    Inbox
	Runner   Runner
	Chats    Chats
	Sender   Sender
	Alerts   Alerts
	Settings func() (config.BossConfig, error)
	// Route is the owner's default for new threads (models.threads). An
	// event turn on a room nobody bound yet runs on it, and binds it.
	Route func() Route
	// DataDir is the storage directory the disk probe watches.
	DataDir string
	Log     *slog.Logger
}

// New wires the use case; Start runs it.
func New(d Deps) *App {
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	return &App{rooms: d.Rooms, inbox: d.Inbox, runner: d.Runner, chats: d.Chats, sender: d.Sender, alerts: d.Alerts,
		settings: d.Settings, route: d.Route, dataDir: d.DataDir, log: log.With("component", "boss"), now: time.Now, tick: time.Minute,
		incidents: map[string]*Incident{}}
}

// ConversationID is the resident room's id, "" before Ensure ran.
func (a *App) ConversationID() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.convID
}

// Ensure finds the resident room or creates it — there is exactly one — and
// binds it to the configured workspace. It runs at start, before anything can
// address the room.
func (a *App) Ensure(ctx context.Context) (string, error) {
	infos, err := a.rooms.List(ctx)
	if err != nil {
		return "", err
	}
	var residents []drepo.ConversationInfo
	for _, info := range infos {
		if info.Resident {
			residents = append(residents, info)
		}
	}
	id := ""
	if len(residents) > 0 {
		// One is the invariant. Should a copy ever exist, the oldest stays
		// resident and the rest become ordinary rooms the owner can delete.
		sort.Slice(residents, func(i, j int) bool { return residents[i].CreatedAt.Before(residents[j].CreatedAt) })
		id = residents[0].ID
		for _, extra := range residents[1:] {
			conv, err := a.rooms.Load(ctx, extra.ID)
			if err != nil {
				return "", err
			}
			conv.SetResident(false)
			if err := a.rooms.Save(ctx, conv); err != nil {
				return "", err
			}
			a.log.Warn("a second resident room was demoted", "conversation", extra.ID)
		}
	} else {
		conv, err := aggregate.NewConversation("")
		if err != nil {
			return "", err
		}
		conv.SetResident(true)
		conv.SetTitle(Title)
		conv.SetPinned(true)
		taken := slices.ContainsFunc(infos, func(i drepo.ConversationInfo) bool { return i.Label == Label })
		if !taken {
			if err := conv.SetLabel(Label); err != nil {
				return "", err
			}
		}
		if dir, err := a.workspace(); err == nil {
			conv.SetWorkspace(dir)
		}
		if err := a.rooms.Save(ctx, conv); err != nil {
			return "", fmt.Errorf("create the resident room: %w", err)
		}
		id = conv.ID()
		a.log.Info("created the resident room", "conversation", id)
	}
	a.mu.Lock()
	a.convID = id
	a.mu.Unlock()
	a.syncWorkspace(ctx)
	return id, nil
}

// workspace resolves the configured workspace and makes sure the folder
// exists, so a turn can bind it.
func (a *App) workspace() (string, error) {
	cfg, err := a.settings()
	if err != nil {
		return "", err
	}
	dir, err := cfg.WorkspaceDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create the NusaBoss workspace: %w", err)
	}
	return dir, nil
}

// syncWorkspace rebinds the room when the owner changed its workspace in
// Settings. It only writes while the room is idle: a running turn keeps the
// folder it started in, and the next idle tick moves it.
func (a *App) syncWorkspace(ctx context.Context) {
	id := a.ConversationID()
	if id == "" {
		return
	}
	dir, err := a.workspace()
	a.mu.Lock()
	a.wsError = ""
	if err != nil {
		a.wsError = err.Error()
	}
	a.mu.Unlock()
	if err != nil {
		return
	}
	info, err := a.rooms.Info(ctx, id)
	if err != nil || info.Workspace == dir || a.busy(id) {
		return
	}
	conv, err := a.rooms.Load(ctx, id)
	if err != nil {
		return
	}
	conv.SetWorkspace(dir)
	if err := a.rooms.Save(ctx, conv); err != nil {
		a.log.Warn("could not rebind the NusaBoss workspace", "error", err)
	}
}

// busy reports whether NusaBoss is working: a turn runs, or one waits.
func (a *App) busy(id string) bool {
	return a.runner.Busy(id) || a.inbox.TurnActive(id) || a.inbox.QueueDepth(id) > 0
}

// Start runs the loop until ctx ends: every tick it rebinds the workspace,
// samples the disk, and fires the heartbeat when it is due.
func (a *App) Start(ctx context.Context) {
	go func() {
		t := time.NewTicker(a.tick)
		defer t.Stop()
		for {
			a.step(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

func (a *App) step(ctx context.Context) {
	a.syncWorkspace(ctx)
	a.probeDisk(ctx)
	a.retryDeliveries(ctx)
	cfg, err := a.settings()
	if err != nil {
		return
	}
	now := a.now()
	interval := time.Duration(cfg.HeartbeatInterval)
	a.mu.Lock()
	a.beat.On = cfg.HeartbeatOn()
	a.beat.Interval = interval.String()
	if !a.beat.On {
		a.beat.NextAt = time.Time{}
		a.mu.Unlock()
		return
	}
	if a.beat.NextAt.IsZero() || interval != a.interval {
		// The first tick after start (or after a new interval) is one full
		// interval away — a restart is not a reason to wake the assistant.
		from := a.beat.LastAt
		if from.IsZero() {
			from = now
		}
		a.beat.NextAt = from.Add(interval)
		a.interval = interval
	}
	due := !now.Before(a.beat.NextAt)
	if due {
		a.beat.NextAt = now.Add(interval)
	}
	a.mu.Unlock()
	if due {
		_, _ = a.Heartbeat(ctx)
	}
}

// Heartbeat delivers one heartbeat tick now. A tick due while NusaBoss works
// is dropped, never queued: the next one comes a full interval later.
func (a *App) Heartbeat(ctx context.Context) (string, error) {
	ev := valueobject.NewSystemEvent("heartbeat", valueobject.EventSourceHeartbeat, enum.EventRoutine, "Scheduled heartbeat check")
	delivery, err := a.Deliver(ctx, ev, a.heartbeatBody())
	outcome := HeartbeatRan
	switch {
	case err != nil:
		outcome = HeartbeatFailed
	case delivery == "dropped":
		outcome = HeartbeatSkipped
	}
	a.mu.Lock()
	a.beat.LastAt = a.now()
	a.beat.LastOutcome = outcome
	a.beat.LastError = ""
	if err != nil {
		a.beat.LastError = err.Error()
	}
	a.mu.Unlock()
	if err != nil {
		a.log.Warn("heartbeat failed", "error", err)
	}
	return delivery, err
}

// heartbeatBody is the harness's snapshot for one heartbeat: the facts it can
// read cheaply, so the assistant starts from evidence rather than a guess.
func (a *App) heartbeatBody() string {
	var b strings.Builder
	now := a.now()
	b.WriteString("Scheduled heartbeat at " + now.Format(time.RFC3339) + ". Check the installation as your role describes. Reply exactly " + valueobject.QuietReply + " if nothing needs the owner.\n")
	a.mu.Lock()
	last := a.beat.LastAt
	incidents := a.openIncidentsLocked()
	a.mu.Unlock()
	if !last.IsZero() {
		b.WriteString("\nPrevious heartbeat: " + last.Format(time.RFC3339) + "\n")
	}
	if free, total, err := diskSpace(a.dataDir); err == nil && total > 0 {
		fmt.Fprintf(&b, "\nNusaShell data directory %s: %s free of %s (%.1f%%)\n", a.dataDir, humanBytes(free), humanBytes(total), 100*float64(free)/float64(total))
	}
	if len(incidents) > 0 {
		b.WriteString("\nOpen incidents:\n")
		for _, in := range incidents {
			fmt.Fprintf(&b, "- [%s] %s (%s) since %s\n", in.Severity, in.Title, in.Key, in.Since.Format(time.RFC3339))
		}
	}
	if infos, err := a.rooms.List(context.Background()); err == nil {
		var busy []string
		for _, info := range infos {
			if info.Resident || !a.runner.Busy(info.ID) {
				continue
			}
			name := info.Title
			if info.Label != "" {
				name = "@" + info.Label + " " + name
			}
			busy = append(busy, fmt.Sprintf("- %s (%s), last update %s", name, info.ID, info.UpdatedAt.Format(time.RFC3339)))
		}
		if len(busy) > 0 {
			b.WriteString("\nThreads with a running turn:\n" + strings.Join(busy, "\n") + "\n")
		}
	}
	return b.String()
}

// Deliver hands a system event to NusaBoss and answers how it travelled:
//
//   - idle: the event line is written and a turn starts on it ("turn");
//   - busy, heartbeat: the tick is dropped ("dropped");
//   - busy, urgent: it steers the running turn at its next safe point
//     ("steer"); an agent runtime, which takes no input mid-prompt, reads it
//     as the prompt after the one in flight ("after_prompt") — the line is
//     the same either way;
//     when no live turn takes it, it waits as the next turn ("queued");
//   - busy, routine: it waits as the next turn ("queued").
func (a *App) Deliver(ctx context.Context, ev valueobject.SystemEvent, body string) (string, error) {
	id := a.ConversationID()
	if id == "" {
		return "", apperror.New(503, "NusaBoss is not ready", nil)
	}
	if !ev.Set() {
		return "", apperror.New(400, "an event needs a source", nil)
	}
	body = strings.TrimSpace(body)
	if body == "" {
		body = ev.Title
	}
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: ev.Source}
	// A room nobody bound yet — the owner has not talked to NusaBoss — runs
	// on the owner's default for new threads, and keeps it.
	var rt Route
	info, infoErr := a.rooms.Info(ctx, id)
	if infoErr == nil && info.Kind().UsesProviderRoute() && info.ProviderID == "" && a.route != nil {
		rt = a.route()
	}
	if rt.Agent == "" && rt.Provider == "" && !a.boundOrDefault(ctx, id) {
		return "", apperror.New(409, "NusaBoss has no model yet — pick one in its thread or set a default for new threads", nil)
	}
	if !a.busy(id) {
		a.syncWorkspace(ctx)
		record, err := a.inbox.AcceptEvent(ctx, id, body, ev)
		if err != nil {
			return "", err
		}
		go func() {
			_, _, err := a.runner.Run(context.WithoutCancel(ctx), id, rt.Provider, rt.Model, body, nil,
				appjob.SendOptions{Origin: origin, AcceptedRecord: record, Agent: rt.Agent}, nil)
			if err != nil {
				a.log.Info("event turn ended with an error", "source", ev.Source, "error", err)
			}
		}()
		return "turn", nil
	}
	if ev.Source == valueobject.EventSourceHeartbeat {
		return "dropped", nil
	}
	var record *entity.Message
	if ev.Severity == enum.EventUrgent {
		taken, rec, err := a.inbox.SteerInput(ctx, id, valueobject.UserInput{Text: body, Event: &ev})
		if err != nil {
			return "", err
		}
		if taken {
			// An agent session takes no input mid-prompt: the event is the
			// prompt that follows the one in flight, not a steer of it.
			if !info.Kind().UsesProviderRoute() || rt.Agent != "" {
				return "after_prompt", nil
			}
			return "steer", nil
		}
		record = rec
	}
	if _, err := a.inbox.Enqueue(ctx, id, rt.Provider, rt.Model, body, nil, appjob.SendOptions{Origin: origin, Event: &ev, AcceptedRecord: record, Agent: rt.Agent}); err != nil {
		return "", err
	}
	return "queued", nil
}

// boundOrDefault reports whether the room already has a runtime binding.
func (a *App) boundOrDefault(ctx context.Context, id string) bool {
	info, err := a.rooms.Info(ctx, id)
	return err == nil && (!info.Kind().UsesProviderRoute() || info.ProviderID != "")
}

// Emit is the entry for a monitoring source: it keeps the incident, and
// delivers only the first sample of an incident or an escalation to urgent.
// A repeated sample at the same severity updates the incident silently.
func (a *App) Emit(ctx context.Context, ev valueobject.SystemEvent, body string) (string, error) {
	now := a.now()
	a.mu.Lock()
	in := a.incidents[ev.Key]
	if in != nil && now.Sub(in.LastSeen) > incidentStale {
		// Silent for so long that this sample is a new occurrence.
		delete(a.incidents, ev.Key)
		in = nil
	}
	fresh := in == nil || (in.Severity != enum.EventUrgent && ev.Severity == enum.EventUrgent)
	if in == nil {
		in = &Incident{Key: ev.Key, Source: ev.Source, Since: now}
		a.incidents[ev.Key] = in
	}
	in.Severity, in.Title, in.LastSeen = ev.Severity, ev.Title, now
	a.mu.Unlock()
	if !fresh {
		return "coalesced", nil
	}
	return a.Deliver(ctx, ev, body)
}

// Resolve closes an incident; a later sample opens a new one.
func (a *App) Resolve(key string) {
	a.mu.Lock()
	delete(a.incidents, key)
	a.mu.Unlock()
}

func (a *App) openIncidentsLocked() []Incident {
	out := make([]Incident, 0, len(a.incidents))
	now := a.now()
	for key, in := range a.incidents {
		if now.Sub(in.LastSeen) > incidentStale {
			delete(a.incidents, key)
			continue
		}
		out = append(out, *in)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Since.Before(out[j].Since) })
	return out
}

// diskSpace is the probe's reader; a test replaces it.
var diskSpace = func(path string) (uint64, uint64, error) { return 0, 0, errors.New("no disk probe") }

// UseDiskProbe installs the platform's disk reader.
func UseDiskProbe(fn func(path string) (free, total uint64, err error)) { diskSpace = fn }

// probeDisk watches the data directory: a filesystem about to refuse writes
// cannot persist the owner's work, which is an urgent event.
func (a *App) probeDisk(ctx context.Context) {
	if a.dataDir == "" {
		return
	}
	free, total, err := diskSpace(a.dataDir)
	if err != nil || total == 0 {
		return
	}
	pct := 100 * float64(free) / float64(total)
	const key = "disk.data"
	low := free < diskUrgentBytes || pct < diskUrgentPercent
	recovered := free >= 2*diskUrgentBytes && pct >= 2*diskUrgentPercent
	if low {
		title := fmt.Sprintf("Data disk almost full: %s free (%.1f%%)", humanBytes(free), pct)
		body := fmt.Sprintf("The filesystem holding the NusaShell data directory %s has %s free of %s (%.1f%%). When it fills, threads stop saving messages and the service can fail. Find what is filling it and act within your role.",
			a.dataDir, humanBytes(free), humanBytes(total), pct)
		_, _ = a.Emit(ctx, valueobject.NewSystemEvent(key, "disk", enum.EventUrgent, title), body)
		return
	}
	if recovered {
		a.Resolve(key)
	}
}

func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// TurnFinished hears every finished turn. For an event turn of the resident
// room it reports the result: nothing for the quiet acknowledgement, else a
// desktop alert and a trip to each linked chat.
func (a *App) TurnFinished(convID, kind string, origin valueobject.TurnOrigin, _ bool, err error) {
	if convID != a.ConversationID() || kind != "send" || origin.Kind != enum.TurnOriginEvent || err != nil {
		return
	}
	ctx := context.Background()
	conv, lerr := a.rooms.Load(ctx, convID)
	if lerr != nil {
		return
	}
	msgs := conv.Messages()
	var reply *entity.Message
	urgent := false
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if reply == nil && m.Role() == enum.RoleAssistant && strings.TrimSpace(m.Content()) != "" {
			reply = &msgs[i]
			continue
		}
		if reply != nil && m.Role() == enum.RoleUser {
			if e := m.Event(); e.Set() {
				urgent = e.Severity == enum.EventUrgent
				break
			}
			if m.UserType() != enum.LLMUserTypeSystem {
				break
			}
		}
	}
	if reply == nil || valueobject.IsQuietReply(reply.Content()) {
		return
	}
	text := strings.TrimSpace(reply.Content())
	if a.alerts != nil {
		a.alerts.Report(convID, firstLine(text), urgent)
	}
	if a.chats == nil || a.sender == nil {
		return
	}
	links, lerr := a.chats.ListByConversation(ctx, convID)
	if lerr != nil || len(links) == 0 {
		// No chat registered: the report stays in the room, and no retry
		// record is made.
		return
	}
	now := a.now()
	var fresh []*Delivery
	for _, l := range links {
		fresh = append(fresh, &Delivery{MessageID: reply.ID(), Chat: l.Display(), Channel: l.Chat().Channel(),
			State: DeliveryPending, CreatedAt: now, NextAt: now, chat: l.Chat(), text: text})
	}
	a.mu.Lock()
	a.deliveries = append(a.deliveries, fresh...)
	if len(a.deliveries) > 50 {
		a.deliveries = a.deliveries[len(a.deliveries)-50:]
	}
	a.mu.Unlock()
	a.retryDeliveries(ctx)
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(line); len(r) > 200 {
		line = string(r[:199]) + "…"
	}
	return line
}

// retryDeliveries makes every attempt that is due. A channel that is not
// running sent nothing, so that attempt may retry on the ladder; a send that
// errored may have reached the chat, so it is marked unknown and never
// replayed. A record past its maximum age fails.
func (a *App) retryDeliveries(ctx context.Context) {
	now := a.now()
	a.mu.Lock()
	var due []*Delivery
	for _, d := range a.deliveries {
		if d.State != DeliveryPending || now.Before(d.NextAt) {
			continue
		}
		if now.Sub(d.CreatedAt) > deliveryMaxAge {
			d.State, d.Reason, d.NextAt = DeliveryFailed, "the chat stayed unreachable for "+deliveryMaxAge.String(), time.Time{}
			continue
		}
		d.Attempts++
		due = append(due, d)
	}
	a.mu.Unlock()
	for _, d := range due {
		if !a.sender.Available(d.channel()) {
			a.mu.Lock()
			retry := d.Attempts - 1
			if retry < len(retryDelays) && now.Add(retryDelays[retry]).Sub(d.CreatedAt) <= deliveryMaxAge {
				d.NextAt = now.Add(retryDelays[retry])
				d.Reason = d.Channel + " is not connected; retrying"
			} else {
				d.State, d.NextAt, d.Reason = DeliveryFailed, time.Time{}, d.Channel+" stayed unavailable"
			}
			a.mu.Unlock()
			continue
		}
		sctx, cancel := context.WithTimeout(ctx, time.Minute)
		err := a.sender.Send(sctx, d.chat, d.text)
		cancel()
		a.mu.Lock()
		d.NextAt = time.Time{}
		if err != nil {
			d.State, d.Reason = DeliveryUnknown, "the send failed and may or may not have arrived: "+err.Error()
			a.log.Warn("NusaBoss report delivery outcome unknown", "channel", d.Channel, "error", err)
		} else {
			d.State, d.Reason = DeliverySent, ""
		}
		a.mu.Unlock()
	}
}

func (d *Delivery) channel() string { return d.chat.Channel() }

// Status answers the state the web shows.
func (a *App) Status() Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	ws := ""
	beat := a.beat
	if cfg, err := a.settings(); err == nil {
		ws, _ = cfg.WorkspaceDir()
		// The switch and the interval are what Settings holds now; the next
		// tick moves the schedule to match.
		beat.On, beat.Interval = cfg.HeartbeatOn(), time.Duration(cfg.HeartbeatInterval).String()
		if !beat.On {
			beat.NextAt = time.Time{}
		}
	}
	out := Status{ConversationID: a.convID, Workspace: ws, WorkspaceError: a.wsError, Heartbeat: beat,
		Incidents: a.openIncidentsLocked(), Deliveries: []Delivery{}}
	for i := len(a.deliveries) - 1; i >= 0; i-- {
		out.Deliveries = append(out.Deliveries, *a.deliveries[i])
	}
	return out
}
