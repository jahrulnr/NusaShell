// Package appconversation is the broker between callers and per-room
// workers: it owns the worker map, submits jobs, and handles worker
// lifecycle (idle eviction, delete teardown). The use-case bodies live in
// application/job — this package only routes work to a room.
//
// Concurrency model: each conversation is owned by one worker.Worker — a
// per-room serial executor. Send queues FIFO; Edit, Resume, and Delete
// preempt — they interrupt the running job and cut ahead of the wait
// line. Edit rewrites history; Resume continues it so a retry keeps the
// work the failed turn already paid for. Delete retires the worker:
// queued jobs get 410, and submits racing the teardown get ErrClosed and
// are reposted onto the fresh worker the next post spawns — a job that
// arrives after

// Shutdown rejects further posts, terminates every worker, and waits for
// their loops to exit without closing the repository.
package appconversation

import (
	"encoding/json"
	"log/slog"
	"slices"
	"time"

	"context"
	"errors"
	"fmt"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"sync"

	appcombo "github.com/jahrulnr/nusashell/application/combo"
	appjob "github.com/jahrulnr/nusashell/application/job"
	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/worker"
)

// queuedJob is what a room's worker runs: a worker.Job plus the result
// channel (Reply), room+worker binding (Bind), and preemption intent
// (IsPreempt) the broker attaches.
type queuedJob interface {
	worker.Job
	Reply(err error)
	Bind(convID string, w *worker.Worker)
	IsPreempt() bool
}

// ConversationApp is the broker. cfg is the normalized conversation
// config (mailbox size feeds the workers, turn limits ride inside deps);
// workers maps conversation id → its serial executor.
type ConversationApp struct {
	cfg         config.ConversationConfig
	configPath  string
	configStore config.Store
	// configGeneration orders overlapping reloads under mu: a refresh
	// publishes only while the generation it began under still stands, so
	// a slower earlier read retries instead of restoring an older snapshot.
	configGeneration uint64
	deps             appjob.Deps
	mu               sync.Mutex
	workers          map[string]*worker.Worker
	// turning counts the live turns per room: the gate a pick reads before it
	// decides to apply now or wait.
	turning map[string]int
	// folding counts the history folds running per room (BeginFold/EndFold):
	// the one signal the projection reads as "Compacting".
	folding map[string]int
	// machineTurns counts the consecutive completion turns that spend the wake
	// budget, and wakeQueued marks a room whose wake turn is queued or running: a
	// second one would read the same records twice. The records themselves live in
	// the room's sidecar, not here — they must outlive this process.
	wakeQueued   map[string]bool
	machineTurns map[string]int
	// wakeFailed holds occurrences in a failed wake batch. They stay readable
	// but cannot trigger another automatic turn by themselves.
	wakeFailed map[string]map[string]bool
	// continuePending marks rooms with an automatic continuation owed —
	// eligible but gated, cap-waiting, or already running. continueRunning
	// is the in-flight count the cap reads; continueActive is the
	// per-room at-most-once claim. See autocontinue.go.
	continuePending map[string]bool
	continueRunning int
	continueActive  map[string]bool
	// drainActive marks a room whose durable input head is being offered
	// to the worker right now — the drain's one-claim-per-room mark,
	// exclusive with the continuation's pending/active pair.
	drainActive map[string]bool
	// drainOffered names the replay job the drain last posted for each
	// room and that has not finished: the record stays waiting until that
	// job's own claim or hold lands, so a second offer in the gap would
	// post a duplicate whose resolve runs before its claim refuses it.
	drainOffered map[string]*appjob.Send
	// drainReserved counts the submissions of each room that are between
	// their acceptance commit and their own post — see reserveDrain.
	drainReserved map[string]int
	// importing reserves room ids for an in-flight import publication:
	// while marked, submit refuses new work for the room. roomAdmissions
	// counts the ordinary pre-submit paths already inside a room — an
	// owner-input acceptance, a report delete — which a reservation
	// refuses to overlap. Both lazy-init so literal test apps work.
	importing      map[string]bool
	roomAdmissions map[string]int
	// arrivals holds the latest input each room accepted in this process: a
	// steer its turn took or a message its queue took. See LastArrival.
	// queued holds the latest queued input alone, so a later steer cannot
	// overwrite what a parked wait still needs to see. See LastQueuedArrival.
	arrivals map[string]valueobject.InputArrival
	queued   map[string]valueobject.InputArrival
	// consumed remembers the parked pick a running turn took, by acceptedAt: the
	// projection stops offering it while that turn is in play, and EndTurn
	// releases it. A pick parked after the consumption has another acceptedAt
	// and stays visible.
	consumed map[string]time.Time
	// warmRooms holds each room's armed warm-cache timer — the fold or
	// keep-alive ping a finished turn's prompt cache earns before it
	// expires. Any admitted job but a Fork disarms it; only a settled turn
	// re-arms. Lazy-init so literal test apps work.
	warmRooms map[string]*warmRoom
	// completionTimers holds each room's armed completion-batch timer: the
	// finishes a burst reports wake the room once, after the window closes,
	// instead of spending a turn per arrival. Same lazy-init rule.
	completionTimers map[string]*time.Timer
	// steering maps a live turn id to the mailbox its send bound: the app owns
	// the mailbox, and a transport that names a turn reaches it here instead of
	// keeping one of its own. Cleared when the send returns.
	steering map[string]map[string]*appjob.SteeringInput
	// inputLocks serializes each input id's durable acceptance against its
	// recall — see lockInput. Keyed by inputId; entries are refcounted and
	// die with their last holder, so the map cannot grow without bound.
	inputLocks   sync.Map // inputId -> *inputLock
	inputLocksMu sync.Mutex

	uploads drepo.Uploads
	picks   drepo.Picks
	// mediaDescriptions remembers read_media's readings per room; a deleted
	// room must not leave the text it lifted from its files behind.
	mediaDescriptions dservice.MediaDescriptions
	shells            dservice.Shells
	containerShells   func(containerID string) dservice.Shells
	termHist          drepo.TerminalHistory
	// ownerTerms is the detachable owner-terminal registry; nil until the
	// first terminal use, so apps built without terminals still work.
	ownerTerms   *ownerTermRegistry
	views        drepo.ThreadViews
	channelLinks drepo.ChannelLink
	// skills, mcpNames, memories, automations and tickets feed reference search.
	skills      drepo.Skills
	mcpNames    func(context.Context) []string
	memories    drepo.Memories
	automations drepo.Automation
	tickets     TicketSource
	// feedbacks keeps the owner's ratings of replies; a deleted room
	// must not leave them behind.
	feedbacks drepo.MessageFeedbacks

	// changed hears of a room changing outside a turn (a reply's
	// delivery to a chat, a generated title), so open views reload it.
	changed []func(convID string)
	// onQueueChanged hears that a room's queue depth moved (an accepted
	// message landed, or the queue drained), so the room surface can name
	// how many wait. Nil announces nothing.
	onQueueChanged func(convID string)
	// liveTurns tells whether a transport turn is in progress in a room; the
	// hub owns that fact. Nil reads every room as idle.
	liveTurns func(convID string) bool
	// utility names the model for small tasks (thread titles); read on
	// each use, an empty role turns them off.
	utility func() UtilityRole
	// utilityWorkspace is the throwaway directory a utility agent's
	// one-shot session works in; empty leaves the agent its own default.
	utilityWorkspace string

	shuttingDown bool
	shutdownDone chan struct{}
	// stopGrace bounds how long Shutdown waits for the rooms' workers to
	// unwind before naming the ones it leaves behind.
	stopGrace time.Duration
	workerWG  sync.WaitGroup
}

