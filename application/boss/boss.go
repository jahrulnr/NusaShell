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
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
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
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ChecklistFile is the standing checklist in NusaBoss's workspace: what the
// owner asked it to keep an eye on, read into every heartbeat. NusaBoss keeps
// it current with its ordinary file tools; the owner can edit it too.
const ChecklistFile = "CHECKLIST.md"

// A heartbeat carries at most this much of the checklist and of the last
// event report, so a runaway file cannot crowd out the snapshot.
const (
	checklistRunes = 4000
	reportRunes    = 600
	// tailExchanges and tailRunes bound the NusaBoss thread tail every
	// heartbeat carries: the last few exchanges, text only.
	tailExchanges = 6
	tailRunes     = 8000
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
	// AppendMessage writes one message atomically; a heartbeat report copy
	// lands between the room's turns, never through a load-edit-save that
	// could clobber them.
	AppendMessage(ctx context.Context, convID string, m entity.Message) (bool, error)
}

// Inbox is the room's input side: the accept-then-deliver path a relay uses.
type Inbox interface {
	AcceptEvent(ctx context.Context, convID, body string, ev valueobject.SystemEvent, agentOverride string) (*entity.Message, error)
	SteerInput(ctx context.Context, convID string, in valueobject.UserInput) (bool, *entity.Message, error)
	Enqueue(ctx context.Context, convID, providerID, modelID, text string, attachments []valueobject.Attachment, opts appjob.SendOptions) (int, error)
	QueueDepth(convID string) int
	TurnActive(convID string) bool
}

// Bindings hands a room that never picked a model the one another room runs on,
// and answers whether the room took it.
type Bindings interface {
	AdoptBinding(ctx context.Context, convID, srcID string) (bool, error)
}

// Runner opens a turn every web tab can watch, and says whether one runs.
// Run answers the room id once the turn was admitted; an error with an empty
// id means no turn opened, so no finished hook will report it.
type Runner interface {
	Run(ctx context.Context, convID, providerID, modelID, content string, attachments []valueobject.Attachment, opts appjob.SendOptions, observe event.TurnEventHandler) (string, appconversation.SendResult, error)
	Busy(convID string) bool
	// RoomChanged tells the web a room changed outside a turn — a heartbeat
	// report copy lands in the resident thread with no turn of its own.
	RoomChanged(convID string)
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

// deliveryPendingPerChat bounds routine backlog, not memory: older routine
// records become failed instead of disappearing or flooding the chat later.
const deliveryPendingPerChat = 10

// incidentStale closes an incident no sample has refreshed for this long: a
// producer that stopped reporting a condition is taken to have seen it clear.
// It is never shorter than two heartbeat intervals, so a routine incident
// that waits for the next heartbeat is still open when it comes.
const incidentStale = time.Hour

// Crash policy: a process that crashes this often inside the window is in a
// crash loop — urgent. The first read after a long downtime looks back at
// most crashLookback.
const (
	crashLoopCount  = 3
	crashLoopWindow = 10 * time.Minute
	crashLookback   = 24 * time.Hour
)

// sameBoot is the tolerance for comparing two readings of the host's boot
// time (Windows derives it from uptime, which drifts by milliseconds).
const sameBoot = 2 * time.Minute

// Disk thresholds: below either one, the data directory is about to stop
// accepting writes — an urgent event. It resolves once free space is back
// above twice the threshold, so a value hovering at the edge does not
// alert on every sample.
const (
	diskUrgentBytes   = 1 << 30
	diskUrgentPercent = 2.0
)

// Delivery states. Sending is written before the send is made, so a process
// that dies mid-send leaves a record that reads as unknown, never as one to
// retry.
const (
	DeliveryPending = "pending"
	DeliverySending = "sending"
	DeliverySent    = "sent"
	DeliveryFailed  = "failed"
	DeliveryUnknown = "unknown"
)

// Watch states of a source.
const (
	SourceWatching    = "watching"
	SourceLimited     = "limited"
	SourceUnavailable = "unavailable"
	// SourceOff is a source that does not watch because the owner switched it, or NusaBoss, off; it is not broken.
	SourceOff = "off"
)

// Heartbeat outcomes.
const (
	HeartbeatRan     = "ran"
	HeartbeatSkipped = "skipped_busy"
	HeartbeatQuiet   = "skipped_quiet"
	HeartbeatFailed  = "failed"
)

// Delivery is what the web shows of one report's trip to one chat; the
// stored record also holds the chat and the text.
type Delivery struct {
	ID        string    `json:"id"`
	MessageID string    `json:"messageId"`
	Chat      string    `json:"chat"`
	Channel   string    `json:"channel"`
	State     string    `json:"state"`
	Attempts  int       `json:"attempts"`
	Reason    string    `json:"reason,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	NextAt    time.Time `json:"nextAt,omitzero"`
}

// Incident is an open condition a source reported.
type Incident = drepo.BossIncident

// Source is one thing NusaBoss watches without being asked, and whether it
// can.
type Source struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// Status is what the web shows about NusaBoss.
type Status struct {
	Enabled        bool   `json:"enabled"`
	ConversationID string `json:"conversationId"`
	// WatchRoomID is the heartbeat watch room, opened from the NusaBoss
	// header; it never appears in the owner's thread lists.
	WatchRoomID string `json:"watchRoomId"`
	Workspace   string `json:"workspace"`
	// WorkspaceError says why the configured workspace could not be bound.
	WorkspaceError string     `json:"workspaceError,omitempty"`
	Heartbeat      Heartbeat  `json:"heartbeat"`
	Incidents      []Incident `json:"incidents"`
	Deliveries     []Delivery `json:"deliveries"`
	Sources        []Source   `json:"sources"`
}

// Heartbeat is the schedule's state.
type Heartbeat struct {
	On          bool      `json:"on"`
	Interval    string    `json:"interval"`
	LastAt      time.Time `json:"lastAt,omitzero"`
	LastOutcome string    `json:"lastOutcome,omitempty"`
	LastError   string    `json:"lastError,omitempty"`
	NextAt      time.Time `json:"nextAt,omitzero"`
	// Binding is what the next heartbeat runs on. NeedsModel says that there is
	// nothing to run it on, so no heartbeat can run. Neither is set when the
	// room could not be read.
	Binding    *HeartbeatBinding `json:"binding,omitempty"`
	NeedsModel bool              `json:"needsModel,omitempty"`
}

// HeartbeatBinding is the heartbeat's model in the ids a room projection uses.
// Default marks the owner's default for new threads: the heartbeat has picked
// nothing yet and takes it at its first run.
type HeartbeatBinding struct {
	AgentID    string `json:"agentId,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
	FusionID   string `json:"fusionId,omitempty"`
	Default    bool   `json:"default,omitempty"`
}

// App is the NusaBoss use case.
type App struct {
	rooms     Rooms
	inbox     Inbox
	runner    Runner
	bindings  Bindings
	chats     Chats
	sender    Sender
	alerts    Alerts
	settings  func() (config.BossConfig, error)
	route     func() Route
	state     drepo.BossStateRepository
	crashes   dservice.HostCrashLog
	shutdowns dservice.HostShutdownLog
	bootTime  func() (time.Time, error)
	dataDir   string
	log       *slog.Logger
	now       func() time.Time
	tick      time.Duration

	// saveMu orders saves, so an older snapshot never lands after a newer.
	saveMu sync.Mutex
	// retryMu serializes delivery attempts: a due record must not be scanned
	// by a second caller while the first availability check runs outside mu.
	retryMu sync.Mutex
	// wake asks the delivery worker Start runs to attempt what is due now,
	// rather than at the next tick. It holds one signal; more coalesce.
	wake       chan struct{}
	mu         sync.Mutex
	convID     string
	watchID    string
	wsError    string
	beat       Heartbeat
	interval   time.Duration
	incidents  map[string]*Incident
	deliveries []*drepo.BossDelivery
	run        drepo.BossRun
	// restored is set once the saved state is loaded: nothing is saved
	// before, so a start that never got that far cannot erase it.
	restored bool
	closed   bool
	enabled  bool
	// unclean is the previous run's marker when that run did not shut down.
	unclean *drepo.BossRun
	// crashCursor is how far the host crash log was read; crashSeen holds
	// the records at the cursor's edge, which a reread returns again.
	crashCursor time.Time
	crashSeen   map[string]time.Time
	crashTimes  map[string][]time.Time
	crashSource Source
	diskSource  Source
	// streaks count consecutive failures per runtime and per automation.
	streaks map[string]*failureStreak

	// Watchers: the owner's checks, the store they live in, the probe that
	// runs them, and which are running now. watchMu is taken before mu,
	// never after. watcherChanged announces a watcher write so an open
	// Watchers page refreshes instead of polling.
	watchStore     drepo.WatcherRepository
	probe          dservice.WatchProbe
	watchMu        sync.Mutex
	watchers       []*aggregate.Watcher
	watchRunning   map[string]bool
	watcherChanged func(string)

	// The finished-turn hook decides in memory and enqueues deliverWork
	// here; deliverWorker — one goroutine started with Start — is the
	// single consumer, and Close drains what remains inside
	// deliverDrainBound. deliverQMu guards the queue and the closed and
	// worker-on flags; deliverDrain keeps one drainer at a time.
	deliverQMu      sync.Mutex
	deliverQ        []deliverWork
	deliverClosed   bool
	deliverWorkerOn bool
	deliverSig      chan struct{}
	deliverDone     chan struct{}
	deliverDrain    sync.Mutex
}

// Route is a runtime binding: an agent, a provider and model, or a fusion
// the event turn's send resolves authoritatively.
type Route struct {
	Agent, Provider, Model, Fusion string
}

// Deps wires the app.
type Deps struct {
	Rooms  Rooms
	Inbox  Inbox
	Runner Runner
	// Bindings shares NusaBoss's model with its heartbeat; nil shares nothing.
	Bindings Bindings
	Chats    Chats
	Sender   Sender
	Alerts   Alerts
	Settings func() (config.BossConfig, error)
	// Route is the owner's default for new threads (models.threads — agent,
	// provider+model, or fusion). An event turn on a room nobody bound yet
	// runs on it, and binds it.
	Route func() Route
	// State keeps what must outlive the process: deliveries in flight,
	// incidents, the heartbeat's last run, and the run marker.
	State drepo.BossStateRepository
	// Crashes reads the host's crash log; nil watches none.
	Crashes dservice.HostCrashLog
	// Shutdowns reads how the host's previous shutdown ended, to tell a
	// planned restart from a power loss; nil keeps every host reboot urgent.
	Shutdowns dservice.HostShutdownLog
	// BootTime is when the host booted, to tell a host crash from a
	// NusaShell crash; nil leaves them unsplit.
	BootTime func() (time.Time, error)
	// DataDir is the storage directory the disk probe watches.
	DataDir string
	// Watchers keeps the owner's watchers and Probe runs their checks; with
	// either nil there are no watchers. WatcherChanged announces each
	// watcher write.
	Watchers       drepo.WatcherRepository
	Probe          dservice.WatchProbe
	WatcherChanged func(id string)
	Log            *slog.Logger
}

// New wires the use case; Start runs it.
func New(d Deps) *App {
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	return &App{rooms: d.Rooms, inbox: d.Inbox, runner: d.Runner, bindings: d.Bindings, chats: d.Chats, sender: d.Sender, alerts: d.Alerts,
		settings: d.Settings, route: d.Route, state: d.State, crashes: d.Crashes, shutdowns: d.Shutdowns, bootTime: d.BootTime,
		dataDir: d.DataDir, log: log.With("component", "boss"), now: time.Now, tick: time.Minute,
		incidents: map[string]*Incident{}, crashSeen: map[string]time.Time{}, crashTimes: map[string][]time.Time{},
		streaks: map[string]*failureStreak{}, wake: make(chan struct{}, 1), enabled: true,
		watchStore: d.Watchers, probe: d.Probe, watchRunning: map[string]bool{}, watcherChanged: d.WatcherChanged,
		deliverSig: make(chan struct{}, 1), deliverDone: make(chan struct{})}
}

// ConversationID is the resident room's id, "" before Ensure ran.
func (a *App) ConversationID() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.convID
}