func New(
	convs drepo.Conversation,
	providers drepo.Provider,
	environments map[enum.Environment]appjob.EnvironmentDriver,
	cfg config.Config,
	configStore config.Store,
	configPath string,
	terminals dservice.TerminalSessions,
	summaryTool dservice.Tool,
	opts ...Option,
) *ConversationApp {
	// Normalize once at the boundary — invalid values clamp and zeros
	// pull their `default` tag, so every downstream read trusts the
	// value.
	ccfg := cfg.Conversation
	ccfg.Normalize()
	app := &ConversationApp{
		cfg:         ccfg,
		configStore: configStore,
		configPath:  configPath,
		deps: appjob.Deps{
			Convs:        convs,
			Providers:    providers,
			Environments: environments,
			Config:       ccfg,
			Models:       cfg.Models,
			// A new thread starts on this effort: spawns and automations have
			// no picker to send one, so the setting is their only source.
			ThreadsEffort: cfg.Models.Threads.Effort,
			Terminals:     terminals,
			SummaryTool:   summaryTool,
			// Provider rooms ask the owner through ask_owner even with
			// no agent runtime registered, so the broker is not an
			// agent-only collaborator.
			Elicitations: appjob.NewElicitations(appjob.OwnerAnswerTimeout),
			LiveActivity: appjob.NewLiveActivity(),
			RunningCalls: appjob.NewRunningCalls(),
		},
		workers:         map[string]*worker.Worker{},
		turning:         map[string]int{},
		consumed:        map[string]time.Time{},
		steering:        map[string]map[string]*appjob.SteeringInput{},
		wakeQueued:      map[string]bool{},
		continuePending: map[string]bool{},
		continueActive:  map[string]bool{},
		drainActive:     map[string]bool{},
		drainOffered:    map[string]*appjob.Send{},
		drainReserved:   map[string]int{},
		importing:       map[string]bool{},
		roomAdmissions:  map[string]int{},
		arrivals:        map[string]valueobject.InputArrival{},
		queued:          map[string]valueobject.InputArrival{},
		machineTurns:    map[string]int{},
		stopGrace:       10 * time.Second,
	}
	// The turn claim is the app's own: a job reports the room busy for exactly
	// as long as its turn runs, which is what a pick has to respect.
	app.deps.Turns = app
	app.deps.Sides = app
	app.deps.Log = slog.Default()
	// The hooks of agent rooms need a registry beyond one call: the live
	// turn's snapshot and the context waiting for the next prompt
	// (ADR-0023 §8). It lives in memory with the app.
	app.deps.HookRooms = appjob.NewHookRooms()
	app.deps.Heads = appjob.NewRoomHeads()
	// A job-side queue transition — hold, persist, purge — announces the
	// room's queue exactly like an app-side one does.
	app.deps.InputQueueChanged = app.notifyQueue
	// A line the room already wrote reaches a following turn through the same
	// accept path: the job carries the record, so no second line is written.
	app.deps.FollowUp = func(convID string, rec entity.Message) error {
		// A system event keeps its own origin on the turn it reaches, so the
		// follow-up is reported as the event it is — not as a completion. A
		// board wake is the exception: its origin is the board, never the
		// resident assistant's event stream.
		origin := valueobject.TurnOrigin{Kind: enum.TurnOriginCompletion}
		if e := rec.Event(); e.Set() {
			origin = valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: e.Source}
			if e.Source == valueobject.EventSourceBoard {
				origin = valueobject.TurnOrigin{Kind: enum.TurnOriginBoard}
			}
		}
		_, err := app.Enqueue(context.Background(), convID, "", "", rec.Content(), rec.Attachments(),
			appjob.SendOptions{Origin: origin, AcceptedRecord: &rec})
		return err
	}
	app.deps.Completions = app
	// Waiting text its turn never reached becomes the next turn through the
	// same accept path — one waiting room, and the caller decides nothing.
	app.deps.NextTurn = app.NextTurn
	// A harness turn that leaves a warm prompt cache arms the room's warm
	// timer — a fold, or a keep-alive ping while it waits on its own
	// background work — through this hook; nil deps (tests) simply never
	// call it.
	app.deps.CacheWarm = app.armWarmRoom
	app.deps.SlowDown = app.liveSlowDown
	for _, opt := range opts {
		opt(app)
	}
	// A deleted thread's owner terminals die with it.
	app.OnDeleted(func(convID string) {
		app.terms().killPlace("c:" + convID)
		app.deps.HookRooms.Forget(convID)
		app.deps.Heads.Forget(convID)
	})
	return app
}