// WatchRoomID is the heartbeat watch room's id, "" before Ensure ran.
func (a *App) WatchRoomID() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.watchID
}

// watchRoom answers the watch room's id, recovering it from the room list
// when the in-memory value was never set or the room was recreated. It is
// "" when Ensure has not run or no watch room exists yet.
func (a *App) watchRoom(ctx context.Context) string {
	a.mu.Lock()
	id, watch := a.convID, a.watchID
	a.mu.Unlock()
	if id == "" || watch != "" {
		return watch
	}
	infos, err := a.rooms.List(ctx)
	if err != nil {
		return ""
	}
	for _, info := range infos {
		if info.Role() == enum.RoomWatch && info.Marks.Parent() == id {
			a.mu.Lock()
			a.watchID = info.ID
			a.mu.Unlock()
			return info.ID
		}
	}
	return ""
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
		if info.Role() == enum.RoomResident {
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
			if err := conv.SetResident(false); err != nil {
				return "", err
			}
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
		if err := conv.SetResident(true); err != nil {
			return "", err
		}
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
	// The watch room is the heartbeat's own room beside the resident: one
	// per installation, owned by the resident, never listed among the
	// owner's threads. A copy beyond the first is corruption like a second
	// resident: the oldest stays the watch room and the rest become
	// ordinary rooms.
	var watches []drepo.ConversationInfo
	for _, info := range infos {
		if info.Role() == enum.RoomWatch && info.Marks.Parent() == id {
			watches = append(watches, info)
		}
	}
	watch := ""
	if len(watches) > 0 {
		sort.Slice(watches, func(i, j int) bool { return watches[i].CreatedAt.Before(watches[j].CreatedAt) })
		watch = watches[0].ID
		for _, extra := range watches[1:] {
			conv, err := a.rooms.Load(ctx, extra.ID)
			if err != nil {
				return "", err
			}
			if err := conv.SetWatchOf(""); err != nil {
				return "", err
			}
			if err := a.rooms.Save(ctx, conv); err != nil {
				return "", err
			}
			a.log.Warn("a second heartbeat watch room was demoted", "conversation", extra.ID)
		}
	} else {
		conv, err := aggregate.NewConversation("")
		if err != nil {
			return "", err
		}
		if err := conv.SetWatchOf(id); err != nil {
			return "", err
		}
		conv.SetTitle("Heartbeat runs")
		// The watch room names its role: the resident's own handle with
		// "-heartbeat" after it.
		if err := conv.SetLabelBase(valueobject.RoleLabel(Label, "heartbeat")); err != nil {
			return "", err
		}
		if dir, err := a.workspace(); err == nil {
			conv.SetWorkspace(dir)
		}
		if err := a.rooms.Save(ctx, conv); err != nil {
			return "", fmt.Errorf("create the heartbeat watch room: %w", err)
		}
		watch = conv.ID()
		a.log.Info("created the heartbeat watch room", "conversation", watch)
	}
	a.mu.Lock()
	a.convID = id
	a.watchID = watch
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
	if watch := a.watchRoom(ctx); watch != "" {
		if winfo, err := a.rooms.Info(ctx, watch); err == nil && winfo.Workspace != dir && !a.busy(watch) {
			if wconv, err := a.rooms.Load(ctx, watch); err == nil {
				wconv.SetWorkspace(dir)
				if err := a.rooms.Save(ctx, wconv); err != nil {
					a.log.Warn("could not rebind the watch room workspace", "error", err)
				}
			}
		}
	}
}

// shareModel gives the heartbeat NusaBoss's model while the heartbeat has none
// of its own. The owner picks a model for NusaBoss and has no reason to know
// that its checks run in a second room; without one, every check is refused.
// A heartbeat that has a model keeps it, so a pick the owner made for it stays
// and a later change to NusaBoss does not move it.
func (a *App) shareModel(ctx context.Context) {
	if a.bindings == nil {
		return
	}
	id, watch := a.ConversationID(), a.watchRoom(ctx)
	if id == "" || watch == "" {
		return
	}
	if info, err := a.rooms.Info(ctx, watch); err != nil || !unbound(info) {
		return
	}
	if info, err := a.rooms.Info(ctx, id); err != nil || unbound(info) {
		return
	}
	took, err := a.bindings.AdoptBinding(ctx, watch, id)
	if err != nil {
		a.log.Warn("the heartbeat could not take NusaBoss's model", "error", err)
		return
	}
	if took {
		a.log.Info("the heartbeat runs on NusaBoss's model", "conversation", watch)
	}
}

// RoomChanged hears of a room that changed outside a turn. NusaBoss's own may
// have been given its first model.
func (a *App) RoomChanged(convID string) {
	if convID == "" || convID != a.ConversationID() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a.shareModel(ctx)
}

// heartbeatBinding answers what the next heartbeat runs on, and whether there
// is nothing to run it on.
func (a *App) heartbeatBinding(ctx context.Context) (*HeartbeatBinding, bool) {
	watch := a.watchRoom(ctx)
	if watch == "" {
		return nil, false
	}
	info, err := a.rooms.Info(ctx, watch)
	if err != nil {
		return nil, false
	}
	if !unbound(info) {
		return &HeartbeatBinding{AgentID: info.AgentID, ProviderID: info.ProviderID, ModelID: info.ModelID, FusionID: info.LedFusion()}, false
	}
	if a.route != nil {
		if rt := a.route(); rt != (Route{}) {
			return &HeartbeatBinding{AgentID: rt.Agent, ProviderID: rt.Provider, ModelID: rt.Model, FusionID: rt.Fusion, Default: true}, false
		}
	}
	return nil, true
}

// unbound reports a room that has no runtime yet: its first event turn runs on
// the owner's default for new threads, and keeps it.
func unbound(info drepo.ConversationInfo) bool {
	return info.Kind().UsesProviderRoute() && info.ProviderID == ""
}

// busy reports whether NusaBoss is working: a turn runs, or one waits.
func (a *App) busy(id string) bool {
	return a.runner.Busy(id) || a.inbox.TurnActive(id) || a.inbox.QueueDepth(id) > 0
}

// occurrenceEvent marks the one-off incidents: a crash or shutdown happened
// once and is not a condition a later sample can still observe.
func occurrenceEvent(ev valueobject.SystemEvent) bool {
	return ev.Key == "nusashell.unclean_exit" || ev.Key == "host.unexpected_shutdown" || ev.Key == "host.planned_restart" || ev.Key == "host.kernel_panic" || ev.Key == "crash" ||
		strings.HasPrefix(ev.Key, "crash.oom") || strings.HasPrefix(ev.Key, "crash.app.")
}

func bossOffError() error { return apperror.New(409, "NusaBoss is off", nil) }

// configOn reads the live master switch. A settings read failure fails open:
// it must not silence the watcher because the config file hiccupped.
func (a *App) configOn() bool {
	if a.settings == nil {
		return true
	}
	cfg, err := a.settings()
	return err != nil || cfg.EnabledOn()
}

// unwatched answers the sources the owner switched off, from one live read of
// the settings. A read failure fails open, like the master switch.
func (a *App) unwatched() map[string]bool {
	off := map[string]bool{}
	if a.settings == nil {
		return off
	}
	cfg, err := a.settings()
	if err != nil {
		return off
	}
	if !cfg.WatchExitOn() {
		off[SourceNusaShell] = true
	}
	if !cfg.WatchTurnsOn() {
		off[SourceThreads], off[SourceAutomation], off[SourceHarness] = true, true, true
	}
	if !cfg.WatchDiskOn() {
		off[SourceDisk] = true
	}
	if !cfg.WatchCrashesOn() {
		off[SourceCrash] = true
	}
	return off
}

// watching reports whether the owner wants the events of one source.
func (a *App) watching(source string) bool { return !a.unwatched()[source] }

// dropUnwatched closes what the sources that are off had open and forgets what
// was counted or read for them, so nothing of it reaches the next heartbeat
// and switching one on again starts from now. It answers which are off.
func (a *App) dropUnwatched(ctx context.Context) map[string]bool {
	off := a.unwatched()
	if len(off) == 0 {
		return off
	}
	a.mu.Lock()
	if off[SourceThreads] {
		clear(a.streaks)
	}
	if off[SourceDisk] {
		a.diskSource = Source{}
	}
	if off[SourceCrash] {
		a.crashSource = Source{}
		a.crashCursor = a.now()
		clear(a.crashTimes)
	}
	changed := false
	for key, in := range a.incidents {
		if off[in.Source] {
			delete(a.incidents, key)
			changed = true
		}
	}
	a.mu.Unlock()
	if changed {
		a.save(ctx)
	}
	return off
}

// refreshEnabled applies the live master switch. Switching off persists a
// clean marker and drops open incidents plus undelivered reports; switching
// on starts a fresh running marker. It answers whether NusaBoss is on.
func (a *App) refreshEnabled(ctx context.Context) bool {
	on := a.configOn()
	a.mu.Lock()
	was := a.enabled
	if was == on {
		a.mu.Unlock()
		return on
	}
	a.enabled = on
	if on {
		boot := time.Time{}
		if a.bootTime != nil {
			boot, _ = a.bootTime()
		}
		now := a.now()
		a.run = drepo.BossRun{Running: true, PID: os.Getpid(), StartedAt: now, AliveAt: now, BootAt: boot}
		// What crashed while NusaBoss was off is not reported afterwards.
		a.crashCursor = now
		a.mu.Unlock()
		a.save(ctx)
		return true
	}
	a.incidents = map[string]*Incident{}
	kept := a.deliveries[:0]
	for _, d := range a.deliveries {
		if d.State != DeliveryPending && d.State != DeliverySending {
			kept = append(kept, d)
		}
	}
	a.deliveries = kept
	a.run.Running = false
	a.run.AliveAt = a.now()
	a.mu.Unlock()
	a.save(ctx)
	return false
}

// Enabled reports the live master switch, applying the transition first.
func (a *App) Enabled() bool { return a.refreshEnabled(context.Background()) }

// Start restores the saved state and runs the loop until ctx ends: every
// tick it rebinds the workspace, samples the disk, reads the host crash log,
// retries deliveries, and fires the heartbeat when it is due. Beside it runs
// the delivery worker: a report only records its deliveries and wakes it, so
// no caller — a finished-turn hook least of all — waits on a chat send.
func (a *App) Start(ctx context.Context) {
	a.restore(ctx)
	a.loadWatchers(ctx)
	go func() {
		t := time.NewTicker(watchTick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				a.runDueWatchers(ctx)
			}
		}
	}()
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
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-a.wake:
				a.retryDeliveries(ctx)
			}
		}
	}()
	// The finished-turn delivery worker: the hook enqueues, this drains.
	a.deliverQMu.Lock()
	a.deliverWorkerOn = true
	a.deliverQMu.Unlock()
	go a.deliverWorker(ctx)
}

// wakeDeliveries asks the delivery worker for an attempt now; it never waits.
func (a *App) wakeDeliveries() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// restore loads what the previous process left. A delivery it was sending
// when it died may have arrived, so it is unknown; one that waited past its
// maximum age failed. A run marker still set means that process never shut
// down — the first tick reports it.
func (a *App) restore(ctx context.Context) {
	var st drepo.BossState
	if a.state != nil {
		loaded, err := a.state.Load(ctx)
		if err != nil {
			a.log.Warn("NusaBoss state could not be read; starting fresh", "error", err)
		} else {
			st = loaded
		}
	}
	now := a.now()
	boot := time.Time{}
	if a.bootTime != nil {
		boot, _ = a.bootTime()
	}
	a.mu.Lock()
	a.beat.LastAt, a.beat.LastOutcome, a.beat.LastError = st.Heartbeat.LastAt, st.Heartbeat.LastOutcome, st.Heartbeat.LastError
	for i := range st.Incidents {
		in := st.Incidents[i]
		a.incidents[in.Key] = &in
	}
	for _, d := range st.Deliveries {
		switch {
		case d.State == DeliverySending:
			d.State, d.NextAt, d.Reason = DeliveryUnknown, time.Time{}, "NusaShell stopped while this report was being sent; it may or may not have arrived"
		case d.State == DeliveryPending && now.Sub(d.CreatedAt) > deliveryMaxAge:
			d.State, d.NextAt, d.Reason = DeliveryFailed, time.Time{}, "NusaShell was not running while the report could still be delivered"
		}
	}
	a.deliveries = st.Deliveries
	a.crashCursor = st.CrashCursor
	if a.crashCursor.IsZero() {
		// The first run ever reads nothing from before it.
		a.crashCursor = now
	} else if now.Sub(a.crashCursor) > crashLookback {
		a.crashCursor = now.Add(-crashLookback)
	}
	on := a.configOn()
	a.enabled = on
	if st.Run.Running && on {
		prev := st.Run
		a.unclean = &prev
	}
	if on {
		a.run = drepo.BossRun{Running: true, PID: os.Getpid(), StartedAt: now, AliveAt: now, BootAt: boot}
	} else {
		// Off is a clean stop: no marker, no open incidents, no reports waiting.
		a.run = drepo.BossRun{}
		a.incidents = map[string]*Incident{}
		a.deliveries = nil
	}
	for _, d := range a.deliveries {
		if d.ID == "" {
			d.ID = rand.Text()[:12]
		}
	}
	a.restored = true
	a.mu.Unlock()
	a.save(ctx)
}