// WithSSHEnvironments sets how a room bound to a saved SSH target gets its
// environment.
func WithSSHEnvironments(driver func(ctx context.Context, targetID string) (appjob.EnvironmentDriver, error)) Option {
	return func(app *ConversationApp) { app.deps.SSH = driver }
}

// WithDockerEnvironments sets how a room that works in a container gets its
// environment.
func WithDockerEnvironments(driver func(ctx context.Context, containerID string) (appjob.EnvironmentDriver, error)) Option {
	return func(app *ConversationApp) { app.deps.Docker = driver }
}

// WithUtilityWorkspace names the throwaway directory a utility agent's
// one-shot sessions work in — outside every thread's folders.
func WithUtilityWorkspace(dir string) Option {
	return func(app *ConversationApp) { app.utilityWorkspace = dir }
}

// WithModelCalls registers the telemetry store an agent turn records
// its model_calls row into (provider calls record through their
// adapters, wired from the same store).
func WithModelCalls(calls drepo.ModelCalls) Option {
	return func(app *ConversationApp) { app.deps.Calls = calls }
}

// WithProjects registers the project store: rooms in a project work in its
// folders, and rooms can move between projects.
func WithProjects(projects drepo.Project) Option {
	return func(app *ConversationApp) { app.deps.Projects = projects }
}

// WithLocalGate registers the local-models-only admission check
// (ADR-0021): resolveProvider asks it before a room's turn reaches a
// provider. Nil leaves every room unchecked.
func WithLocalGate(gate appjob.LocalGate) Option {
	return func(app *ConversationApp) { app.deps.LocalGate = gate }
}

// WithLearnedSkillsDir registers the learned skill root's absolute path —
// the folder the learned-skills rule names on this machine.
func WithLearnedSkillsDir(dir string) Option {
	return func(app *ConversationApp) { app.deps.LearnedSkillsDir = dir }
}

// WithBoard registers the ticket store a send reads ticket bodies from
// when it stamps a ticket reference's skill hints.
func WithBoard(board drepo.Board) Option {
	return func(app *ConversationApp) { app.deps.Board = board }
}

// WithToolOutputs lets a turn write the files a room owns beside its
// record.
func WithToolOutputs(outputs drepo.ToolOutput) Option {
	return func(app *ConversationApp) { app.deps.ToolOutputs = outputs }
}

// WithFusions lets rooms lead the fusion the owner picked for them.
func WithFusions(fusions drepo.Fusion) Option {
	return func(app *ConversationApp) { app.deps.Fusions = fusions }
}

// WithCombos lets a room, a fusion side, and the utility role run on a model
// combo.
func WithCombos(combos *appcombo.Catalog) Option {
	return func(app *ConversationApp) { app.deps.Combos = combos }
}

// WithModelInputs sets the public model database lookup the fusion side
// notes fall back to; nil knows nothing.
func WithModelInputs(lookup func(ctx context.Context, modelID string) (match string, inputs []enum.Modality)) Option {
	return func(app *ConversationApp) { app.deps.ModelInputs = lookup }
}

// WithHooks registers the lifecycle hooks (ADR-0023): the port that answers
// the hook set a turn starts from — the owner's file with the plugins the
// owner allowed (§9) — the runner that executes its commands on this host,
// and the storage root a hook works in when the thread's folder is not on
// this machine. Nil hooks or a nil runner leaves every turn on no hooks.
func WithHooks(hooks drepo.TurnHooks, runner dservice.HookRunner, storageDir string) Option {
	return func(app *ConversationApp) {
		app.deps.Hooks = hooks
		app.deps.HookRunner = runner
		app.deps.StorageDir = storageDir
	}
}

// WithPersonas lets rooms run the persona the owner picked for them.
func WithPersonas(personas drepo.Persona) Option {
	return func(app *ConversationApp) { app.deps.Personas = personas }
}

// WithLearnedBlocks lets rooms receive the learned about/style blocks the
// nightly pass maintains.
func WithLearnedBlocks(blocks func(ctx context.Context) (about, style string, err error)) Option {
	return func(app *ConversationApp) { app.deps.LearnedBlocks = blocks }
}

// WithMedia lets studio rooms generate through explicitly bound media
// models and gives their default workspace the boss workspace root.
func WithMedia(media appjob.StudioMedia, studioRoot func() (string, error)) Option {
	return func(app *ConversationApp) {
		app.deps.Media = media
		app.deps.StudioRoot = studioRoot
	}
}

// WithChatWorkspaceRoot names the root each linked chat's room keeps its
// own folder under (chats.workspace), read on use so a Settings change
// reaches the next turn. It is what makes a room's own chat folder host
// its turn and resolve the policy's "@room" folder grant.
func WithChatWorkspaceRoot(root func() (string, error)) Option {
	return func(app *ConversationApp) { app.deps.ChatWorkspaceRoot = root }
}

// WithChannelLinks lets binding-health previews choose the same role a
// channel-born room's interactive send would use.
func WithChannelLinks(links drepo.ChannelLink) Option {
	return func(app *ConversationApp) { app.channelLinks = links }
}

// WithInputs wires the durable acceptance queue (ADR-0006): every owner
// submission commits its record before its ack, and the room's worker
// claims records as it runs them.
func WithInputs(q drepo.InputQueue) Option {
	return func(app *ConversationApp) { app.deps.Inputs = q }
}

// WithContacts wires the contact access use case channel turns re-resolve
// and quota against at execution time.
func WithContacts(contacts appjob.ContactAccess) Option {
	return func(app *ConversationApp) { app.deps.Contacts = contacts }
}

// WithCredentials wires the provider credential seam turns resolve bearer
// material through — api key or refreshed account sign-in.
func WithCredentials(credentials appprovider.CredentialResolver) Option {
	return func(app *ConversationApp) { app.deps.Credentials = credentials }
}

// UseGuard sets the guard use case the jobs judge contacts' turns with
// (ADR-0015 §4). It is composed after the app (it needs the live config
// and the audit store), so it arrives by setter, not a constructor
// option. Nil leaves checkpoints fail-closed: they deny.
func (app *ConversationApp) UseGuard(g appjob.GuardChecker) {
	app.mu.Lock()
	app.deps.Guard = g
	app.mu.Unlock()
}

// UseChannelProgress wires the channel progress sink a channel turn's
// mid-answer text stretches report to (ADR-0015 §9). It is composed after
// the app like the guard; nil reports nothing.
func (app *ConversationApp) UseChannelProgress(fn func(convID string, fact valueobject.ChannelTurnFact, text string)) {
	app.mu.Lock()
	app.deps.ChannelProgress = fn
	app.mu.Unlock()
}

// UseChannelRefused wires the sink that tells a chat its message was refused
// by a hook after a running turn took it (ADR-0023 §6).
func (app *ConversationApp) UseChannelRefused(fn func(source valueobject.ChatSource)) {
	app.mu.Lock()
	app.deps.ChannelRefused = fn
	app.mu.Unlock()
}

// UseBrowser sets the browser port browser_tab references resolve
// against at send. It is composed after the app like the guard; nil
// leaves every tab reference closed — the client's URL is kept and the
// send still runs.
func (app *ConversationApp) UseBrowser(b dservice.Browser) {
	app.mu.Lock()
	app.deps.Browser = b
	app.mu.Unlock()
}

// UseAgentPages sets the browser use case's page watcher: a qualifying
// web turn's local servers open in the thread's tab. Nil watches nothing.
func (app *ConversationApp) UseAgentPages(p dservice.AgentPages) {
	app.mu.Lock()
	app.deps.AgentPages = p
	app.mu.Unlock()
}

// OnDeleted adds fn to run after a room is deleted. Use cases built
// after the broker (chat channels) register here to drop what they keep
// about the room.
func (app *ConversationApp) OnDeleted(fn func(convID string)) {
	app.mu.Lock()
	prev := app.deps.OnDeleted
	app.deps.OnDeleted = func(convID string) {
		if prev != nil {
			prev(convID)
		}
		fn(convID)
	}
	app.mu.Unlock()
}