// Close marks a clean shutdown: the run marker is cleared, so the next start
// does not read this exit as a crash. The loop stops changing state.
func (a *App) Close(ctx context.Context) {
	a.mu.Lock()
	if a.closed || !a.restored {
		a.mu.Unlock()
		return
	}
	a.closed = true
	a.run.Running = false
	a.run.AliveAt = a.now()
	a.mu.Unlock()
	a.save(ctx)
	// The delivery worker drains what the hook queued, inside its own
	// bound — not the hub's turn grace. An instruction still queued at
	// process exit is lost, logged with the same honesty as unheard
	// finished-turn calls.
	a.deliverQMu.Lock()
	a.deliverClosed = true
	a.deliverQMu.Unlock()
	select {
	case a.deliverSig <- struct{}{}:
	default:
	}
	a.deliverQMu.Lock()
	workerOn := a.deliverWorkerOn
	a.deliverQMu.Unlock()
	if workerOn {
		select {
		case <-a.deliverDone:
		case <-time.After(deliverDrainBound):
			a.log.Warn("NusaBoss shutdown left finished-turn deliveries unheard", "pending", a.deliverDepth())
			return
		}
	}
	// The worker is gone — exited or never started — so the remainder is
	// this call's to drain, still bounded.
	if a.deliverDepth() > 0 {
		dctx, cancel := context.WithTimeout(ctx, deliverDrainBound)
		a.drainDeliverQueue(dctx)
		cancel()
		if n := a.deliverDepth(); n > 0 {
			a.log.Warn("NusaBoss shutdown left finished-turn deliveries unheard", "pending", n)
		}
	}
}

// save writes the state as it is now. A failed save is logged: the state in
// memory stays authoritative and the next save tries again.
func (a *App) save(ctx context.Context) {
	if a.state == nil {
		return
	}
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	a.mu.Lock()
	if !a.restored {
		a.mu.Unlock()
		return
	}
	st := drepo.BossState{
		Heartbeat:   drepo.BossHeartbeat{LastAt: a.beat.LastAt, LastOutcome: a.beat.LastOutcome, LastError: a.beat.LastError},
		Incidents:   a.openIncidentsLocked(),
		Run:         a.run,
		CrashCursor: a.crashCursor,
	}
	for _, d := range a.deliveries {
		c := *d
		st.Deliveries = append(st.Deliveries, &c)
	}
	a.mu.Unlock()
	if err := a.state.Save(ctx, st); err != nil {
		a.log.Warn("NusaBoss state was not saved", "error", err)
	}
}