// OnCompacted adds fn to run after a room's history is compacted, with the
// messages the compaction sealed. fn must not block: it runs inside the
// room's turn.
func (app *ConversationApp) OnCompacted(fn func(convID string, sealed []entity.Message)) {
	app.mu.Lock()
	prev := app.deps.OnCompacted
	app.deps.OnCompacted = func(convID string, sealed []entity.Message) {
		if prev != nil {
			prev(convID, sealed)
		}
		fn(convID, sealed)
	}
	app.mu.Unlock()
}

// OnChanged registers fn to hear of a room changing outside a turn.
func (app *ConversationApp) OnChanged(fn func(convID string)) {
	app.mu.Lock()
	app.changed = append(app.changed, fn)
	app.mu.Unlock()
}

// RecordDelivery records a reply's trip to a chat on its message — the
// files that went with it and the chat's receipt — and tells open views.
func (app *ConversationApp) RecordDelivery(ctx context.Context, convID, msgID string, files []valueobject.Attachment, receipt valueobject.Receipt) error {
	if err := app.depsSnapshot().Convs.RecordDelivery(ctx, convID, msgID, files, receipt); err != nil {
		return err
	}
	app.notifyChanged(convID)
	return nil
}

// RecordDeliveryFailure notes on a reply a chat that refused it, and tells
// open views — the room must show the loss, not an unanswered silence.
func (app *ConversationApp) RecordDeliveryFailure(ctx context.Context, convID, msgID string, failure valueobject.DeliveryFailure) error {
	if err := app.depsSnapshot().Convs.RecordDeliveryFailure(ctx, convID, msgID, failure); err != nil {
		return err
	}
	app.notifyChanged(convID)
	return nil
}

func (app *ConversationApp) notifyChanged(convID string) {
	app.mu.Lock()
	hooks := slices.Clone(app.changed)
	app.mu.Unlock()
	for _, fn := range hooks {
		fn(convID)
	}
}

// UseApprovalRules sets where rooms' "always allow" answers are kept.
func (app *ConversationApp) UseApprovalRules(rules drepo.ApprovalRule) {
	app.mu.Lock()
	app.deps.ApprovalRules = rules
	app.mu.Unlock()
}

// ApprovalRules lists a room's "always allow" rules.
func (app *ConversationApp) ApprovalRules(ctx context.Context, convID string) ([]aggregate.ApprovalRule, error) {
	deps := app.depsSnapshot()
	if deps.ApprovalRules == nil {
		return nil, nil
	}
	return deps.ApprovalRules.List(ctx, convID)
}

// DeleteApprovalRule forgets one, so the agent asks again.
func (app *ConversationApp) DeleteApprovalRule(ctx context.Context, convID, id string) error {
	deps := app.depsSnapshot()
	if deps.ApprovalRules == nil {
		return apperror.NewNotFoundError("approval rule "+id, nil)
	}
	return deps.ApprovalRules.Delete(ctx, convID, id)
}

// UseMCPServers sets the tool servers an agent gets in each room. fusionID
// is the fusion the room leads on this turn per the in-memory aggregate —
// it can precede the first save of a pre-created unbound room using
// FusionFirstBinding. The release func, when non-nil, ends any scoped grant
// the call minted.
func (app *ConversationApp) UseMCPServers(fn func(ctx context.Context, convID, fusionID string) ([]dservice.MCPServer, func())) {
	app.mu.Lock()
	app.deps.MCPServers = fn
	app.mu.Unlock()
}

// GuardRelayedCall is the per-call guard the HTTP MCP relay asks before a
// contact-scoped turn's bundled call runs: "" lets it run, anything else
// is the refusal the agent reads as the call's failed result.
func (app *ConversationApp) GuardRelayedCall(ctx, turn context.Context, server, tool string, args json.RawMessage) string {
	return app.depsSnapshot().GuardRelayedCall(ctx, turn, server, tool, args)
}

// RelayedToolHooks runs the owner's tool hooks around one relayed MCP call
// (ADR-0023 §8): the room's live turn's snapshot, or the owner's file read
// fresh when no turn runs.
func (app *ConversationApp) RelayedToolHooks(ctx, turn context.Context, convID, server, tool string, args json.RawMessage) (string, func(string, bool) string) {
	return app.depsSnapshot().RelayedToolHooks(ctx, turn, convID, server, tool, args)
}

// Option configures optional collaborators at construction.
type Option func(*ConversationApp)

// WithNetworkProbe registers host connectivity probing for provider turns.
func WithNetworkProbe(network dservice.NetworkProbe) Option {
	return func(app *ConversationApp) {
		app.deps.Network = network
	}
}

// WithAgents registers the agent runtime: rooms bound to a configured
// agent run their turns through it, and their permission requests wait in
// a broker the owner answers through Approve.
func WithAgents(agents drepo.Agent, catalog drepo.AgentCatalogStore, runtime dservice.AgentRuntime) Option {
	return func(app *ConversationApp) {
		app.deps.Agents = agents
		app.deps.AgentCatalog = catalog
		app.deps.AgentRuntime = runtime
		app.deps.Approvals = appjob.NewApprovals()
	}
}

// refreshConfig reloads live settings once for the use about to run. A
// failed reload keeps the last good values, matching post's existing rule.
// configGeneration orders overlapping reloads: one whose read began before
// a newer publish re-reads rather than restoring the older snapshot.
func (app *ConversationApp) refreshConfig() {
	if app.configPath == "" {
		return
	}
	for {
		app.mu.Lock()
		generation := app.configGeneration
		app.mu.Unlock()

		var fresh config.Config
		if err := fresh.Load(app.configStore, app.configPath); err != nil {
			return
		}
		ccfg := fresh.Conversation
		ccfg.Normalize()

		app.mu.Lock()
		if app.configGeneration != generation {
			app.mu.Unlock()
			continue
		}
		app.cfg = ccfg
		app.deps.Config = ccfg
		app.deps.Models = fresh.Models
		app.deps.ThreadsEffort = fresh.Models.Threads.Effort
		app.configGeneration++
		app.mu.Unlock()
		return
	}
}

// liveSlowDown reads conversation.slow_down from the config file on every
// call: running turns follow it, and the CLI writes the file from another
// process. A failed read keeps the last good value.
func (app *ConversationApp) liveSlowDown() time.Duration {
	var fresh config.Config
	if app.configPath != "" && fresh.Load(app.configStore, app.configPath) == nil {
		ccfg := fresh.Conversation
		ccfg.Normalize()
		return time.Duration(ccfg.SlowDown)
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	return time.Duration(app.cfg.SlowDown)
}

// depsSnapshot returns a shallow copy of deps under app.mu so entry points
// do not read app.deps concurrently with the reload inside post.
func (app *ConversationApp) depsSnapshot() appjob.Deps {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.deps
}

// post enqueues a job on the room's worker, spawning one on demand.
// Preempt jobs (edit, delete) cut the line and interrupt whatever runs;
// ordinary jobs append FIFO. Posting stays under app.mu through Submit so
// Shutdown has a clear boundary between accepted and rejected work. A
// submit racing a worker's teardown gets ErrClosed — respawn and retry.
// post enqueues a job on the room's worker and answers the refusal, if any:
// nil means the worker accepted it. A job accepted here may still fail later —
// post only reports admission, never the turn's outcome. Its caller waits on
// the job, so a post from the room's own running job is refused.
func (app *ConversationApp) post(convID string, j queuedJob) (int, error) {
	return app.submit(convID, j, false, nil)
}

// admit enqueues a job its caller never waits on. Queuing behind the running
// job cannot deadlock, so the room's own turn may hand work onward — the
// steer its final answer never reached becomes the next turn this way.
func (app *ConversationApp) admit(convID string, j queuedJob) (int, error) {
	return app.submit(convID, j, true, nil)
}

// errRoomBusy refuses a guarded post: the room's worker had work at the
// moment of the enqueue. The job was never admitted, so the caller unclaims
// whatever it spent and the work waits for the next idle.
var errRoomBusy = errors.New("conversation room is busy")

// postIdle enqueues a machine-initiated job — a completion wake, an
// automatic continuation — only while the room's worker is idle at the
// enqueue itself. The busy read and the queueing are one critical section:
// a job that landed after the caller's earlier check cannot slip this turn
// into a room that just became busy, where a preempt job would cut it.
func (app *ConversationApp) postIdle(convID string, j queuedJob) (int, error) {
	return app.submit(convID, j, false, func(w *worker.Worker) bool {
		return w.Depth() > 0 || w.Running() != nil
	})
}

// warmRoom is a room whose prompt cache a finished turn left warm, with the
// timer that acts on it shortly before it expires: a fold, or a ping while
// the room waits for its own background work.
type warmRoom struct {
	timer *time.Timer
	// ctx ends when the room moves or the server stops; it cuts a ping in
	// flight.
	ctx    context.Context
	cancel context.CancelFunc
	pings  int
}

// disarmWarmRoomLocked retires a room's warm entry under app.mu: the timer
// stops, an in-flight ping's context dies, and the map forgets it.
func (app *ConversationApp) disarmWarmRoomLocked(convID string) {
	room := app.warmRooms[convID]
	if room == nil {
		return
	}
	room.timer.Stop()
	room.cancel()
	delete(app.warmRooms, convID)
}

// armWarmRoom is the job layer's CacheWarm hook: a harness turn ended with
// a warm prompt cache, so the room's fold — or keep-alive ping — is armed
// for just before that cache expires. The lead is the same live config
// submit refreshes, and a deadline already past — or a shutdown in
// progress — arms nothing. A new arm replaces the room's pending one: the
// latest turn's cache is the one worth keeping.
func (app *ConversationApp) armWarmRoom(convID string, warm appjob.WarmCache) {
	app.refreshConfig()
	app.mu.Lock()
	defer app.mu.Unlock()
	app.disarmWarmRoomLocked(convID)
	if app.shuttingDown {
		return
	}
	fireAt := warm.ExpiresAt.Add(-time.Duration(app.cfg.IdleCompactLead))
	if !fireAt.After(time.Now()) {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	room := &warmRoom{ctx: ctx, cancel: cancel}
	room.timer = time.AfterFunc(time.Until(fireAt), func() {
		app.warmRoomFire(convID, room, warm)
	})
	if app.warmRooms == nil {
		app.warmRooms = map[string]*warmRoom{}
	}
	app.warmRooms[convID] = room
}

// warmRoomFire runs one armed warm-cache deadline. The entry must still be
// the room's own — a job admitted since the arm disarmed it — and the cache
// must not already be gone: the monotonic clock stops while the computer
// sleeps, so the wall clock decides, for the fold as much as for the ping.
// With no background work pending the fold runs exactly as an idle
// compaction always did; while the room waits on work that will wake it,
// the cache is kept warm by ping instead, up to warm.MaxPings times, and
// the last armed fire still folds if the work ended meanwhile.
func (app *ConversationApp) warmRoomFire(convID string, room *warmRoom, warm appjob.WarmCache) {
	app.mu.Lock()
	if app.warmRooms[convID] != room {
		app.mu.Unlock()
		return
	}
	if !warm.ExpiresAt.Round(0).After(time.Now().Round(0)) {
		app.disarmWarmRoomLocked(convID)
		app.mu.Unlock()
		return
	}
	app.mu.Unlock()

	if !app.awaitsBackground(convID) {
		app.mu.Lock()
		current := app.warmRooms[convID] == room
		if current {
			app.disarmWarmRoomLocked(convID)
		}
		app.mu.Unlock()
		if !current || !warm.Foldable {
			return
		}
		res := make(chan error, 1)
		j := &appjob.Compact{Ctx: context.Background(), Idle: true}
		j.Result = res
		if _, err := app.postIdle(convID, j); err != nil {
			log := app.depsSnapshot().Log
			if log == nil {
				log = slog.Default()
			}
			log.Debug("idle compaction not posted", "conversation", convID, "err", err)
			return
		}
		go func() {
			err := <-res
			log := app.depsSnapshot().Log
			if log == nil {
				log = slog.Default()
			}
			if err != nil {
				log.Info("idle compaction skipped", "conversation", convID, "err", err)
				return
			}
			log.Info("idle compaction", "conversation", convID)
		}()
		return
	}

	// The room waits on its own background work: the fold would trade the
	// detail its next step needs for one cache write, so the cache is kept
	// warm by pinging the last request back instead — while the config,
	// the ping budget, and an idle worker all allow it.
	app.refreshConfig()
	log := app.depsSnapshot().Log
	if log == nil {
		log = slog.Default()
	}
	app.mu.Lock()
	if app.warmRooms[convID] != room {
		app.mu.Unlock()
		return
	}
	keepAlive := app.cfg.CacheKeepAlive
	w := app.workers[convID]
	workerBusy := w != nil && (w.Running() != nil || w.Depth() > 0)
	if warm.Ping == nil || keepAlive != "on" || room.pings >= warm.MaxPings || workerBusy {
		app.disarmWarmRoomLocked(convID)
		app.mu.Unlock()
		log.Info("idle compaction held: background work will wake the room", "conversation", convID)
		return
	}
	app.mu.Unlock()

	expiresAt, err := warm.Ping(room.ctx)
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.warmRooms[convID] != room {
		return
	}
	if err != nil {
		app.disarmWarmRoomLocked(convID)
		log.Info("prompt cache keep-alive stopped", "conversation", convID, "err", err)
		return
	}
	room.pings++
	log.Info("prompt cache kept warm", "conversation", convID, "pings", room.pings)
	fireAt := expiresAt.Add(-time.Duration(app.cfg.IdleCompactLead))
	if !fireAt.After(time.Now()) {
		app.disarmWarmRoomLocked(convID)
		return
	}
	next := warm
	next.ExpiresAt = expiresAt
	room.timer = time.AfterFunc(time.Until(fireAt), func() {
		app.warmRoomFire(convID, room, next)
	})
}

// awaitsBackground reports whether work this room started will wake it with a
// result: a live exec session opened with wake, a sidekick still working, or a
// finish the room has not read yet. Such a room is in the middle of its task,
// so folding it away trades the detail its next step needs for one cache
// write. A session that never asked to wake the room (a dev server) does not
// count: nothing says the room is coming back for it.
func (app *ConversationApp) awaitsBackground(convID string) bool {
	deps := app.depsSnapshot()
	if deps.Terminals != nil {
		for _, s := range deps.Terminals.Live(convID) {
			if s.Wake {
				return true
			}
		}
	}
	if len(app.PendingCompletions(convID)) > 0 {
		return true
	}
	for _, role := range enum.SideRoles() {
		side, ok, err := app.SideRoom(context.Background(), convID, role)
		if err != nil || !ok {
			continue
		}
		app.mu.Lock()
		w := app.workers[side.ID]
		app.mu.Unlock()
		if w != nil && (w.Running() != nil || w.Depth() > 0) {
			return true
		}
	}
	return false
}

func (app *ConversationApp) submit(convID string, j queuedJob, detached bool, refuseIf func(*worker.Worker) bool) (int, error) {
	app.refreshConfig()
	for {
		app.mu.Lock()
		// Any admitted job but a Fork retires the room's armed warm entry:
		// the room is about to move, so the cache the timer was armed for
		// is no longer the one the next turn reads. A Fork only copies
		// history — the room's own cache stays warm.
		if _, fork := j.(*appjob.Fork); !fork {
			app.disarmWarmRoomLocked(convID)
		}
		deps := app.deps
		cfg := app.cfg
		switch x := j.(type) {
		case *appjob.Send:
			x.Deps = deps
		case *appjob.Edit:
			x.Deps = deps
		case *appjob.Resume:
			x.Deps = deps
		case *appjob.Delete:
			x.Deps = deps
		case *appjob.DetachSide:
			x.Deps = deps
		case *appjob.Compact:
			x.Deps = deps
		case *appjob.Clear:
			x.Deps = deps
		case *appjob.Fork:
			x.Deps = deps
		case *appjob.Annotate:
			x.Deps = deps
		case *appjob.Wake:
			x.Deps = deps
		case *appjob.AgentFollow:
			x.Deps = deps
		}
		if app.shuttingDown {
			app.mu.Unlock()
			refusal := apperror.New(503, "conversation application is shutting down", nil)
			j.Reply(refusal)
			return 0, refusal
		}
		// An import reservation owns the room until it publishes: no new
		// work may queue behind it. Guarded machine posts get the same
		// busy identity a busy worker gives so they retry at the next
		// idle; public posts get the coded refusal.
		if app.importing[convID] {
			app.mu.Unlock()
			if refuseIf != nil {
				return 0, errRoomBusy
			}
			refusal := importBusy(convID)
			j.Reply(refusal)
			return 0, refusal
		}
		w := app.workers[convID]
		if w == nil || w.Dead() {
			w = worker.New(worker.Options{
				QueueCap: cfg.MailboxCap,
				OnIdle: func(idle *worker.Worker) {
					// The queue drained: the room's surface goes back to
					// zero waiting, read from the queue itself.
					app.notifyQueue(convID)
					app.evict(convID, idle)
					// A record that arrived while the room worked had no turn
					// to read it; the room going idle is what retries. The
					// record waited, not the room. idle names the worker that
					// settled — a replacement already running is not settled.
					app.wakeIfPending(convID, idle)
					// An interrupted turn the room is owed may continue now
					// that nothing runs — the same idle moment retries it.
					app.continueIfEligible(convID, idle)
					// Accepted owner inputs drain last: only when the room
					// is idle and no continuation claimed it (ADR-0006 §3).
					app.drainIfPending(convID)
				},
				OnTerminate: func(term *worker.Worker, drained []worker.Job) {
					// A self-terminated worker (a delete job retired it):
					// queued jobs die with the room — 410 Gone — and the
					// map entry goes, so the next post spawns a fresh
					// worker.
					gone := apperror.New(410, "conversation deleted", fmt.Errorf("room %s removed", convID))
					for _, j := range drained {
						if aj, ok := j.(queuedJob); ok {
							aj.Reply(gone)
						}
					}
					app.mu.Lock()
					if app.workers[convID] == term {
						delete(app.workers, convID)
					}
					app.mu.Unlock()
				},
			})
			app.workerWG.Add(1)
			go func(w *worker.Worker) {
				<-w.Done()
				app.workerWG.Done()
			}(w)
			app.workers[convID] = w
		}

		// An event handler runs on the worker's own goroutine — a
		// synchronous same-room post from inside it would queue behind
		// the very job hosting the handler and deadlock until the
		// caller's ctx dies. Refuse instead; the handler must defer the
		// intent to its own goroutine. A detached job has no waiter.
		if !detached && w.OnWorkerGoroutine() {
			app.mu.Unlock()
			refusal := apperror.New(409, "cannot post to a conversation from inside its own turn", fmt.Errorf("reentrant same-room post on %s", convID))
			j.Reply(refusal)
			return 0, refusal
		}

		// The guarded post re-reads the room under this same hold: nothing
		// can enqueue between the check and the submit, so a machine turn
		// never lands behind — or preempts — work that arrived since the
		// caller looked.
		if refuseIf != nil && refuseIf(w) {
			app.mu.Unlock()
			return 0, errRoomBusy
		}
		j.Bind(convID, w)
		var err error
		position := 0
		if j.IsPreempt() {
			err = w.Preempt(j)
		} else {
			position, err = w.SubmitWithPosition(j)
		}
		app.mu.Unlock()

		switch {
		case errors.Is(err, worker.ErrClosed):
			continue
		case errors.Is(err, worker.ErrFull):
			refusal := apperror.New(429, "conversation queue full", fmt.Errorf("mailbox capacity %d", cfg.MailboxCap))
			j.Reply(refusal)
			return 0, refusal
		}
		return position, nil
	}
}

// evict retires an idle worker — called by the worker's OnIdle hook and
// from paths that discover an idle worker (e.g. Cancel finding nothing
// running). Anything submitted in the race window lands in Terminate's
// drain and is reposted onto the successor worker.
func (app *ConversationApp) evict(convID string, w *worker.Worker) {
	app.mu.Lock()
	if app.workers[convID] != w || !w.Idle() {
		app.mu.Unlock()
		return
	}
	drained := w.Terminate()
	delete(app.workers, convID)
	app.mu.Unlock()
	for _, j := range drained {
		if aj, ok := j.(queuedJob); ok {
			app.post(convID, aj) // IsPreempt rides on the job, not the call site
		}
	}
}