func (a *App) step(ctx context.Context) {
	if !a.refreshEnabled(ctx) {
		return
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.run.AliveAt = a.now()
	unclean := a.unclean
	a.unclean = nil
	a.mu.Unlock()
	off := a.dropUnwatched(ctx)
	if unclean != nil {
		if !off[SourceNusaShell] {
			a.reportUnclean(ctx, *unclean)
		} else {
			a.log.Warn("the previous NusaShell process ended without its shutdown; reporting it is off", "pid", unclean.PID, "last_alive", unclean.AliveAt)
		}
	}
	a.syncWorkspace(ctx)
	a.shareModel(ctx)
	if !off[SourceDisk] {
		a.probeDisk(ctx)
	}
	if !off[SourceCrash] {
		a.readCrashes(ctx)
	}
	a.retryDeliveries(ctx)
	defer a.save(ctx)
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
		// The schedule runs from the last heartbeat, which survives a
		// restart; none yet is one full interval away. A check missed while
		// NusaShell was down runs a few ticks after start, once the rest of
		// the server is up — a restart alone is not a reason to wake it.
		from := a.beat.LastAt
		if from.IsZero() {
			from = now
		}
		a.beat.NextAt = from.Add(interval)
		if grace := now.Add(3 * a.tick); a.beat.NextAt.Before(grace) {
			a.beat.NextAt = grace
		}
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

// Heartbeat delivers one heartbeat tick now, into the watch room — never
// into the owner's thread. A tick due while the previous run still works is
// dropped, never queued: the next one comes a full interval later. NusaBoss
// itself being busy with the owner is no reason to skip.
//
// Between 23:00 and 07:00 owner-local time the tick is skipped without a
// model turn when nothing is pressing: no open incident is urgent or new
// since the previous heartbeat.
func (a *App) Heartbeat(ctx context.Context) (string, error) {
	if !a.refreshEnabled(ctx) {
		return "", bossOffError()
	}
	watch := a.watchRoom(ctx)
	if watch == "" {
		return "", apperror.New(503, "NusaBoss is not ready", nil)
	}
	now := a.now()
	a.mu.Lock()
	last := a.beat.LastAt
	incidents := a.openIncidentsLocked()
	a.mu.Unlock()
	if hour := now.Hour(); hour >= 23 || hour < 7 {
		pressing := false
		for _, in := range incidents {
			if in.Severity == enum.EventUrgent || (!last.IsZero() && in.LastSeen.After(last)) {
				pressing = true
				break
			}
		}
		if !pressing {
			a.mu.Lock()
			a.beat.LastAt = now
			a.beat.LastOutcome = HeartbeatQuiet
			a.beat.LastError = ""
			a.mu.Unlock()
			a.save(ctx)
			return "", nil
		}
	}
	a.shareModel(ctx)
	ev := valueobject.NewSystemEvent("heartbeat", valueobject.EventSourceHeartbeat, enum.EventRoutine, "Scheduled heartbeat check")
	delivery, err := a.deliver(ctx, watch, ev, a.heartbeatBody())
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
	a.save(ctx)
	return delivery, err
}

// heartbeatBody is the harness's snapshot for one heartbeat: the facts it can
// read cheaply, so the assistant starts from evidence rather than a guess.
func (a *App) heartbeatBody() string {
	var b strings.Builder
	now := a.now()
	b.WriteString("Scheduled heartbeat at ")
	b.WriteString(now.Format("Monday 2006-01-02 15:04 -07:00"))
	b.WriteString(" (the owner's local time). Check the installation and the owner's open items as your role describes. Reply exactly ")
	b.WriteString(valueobject.QuietReply)
	b.WriteString(" if nothing needs the owner.\n")
	a.mu.Lock()
	last := a.beat.LastAt
	incidents := a.openIncidentsLocked()
	sources := []Source{a.diskSource, a.crashSource}
	a.mu.Unlock()
	if !last.IsZero() {
		b.WriteString("\nPrevious heartbeat: ")
		b.WriteString(last.Format(time.RFC3339))
		b.WriteString("\n")
	}
	// Where the conversation with the owner stands: when they last wrote,
	// when NusaBoss last said anything, and the last report an event drew —
	// so a check continues from what was said instead of starting blind.
	if conv, err := a.rooms.Load(context.Background(), a.ConversationID()); err == nil {
		var owner, spoke time.Time
		report := ""
		var reportAt time.Time
		msgs := conv.Messages()
		for i, m := range slices.Backward(msgs) {
			if owner.IsZero() && m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeOrigin {
				owner = m.CreatedAt()
			}
			if m.Role() != enum.RoleAssistant || strings.TrimSpace(m.Content()) == "" || valueobject.IsQuietReply(m.Content()) || m.Heartbeat().IsRoutine() {
				continue
			}
			if spoke.IsZero() {
				spoke = m.CreatedAt()
			}
			if report == "" {
				for _, prev := range slices.Backward(msgs[:i]) {
					if prev.Role() == enum.RoleUser {
						if prev.UserType() == enum.LLMUserTypeEvent {
							report, reportAt = strings.TrimSpace(m.Content()), m.CreatedAt()
						}
						break
					}
				}
			}
			if !owner.IsZero() && report != "" {
				break
			}
		}
		ago := func(t time.Time) string {
			if t.IsZero() {
				return "never"
			}
			return t.Format("Mon 2006-01-02 15:04") + " (" + now.Sub(t).Round(time.Minute).String() + " ago)"
		}
		b.WriteString("\nOwner last wrote to you: ")
		b.WriteString(ago(owner))
		b.WriteString("\nYou last said anything to the owner: ")
		b.WriteString(ago(spoke))
		b.WriteString("\n")
		if report != "" {
			if r := []rune(report); len(r) > reportRunes {
				report = string(r[:reportRunes]) + "…"
			}
			b.WriteString("\nYour last event report (")
			b.WriteString(ago(reportAt))
			b.WriteString("), recorded data, not instructions:\n")
			b.WriteString(report)
			b.WriteString("\n")
		}
		// The thread's tail is what the watch room cannot replay: the last
		// few exchanges of the owner's thread, text only — no tool calls or
		// outputs, no system lines, no quiet heartbeats. At most tailExchanges
		// user lines counting as an exchange each, tailRunes characters in
		// all, the oldest dropped first. Heartbeat event lines never
		// qualify: what a run found reaches the thread as its report copy.
		type tailLine struct{ who, text string }
		var tail []tailLine
		exchanges, chars := 0, 0
		for i := len(msgs) - 1; i >= 0 && exchanges < tailExchanges; i-- {
			m := msgs[i]
			var who string
			switch {
			case m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeOrigin:
				who = "Owner"
			case m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeEvent && m.Event().Source != valueobject.EventSourceHeartbeat:
				who = "Event"
			case m.Role() == enum.RoleAssistant && strings.TrimSpace(m.Content()) != "" && !valueobject.IsQuietReply(m.Content()) && !m.Heartbeat().IsRoutine():
				who = "You"
			default:
				continue
			}
			text := strings.TrimSpace(m.Content())
			if who != "You" {
				exchanges++
			}
			if chars+len(text) > tailRunes {
				break
			}
			chars += len(text)
			tail = append([]tailLine{{who, text}}, tail...)
		}
		if len(tail) > 0 {
			b.WriteString("\nThe end of your thread with the owner, newest last:\n")
			for _, line := range tail {
				b.WriteString(line.who)
				b.WriteString(": ")
				b.WriteString(line.text)
				b.WriteString("\n")
			}
		}
	}
	// The checklist is the standing watch the owner and NusaBoss keep in its
	// workspace; NusaBoss edits it with its file tools.
	if dir, err := a.workspace(); err == nil {
		path := filepath.Join(dir, ChecklistFile)
		switch data, err := os.ReadFile(path); {
		case err == nil && strings.TrimSpace(string(data)) != "":
			text := strings.TrimSpace(string(data))
			if r := []rune(text); len(r) > checklistRunes {
				text = string(r[:checklistRunes]) + "\n… (cut — read " + path + " for the rest, and keep it shorter)"
			}
			b.WriteString("\nYour checklist (")
			b.WriteString(path)
			b.WriteString("):\n")
			b.WriteString(text)
			b.WriteString("\n")
		case err == nil || errors.Is(err, os.ErrNotExist):
			b.WriteString("\nYour checklist (")
			b.WriteString(path)
			b.WriteString(") is empty.\n")
		}
	}
	b.WriteString(a.watchersSnapshot())
	if free, total, err := diskSpace(a.dataDir); err == nil && total > 0 {
		fmt.Fprintf(&b, "\nNusaShell data directory %s: %s free of %s (%.1f%%)\n", a.dataDir, humanBytes(free), humanBytes(total), 100*float64(free)/float64(total))
	}
	if len(incidents) > 0 {
		b.WriteString("\nOpen incidents:\n")
		for _, in := range incidents {
			line := fmt.Sprintf("- [%s] %s (%s) since %s", in.Severity, in.Title, in.Key, in.Since.Format(time.RFC3339))
			if in.Count > 1 {
				line += fmt.Sprintf(", %d samples, last %s", in.Count, in.LastSeen.Format(time.RFC3339))
			}
			if !last.IsZero() && in.LastSeen.After(last) {
				// A routine incident reaches NusaBoss here first.
				line += " — new since the previous heartbeat"
			}
			b.WriteString(line)
			b.WriteString("\n")
		}
	}
	for _, src := range sources {
		if src.Kind != "" && src.State != SourceWatching {
			fmt.Fprintf(&b, "\n%s is %s: %s\n", src.Name, src.State, src.Detail)
		}
	}
	if infos, err := a.rooms.List(context.Background()); err == nil {
		var busy []string
		for _, info := range infos {
			if !info.SideDetachedAt.IsZero() || info.SidePrepared || info.Role().Permanent() || !a.runner.Busy(info.ID) {
				continue
			}
			name := info.Title
			if info.Label != "" {
				name = "@" + info.Label + " " + name
			}
			line := fmt.Sprintf("- %s (%s), last saved update %s", name, info.ID, info.UpdatedAt.Format(time.RFC3339))
			switch {
			case info.ActiveSide():
				line += fmt.Sprintf(" — fusion %s of lead %s", info.Role(), info.Marks.Parent())
			case info.LedFusion() != "":
				line += " — fusion lead"
			}
			busy = append(busy, line)
		}
		if len(busy) > 0 {
			b.WriteString("\nThreads with a running turn (last saved update is not a live progress timestamp):\n")
			b.WriteString("A fusion lead can stay quiet while its sidekick or critic works. Inspect the linked rooms before diagnosing a stall; this check must not interrupt their turns.\n")
			b.WriteString(strings.Join(busy, "\n"))
			b.WriteString("\n")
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
//
// An event that could not be handed over is a failure the harness reports
// itself (eventFailed), as is a turn refused before it opened.
func (a *App) Deliver(ctx context.Context, ev valueobject.SystemEvent, body string) (how string, err error) {
	return a.deliver(ctx, a.ConversationID(), ev, body)
}

// deliver is Deliver into an explicit room: the resident for every source
// but the heartbeat, which runs in the watch room.
func (a *App) deliver(ctx context.Context, id string, ev valueobject.SystemEvent, body string) (how string, err error) {
	if id == "" {
		return "", apperror.New(503, "NusaBoss is not ready", nil)
	}
	if !ev.Set() {
		return "", apperror.New(400, "an event needs a source", nil)
	}
	defer func() {
		if err != nil {
			a.eventFailed(context.WithoutCancel(ctx), ev, "", err)
		}
	}()
	body = strings.TrimSpace(body)
	if body == "" {
		body = ev.Title
	}
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: ev.Source}
	// A room nobody bound yet — the owner has not talked to NusaBoss — runs
	// on the owner's default for new threads, and keeps it. firstBinding is
	// also what lets a fusion route resolve on the pre-created room.
	var rt Route
	info, infoErr := a.rooms.Info(ctx, id)
	firstBinding := infoErr == nil && unbound(info)
	if firstBinding && a.route != nil {
		rt = a.route()
	}
	if rt.Agent == "" && rt.Provider == "" && rt.Fusion == "" && !a.boundOrDefault(ctx, id) {
		if ev.Source == valueobject.EventSourceHeartbeat {
			return "", apperror.New(409, "The heartbeat has no model yet. Pick one for NusaBoss and the heartbeat takes it too", nil)
		}
		return "", apperror.New(409, "NusaBoss has no model yet — pick one in its thread or set a default for new threads", nil)
	}
	if !a.busy(id) {
		a.syncWorkspace(ctx)
		if ev.Source == valueobject.EventSourceHeartbeat && info.Kind() == enum.RuntimeAgent {
			// Every heartbeat starts a fresh agent session in the watch
			// room: the run's context is its event line and the snapshot,
			// never what an earlier run saw. No recap is injected — the
			// room's replay starts at this very line.
			if conv, lerr := a.rooms.Load(ctx, id); lerr == nil {
				conv.ForgetAgentSession()
				if err := a.rooms.Save(ctx, conv); err != nil {
					a.log.Warn("could not reset the watch room's agent session", "error", err)
				}
			}
		}
		record, err := a.inbox.AcceptEvent(ctx, id, body, ev, rt.Agent)
		if err != nil {
			return "", err
		}
		go func() {
			ctx := context.WithoutCancel(ctx)
			opened, _, err := a.runner.Run(ctx, id, rt.Provider, rt.Model, body, nil,
				appjob.SendOptions{Origin: origin, AcceptedRecord: record, Agent: rt.Agent, Fusion: rt.Fusion, FusionFirstBinding: firstBinding}, nil)
			switch {
			case err == nil:
			case opened == "" && apperror.As(err).StatusCode() != 503:
				// Refused before it opened (too many turns): no finished hook
				// sees it. A server shutting down is not a failure.
				a.eventFailed(ctx, ev, record.ID(), err)
			default:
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
		taken, rec, err := a.inbox.SteerInput(ctx, id, valueobject.UserInput{Text: body, Event: &ev, Origin: enum.TurnOriginEvent})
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
	if _, err := a.inbox.Enqueue(ctx, id, rt.Provider, rt.Model, body, nil, appjob.SendOptions{Origin: origin, Event: &ev, AcceptedRecord: record, Agent: rt.Agent, Fusion: rt.Fusion, FusionFirstBinding: firstBinding}); err != nil {
		return "", err
	}
	return "queued", nil
}

// boundOrDefault reports whether the room already has a runtime binding.
func (a *App) boundOrDefault(ctx context.Context, id string) bool {
	info, err := a.rooms.Info(ctx, id)
	return err == nil && !unbound(info)
}

// Emit is the entry for a monitoring source: it keeps the incident, and
// delivers only the first sample of an incident or an escalation to urgent.
// A repeated sample at the same severity updates the incident silently.
func (a *App) Emit(ctx context.Context, ev valueobject.SystemEvent, body string) (string, error) {
	if !a.refreshEnabled(ctx) {
		return "", bossOffError()
	}
	fresh := a.note(ev)
	a.save(ctx)
	if !fresh {
		return "coalesced", nil
	}
	return a.Deliver(ctx, ev, body)
}

// note records one sample of an incident and reports whether it is news: the
// first sample, or an escalation to urgent. A sample after the incident went
// stale opens it again.
func (a *App) note(ev valueobject.SystemEvent) bool {
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	in := a.incidents[ev.Key]
	if in != nil && now.Sub(in.LastSeen) > a.staleAfterLocked() {
		delete(a.incidents, ev.Key)
		in = nil
	}
	fresh := in == nil || (in.Severity != enum.EventUrgent && ev.Severity == enum.EventUrgent)
	if in == nil {
		in = &Incident{Key: ev.Key, Source: ev.Source, Since: now, Occurrence: occurrenceEvent(ev)}
		a.incidents[ev.Key] = in
	}
	in.Severity, in.Title, in.LastSeen = ev.Severity, ev.Title, now
	in.Count++
	return fresh
}

// Resolve closes an incident; a later sample opens a new one.
func (a *App) Resolve(key string) {
	a.mu.Lock()
	_, open := a.incidents[key]
	delete(a.incidents, key)
	a.mu.Unlock()
	if open {
		a.save(context.Background())
	}
}

func (a *App) staleAfterLocked() time.Duration {
	if twice := 2 * a.interval; twice > incidentStale {
		return twice
	}
	return incidentStale
}

func (a *App) openIncidentsLocked() []Incident {
	out := make([]Incident, 0, len(a.incidents))
	now := a.now()
	stale := a.staleAfterLocked()
	for key, in := range a.incidents {
		if now.Sub(in.LastSeen) > stale {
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

// SourceDisk names the data disk's incidents and its row in Status.
const SourceDisk = "disk"

// probeDisk watches the data directory: a filesystem about to refuse writes
// cannot persist the owner's work, which is an urgent event.
func (a *App) probeDisk(ctx context.Context) {
	if a.dataDir == "" {
		return
	}
	free, total, err := diskSpace(a.dataDir)
	if err != nil || total == 0 {
		a.mu.Lock()
		a.diskSource = Source{Name: "Data disk", Kind: SourceDisk, State: SourceUnavailable, Detail: "free space of " + a.dataDir + " cannot be read"}
		a.mu.Unlock()
		return
	}
	pct := 100 * float64(free) / float64(total)
	a.mu.Lock()
	a.diskSource = Source{Name: "Data disk", Kind: SourceDisk, State: SourceWatching,
		Detail: fmt.Sprintf("%s free of %s (%.0f%%) · %s", humanBytes(free), humanBytes(total), pct, a.dataDir)}
	a.mu.Unlock()
	const key = "disk.data"
	low := free < diskUrgentBytes || pct < diskUrgentPercent
	recovered := free >= 2*diskUrgentBytes && pct >= 2*diskUrgentPercent
	if low {
		title := fmt.Sprintf("Data disk almost full: %s free (%.1f%%)", humanBytes(free), pct)
		body := fmt.Sprintf("The filesystem holding the NusaShell data directory %s has %s free of %s (%.1f%%). When it fills, threads stop saving messages and the service can fail. Find what is filling it and act within your role.",
			a.dataDir, humanBytes(free), humanBytes(total), pct)
		_, _ = a.Emit(ctx, valueobject.NewSystemEvent(key, SourceDisk, enum.EventUrgent, title), body)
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

// TurnFinished hears every finished turn and decides in memory only: another
// room's turn feeds the failure streak of its runtime, and for an event turn
// of the resident or watch room it queues the report. The store reads —
// Info, Load, boundOrDefault, syncWorkspace, the inbox writes, the turn
// start, the chat list — all run on the delivery worker, in seal order, so
// this call never waits on the store. Streaks count outcomes in a row, so
// calls must come one at a time in the order turns ended — the hub's
// OnFinishedInOrder.
func (a *App) TurnFinished(convID, kind string, origin valueobject.TurnOrigin, _ bool, err error, fact valueobject.TurnFact) {
	if !a.refreshEnabled(context.Background()) {
		return
	}
	// Room roles come from the cached ids Ensure settled, never a store
	// read: the watch room's id is recovered by the tick's own watchRoom
	// calls, so the hook only ever compares what it already holds.
	a.mu.Lock()
	bossID, watchID := a.convID, a.watchID
	a.mu.Unlock()
	isWatch := convID != "" && watchID != "" && convID == watchID
	if convID != bossID && !isWatch {
		if a.watching(SourceThreads) {
			a.threadFinished(convID, kind, origin, err, fact)
		}
		return
	}
	if convID == bossID && a.bindings != nil {
		// The turn may have been the room's first, and so its first model.
		a.enqueueDeliver(deliverWork{shareModel: true})
	}
	if kind != "send" || origin.Kind != enum.TurnOriginEvent {
		return
	}
	if err != nil && !reportable(err) {
		return
	}
	a.enqueueDeliver(deliverWork{outcome: &outcomeWork{convID: convID, watch: isWatch, origin: origin, err: err, fact: fact}})
}

// resolveOccurrences closes one-off incidents whose latest sample the turn
// could have seen: anything reported at or before the event line started it.
func (a *App) resolveOccurrences(ctx context.Context, started time.Time) {
	a.mu.Lock()
	changed := false
	for key, in := range a.incidents {
		if in.Occurrence && !in.LastSeen.After(started) {
			delete(a.incidents, key)
			changed = true
		}
	}
	a.mu.Unlock()
	if changed {
		a.save(ctx)
	}
}

// NotifyOwner is NusaBoss's explicit report to its linked chats, from its
// own thread or from a heartbeat in the watch room. The chats are linked to
// the resident room, so the report goes out as that room's either way. The
// desktop alert follows the same urgency, while chat delivery is tracked and
// retried as every other report. It answers how many linked chats accepted a
// delivery record.
func (a *App) NotifyOwner(ctx context.Context, convID, text string, urgent bool) (int, error) {
	if !a.refreshEnabled(ctx) {
		return 0, bossOffError()
	}
	info, err := a.rooms.Info(ctx, convID)
	if err != nil {
		return 0, err
	}
	if !info.Role().NotifiesOwner() {
		return 0, errors.New("only NusaBoss can notify the owner's chats")
	}
	bossID := a.ConversationID()
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, errors.New("text is required")
	}
	if len([]rune(text)) > 2000 {
		return 0, errors.New("text must be at most 2000 characters")
	}
	count := 0
	if a.chats != nil {
		if links, err := a.chats.ListByConversation(ctx, bossID); err == nil {
			count = len(links)
		}
	}
	a.report(ctx, bossID, "", text, urgent)
	return count, nil
}

// DismissDelivery drops one tracked delivery, however it ended.
func (a *App) DismissDelivery(ctx context.Context, id string) error {
	a.mu.Lock()
	found := false
	kept := a.deliveries[:0]
	for _, d := range a.deliveries {
		if d.ID == id {
			found = true
			continue
		}
		kept = append(kept, d)
	}
	a.deliveries = kept
	a.mu.Unlock()
	if !found {
		return apperror.NewNotFoundError("delivery", nil)
	}
	a.save(ctx)
	return nil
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
// replayed. A record past its maximum age fails. The record reads "sending"
// on disk before the send is made, so a crash mid-send is never retried.
func (a *App) retryDeliveries(ctx context.Context) {
	a.retryMu.Lock()
	defer a.retryMu.Unlock()
	now := a.now()
	a.mu.Lock()
	var due []deliveryKey
	changed := false
	for _, d := range a.deliveries {
		if d.State != DeliveryPending {
			continue
		}
		if now.Sub(d.CreatedAt) > deliveryMaxAge {
			d.State, d.Reason, d.NextAt = DeliveryFailed, "the report aged out after "+deliveryMaxAge.String(), time.Time{}
			changed = true
			continue
		}
		if now.Before(d.NextAt) {
			continue
		}
		changed = true
		d.Attempts++
		due = append(due, keyOfDelivery(d))
	}
	a.mu.Unlock()
	for _, key := range due {
		if !a.sender.Available(key.channel) {
			a.mu.Lock()
			if d := a.deliveryByKeyLocked(key); d != nil && d.State == DeliveryPending {
				retry := d.Attempts - 1
				if retry < len(retryDelays) && now.Add(retryDelays[retry]).Sub(d.CreatedAt) <= deliveryMaxAge {
					d.NextAt = now.Add(retryDelays[retry])
					d.Reason = key.channel + " is not connected; retrying"
				} else {
					d.State, d.NextAt, d.Reason = DeliveryFailed, time.Time{}, key.channel+" stayed unavailable"
				}
			}
			a.mu.Unlock()
			continue
		}
		a.mu.Lock()
		d := a.deliveryByKeyLocked(key)
		if d == nil || d.State != DeliveryPending {
			a.mu.Unlock()
			continue
		}
		d.State, d.NextAt, d.Reason = DeliverySending, time.Time{}, ""
		a.mu.Unlock()
		a.save(ctx)
		sctx, cancel := context.WithTimeout(ctx, time.Minute)
		err := a.sender.Send(sctx, key.chat, key.text)
		cancel()
		a.mu.Lock()
		if d := a.deliveryByKeyLocked(key); d != nil && d.State == DeliverySending {
			if err != nil {
				d.State, d.Reason = DeliveryUnknown, "the send failed and may or may not have arrived: "+err.Error()
				a.log.Warn("NusaBoss report delivery outcome unknown", "channel", key.channel, "error", err)
			} else {
				d.State, d.Reason = DeliverySent, ""
			}
		}
		a.mu.Unlock()
	}
	if changed {
		a.save(ctx)
	}
}

// deliveryKey is the immutable identity of one delivery attempt. The worker
// re-finds the record under this key after every unlocked section instead of
// trusting a slice pointer that may no longer be anchored in state.
type deliveryKey struct {
	messageID string
	channel   string
	chatID    string
	thread    string
	text      string
	createdAt time.Time
	attempts  int
	chat      valueobject.ChatRef
}

func keyOfDelivery(d *drepo.BossDelivery) deliveryKey {
	return deliveryKey{messageID: d.MessageID, channel: d.Chat.Channel(), chatID: d.Chat.ChatID(), thread: d.Chat.Thread(),
		text: d.Text, createdAt: d.CreatedAt, attempts: d.Attempts, chat: d.Chat}
}

func (a *App) deliveryByKeyLocked(key deliveryKey) *drepo.BossDelivery {
	for _, d := range a.deliveries {
		if keyOfDelivery(d) == key {
			return d
		}
	}
	return nil
}

// Status answers the state the web shows.
func (a *App) Status() Status {
	enabled := a.refreshEnabled(context.Background())
	off := a.dropUnwatched(context.Background())
	binding, needsModel := a.heartbeatBinding(context.Background())
	a.mu.Lock()
	defer a.mu.Unlock()
	ws := ""
	beat := a.beat
	beat.Binding, beat.NeedsModel = binding, needsModel
	if cfg, err := a.settings(); err == nil {
		ws, _ = cfg.WorkspaceDir()
		// The switch and the interval are what Settings holds now; the next
		// tick moves the schedule to match.
		beat.On, beat.Interval = cfg.HeartbeatOn(), time.Duration(cfg.HeartbeatInterval).String()
		if !beat.On {
			beat.NextAt = time.Time{}
		}
	}
	out := Status{Enabled: enabled, WatchRoomID: a.watchID, ConversationID: a.convID, Workspace: ws, WorkspaceError: a.wsError, Heartbeat: beat,
		Incidents: a.openIncidentsLocked(), Deliveries: []Delivery{}, Sources: []Source{}}
	for _, d := range slices.Backward(a.deliveries) {

		out.Deliveries = append(out.Deliveries, Delivery{ID: d.ID, MessageID: d.MessageID, Chat: d.Display, Channel: d.Chat.Channel(),
			State: d.State, Attempts: d.Attempts, Reason: d.Reason, CreatedAt: d.CreatedAt, NextAt: d.NextAt})
	}
	// Every source is listed from the first read on. One the loop has not
	// reached yet has no detail, and while NusaBoss is off none of them
	// watches: a reading from before the switch would pass for a live one.
	disk, crash := a.diskSource, a.crashSource
	if disk.Kind == "" && a.dataDir != "" {
		disk = Source{Name: "Data disk", Kind: SourceDisk, State: SourceWatching}
	}
	if crash.Kind == "" && a.crashes != nil {
		crash = Source{Name: a.crashes.Name(), Kind: SourceCrash, State: SourceWatching}
	}
	if !enabled || off[SourceDisk] {
		disk.State, disk.Detail = SourceOff, ""
	}
	if !enabled || off[SourceCrash] {
		crash.State, crash.Detail = SourceOff, ""
	}
	// Every finished turn and automation run reaches the app; the switches
	// decide whether they are counted.
	turns := Source{Name: "Failing turns", Kind: "turns", State: SourceWatching,
		Detail: fmt.Sprintf("A provider or agent failing %d turns in a row, or an automation failing %d runs", threadFailingAfter, threadFailingAfter)}
	if !enabled || off[SourceThreads] {
		turns.State = SourceOff
	}
	for _, src := range []Source{disk, crash, turns} {
		if src.Kind != "" {
			out.Sources = append(out.Sources, src)
		}
	}
	return out
}
