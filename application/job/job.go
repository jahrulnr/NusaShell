// Package job holds the conversation use-cases as executable commands —
// each job is self-contained: Execute carries the whole flow (load state,
// orchestrate domain ports, persist, emit events) and replies on its own
// result channel. The application layer submits them to a worker.Worker;
// the worker.Job contract (Execute, Interrupt, ErrTerminate) is the only
// mailbox knowledge — queue topology stays invisible.
package job

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync/atomic"
	"time"

	appcombo "github.com/jahrulnr/nusashell/application/combo"
	appprovider "github.com/jahrulnr/nusashell/application/provider"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/system/serverlog"
	"github.com/jahrulnr/nusashell/infrastructure/worker"
)

// credential resolves the bearer material one provider call sends. The
// resolver seam owns refresh and sign-in state; a nil provider carries no
// credential to resolve.
func (d Deps) credential(ctx context.Context, prov *aggregate.Provider) (appprovider.Bearer, error) {
	if prov == nil {
		return appprovider.Bearer{}, nil
	}
	return d.Credentials.CredentialFor(ctx, prov, "")
}

// Deps is everything a job may reach — the domain ports plus the
// conversation config, injected at construction. Jobs never see the app
// or the worker.
// TurnSurface opens the live view of a turn that reached execution without a
// client. A job without a socket still has an audience — its room — so a turn
// shaped job (send, edit, resume) asks for a handler when it has none.
//
// It fills a surface that does not exist yet: it never replaces or duplicates
// one. A turn a socket admitted already has its journal, and its handler rides
// the job; opening another here would give one turn two journals. A refusal
// answers a nil handler, and the turn runs unjournaled as before — the journal is
// observability, never a gate on work.
//
// Open answers the turn's id with the handler and seal: that id is the turn's
// identity for PublishTurnFact, which hands the finished-turn fact the job
// built to the journal that will post it. PublishTurnFact reports whether the
// turn still exists to take it; a miss is a defect the job logs and counts.
type TurnSurface interface {
	Open(convID, kind string, origin valueobject.TurnOrigin) (event.TurnEventHandler, func(persisted bool, err error), string)
	PublishTurnFact(turnID string, fact valueobject.TurnFact) bool
}

// TurnGate hears a room's turn begin and end.
type TurnGate interface {
	BeginTurn(convID string)
	EndTurn(convID string)
	// BeginFold and EndFold bracket one history fold (compact): the single
	// place compaction is announced to the room's projection, whether the
	// owner asked, the idle warm-cache fold ran, or a turn folded mid-way.
	BeginFold(convID string)
	EndFold(convID string)
	// ConsumePending records the parked pick this turn applied, so a projection
	// stops offering it while the turn runs. EndTurn releases the mark: a clear
	// that failed leaves the file, and the released mark makes it visible again.
	ConsumePending(convID string, acceptedAt time.Time)
}

// SideLifecycle owns the persistent side rooms behind a lead. A fusion
// change detaches them for retention; a hard cascade still resets them.
// Their next handoffs open fresh rooms on the fusion then in force.
type SideLifecycle interface {
	ResetSides(ctx context.Context, leadID string) error
	DetachSide(ctx context.Context, leadID string, role enum.RoomRole) (drepo.ConversationInfo, error)
}

// ContactAccess re-resolves a channel turn's asserted sender into a fresh
// admission and spends its daily quota. AuthorizeTurn runs before a turn
// dispatches; ClaimTurn runs once per started job, after the durable input
// claim, before model dispatch.
type ContactAccess interface {
	AuthorizeTurn(ctx context.Context, source valueobject.ChatSource) (aggregate.Admission, error)
	ClaimTurn(ctx context.Context, source valueobject.ChatSource, admission aggregate.Admission) error
	// SpeakerBriefs answers the group members' briefs a group turn
	// renders beside their first replayed lines, keyed "channel|externalId".
	SpeakerBriefs(ctx context.Context, ids []valueobject.ContactIdentity) (map[string]valueobject.SpeakerNote, error)
}

// LocalGate is the narrow admission check resolveProvider runs once the
// effective provider and model are known — the gate itself lives in
// application/localmodel and reads live project state.
type LocalGate interface {
	Admit(ctx context.Context, prov *aggregate.Provider, model entity.Model) error
}

type Deps struct {
	// TurnSurface journals a turn no socket admitted. Nil leaves the turn
	// without a journal — LiveActivity may still be watching it.
	TurnSurface TurnSurface
	// LiveActivity retains the bounded tool-call progress of each live turn for
	// cross-thread readers. Nil disables that record.
	LiveActivity *LiveActivity
	// Completions is the pending-completion store a wake reads and clears. Nil
	// disables wakes; the records still land on a natural turn.
	Completions Completions
	// Inputs is the durable acceptance queue (ADR-0006). Nil accepts nothing:
	// compositions without the store run turns unrecorded.
	Inputs drepo.InputQueue
	// InputQueueChanged hears that a room's durable queue moved — a hold,
	// a persist, a purge — so the room's surface can re-announce it. Nil
	// skips the notice; the queue itself is unaffected.
	InputQueueChanged func(convID string)
	// FollowUp hands a line the room already wrote to a following turn: the
	// agent's session never reads our history, so a relayed prompt an agent
	// turn could not take must be delivered again — using the line it already
	// has, never a second one. Nil (the CLI) drops the follow-up.
	FollowUp func(convID string, rec entity.Message) error
	// NextTurn hands text a turn accepted but never reached to the room's
	// queue: an input still waiting when the final answer lands is the next
	// turn, not a draft the caller has to decide about. origin is the turn's
	// own, so the next turn reads in the room the same way. Nil (the CLI) has
	// no queue behind it and drops it.
	NextTurn func(convID string, in valueobject.UserInput, origin valueobject.TurnOrigin) error
	// CacheWarm hears that a harness turn left a prompt cache worth keeping:
	// warm says when it expires, whether the room may fold for it, and —
	// when keep-alive is on — how to ping it back to warmth. Nil disables
	// both idle compaction and keep-alive.
	CacheWarm func(convID string, warm WarmCache)
	// Turns hears a room's turn begin and end. It is what answers "is a turn
	// running here" — the worker's own "running" is a moment too long (it
	// clears after the job returns, while the caller already has the result).
	Turns     TurnGate
	Convs     drepo.Conversation
	Providers drepo.Provider
	// Credentials resolves the bearer material a provider call sends —
	// api key or refreshed account sign-in.
	Credentials  appprovider.CredentialResolver
	Environments map[enum.Environment]EnvironmentDriver
	// SSH answers the environment of one saved SSH target; not found, with
	// a stable error identity, when the target does not exist.
	SSH func(ctx context.Context, targetID string) (EnvironmentDriver, error)
	// Docker answers the environment of one container, the same way.
	Docker func(ctx context.Context, containerID string) (EnvironmentDriver, error)
	// Media is the explicit-model generation surface studio rooms use; nil
	// means studio rooms are unavailable in this build.
	Media StudioMedia
	// StudioRoot names the boss workspace root studio media folders are
	// created under. Nil means no default studio workspace can be made.
	StudioRoot func() (string, error)
	// ChatWorkspaceRoot names the root each linked chat's room keeps its own
	// folder under — chats.workspace, read fresh so a Settings change reaches
	// the next turn. Nil means no room is recognized as a chat workspace, and
	// the @room folder grant resolves to nothing.
	ChatWorkspaceRoot func() (string, error)
	Config            config.ConversationConfig
	// SlowDown reads conversation.slow_down as it stands now. It is the one
	// setting a running turn follows: a saved change reaches its next pause,
	// and the pause already running. Nil keeps Config's value.
	SlowDown func() time.Duration
	// Hooks answers the hook set a turn runs from (ADR-0023 §2, §9): the
	// owner's file composed with the plugins whose hooks the owner allowed. A
	// turn reads it once when it starts, so an edit applies from the next
	// turn. Nil runs no hook, as does a nil HookRunner.
	Hooks drepo.TurnHooks
	// HookRunner runs the owner's hook commands on this host and remembers
	// each hook's last run.
	HookRunner dservice.HookRunner
	// StorageDir is the storage root — the working directory a hook runs in
	// when the thread's folder is not on this machine (ADR-0023 §4).
	StorageDir string
	// HookRooms is what the hooks of agent rooms need beyond one call: the
	// live turn's snapshot and the context still waiting for the room's next
	// prompt (ADR-0023 §8). Nil runs none of those — every method on it
	// works on a nil receiver.
	HookRooms *HookRooms
	// Heads keeps each room's committed system head while the server runs
	// (ADR-0032). Nil builds the head of every turn anew.
	Heads *RoomHeads
	// Models carries the configured role assignments fallback resolution reads.
	// It is refreshed with the rest of the live config on each use.
	Models config.ModelsConfig
	// LocalGate admits a resolved (provider, model) for the room's content
	// under the local-models-only rule (ADR-0021): resolveProvider asks it
	// before credentials or the wire, so a refused room never reaches the
	// provider. Nil disables the check.
	LocalGate LocalGate
	// ThreadsEffort is Settings → Models → "New threads" reasoning effort:
	// what a room's first provider turn starts on when the caller names none
	// and the room stores none — a cross-thread spawn, an automation run, a
	// CLI send. None of those has a picker, so this is their only source for
	// the value; WebUI and channel turns send their own. Unset keeps the
	// model's configured effort.
	ThreadsEffort enum.Effort
	// Terminals owns conversation-keyed terminal sessions — reaped here
	// because sessions outlive the jobs that opened them.
	Terminals dservice.TerminalSessions
	// RunningCalls lets the owner stop one running command without ending
	// the turn.
	RunningCalls *RunningCalls
	// SummaryTool is the compaction checkpoint contract — its schema
	// rides every room's catalog so the turn and the fold send the same
	// tools array, and only the fold executes it (a turn's summary call
	// is refused in dispatch). Injected by composition; nil composes a
	// catalog without it and a fold that cannot run.
	SummaryTool dservice.Tool
	// Agents and AgentRuntime serve rooms bound to an external agent;
	// Approvals holds the permission requests those agents raise. All
	// three may be nil when the composition registers no agent runtime.
	Agents drepo.Agent
	// ToolOutputs keeps the history folder a room's agent reads; nil leaves
	// it without one.
	ToolOutputs  drepo.ToolOutput
	AgentRuntime dservice.AgentRuntime
	// AgentCatalog is the persisted per-agent offered surface — what a pick
	// can be validated against when no live session answers.
	AgentCatalog drepo.AgentCatalogStore
	Approvals    *Approvals
	// Personas resolves the persona each room runs; nil runs every room
	// without one.
	Personas drepo.Persona
	// LearnedBlocks renders the learned about/style delivery blocks; the
	// style block rides only a persona with learnedStyle on. Nil or an
	// empty answer delivers no learned text.
	LearnedBlocks func(ctx context.Context) (about, style string, err error)
	// Fusions resolves the fusion a room leads; nil runs every room alone.
	Fusions drepo.Fusion
	// Combos picks the member of a model combo that runs a turn; nil runs
	// every room on its own binding.
	Combos *appcombo.Catalog
	// ModelInputs looks a model up in the public model database; nil knows
	// nothing.
	ModelInputs func(ctx context.Context, modelID string) (match string, inputs []enum.Modality)
	// Sides ends a lead's persistent side rooms when the fusion binding
	// they belonged to changes. Nil means the composition has no fusion
	// lifecycle; applying a fusion change then fails rather than keeping
	// sides of the old fusion.
	Sides SideLifecycle
	// Projects resolves the folders of rooms that belong to a project;
	// nil means projects are not wired and project bindings are ignored.
	Projects drepo.Project
	// LearnedSkillsDir is the learned skill root's absolute path on this
	// machine — the folder the learned-skills rule names for local rooms.
	// "" means the room gets no learned-skills rule.
	LearnedSkillsDir string
	// Board reads ticket bodies for the skill hints a ticket reference
	// stamps at send time; nil leaves every ticket reference board-only.
	Board drepo.Board
	// OnDeleted runs after a room is deleted, for state other use cases
	// keep about it (chat links). Nil means nothing else to clean.
	OnDeleted func(convID string)
	// Log reports a job's own trouble — a rescue that could not hand a line
	// over, say. Nil stays quiet; nothing here logs message text.
	Log *slog.Logger
	// OnCompacted runs after a compaction is saved, with the messages it
	// sealed. It must not block: the turn is waiting.
	OnCompacted func(convID string, sealed []entity.Message)
	// MCPServers are the tool servers an agent gets in a room; fusionID is
	// the fusion the room leads on this turn per the in-memory aggregate —
	// it can precede the first save of a pre-created unbound room using
	// FusionFirstBinding. The release func, when non-nil, ends any scoped
	// grant the call minted and must run when the turn that took the
	// servers returns. Nil means none.
	MCPServers func(ctx context.Context, convID, fusionID string) ([]dservice.MCPServer, func())
	// ApprovalRules remember rooms' "always allow" answers; nil keeps
	// none.
	ApprovalRules drepo.ApprovalRule
	// Elicitations holds requests for input — an agent's elicitation or a
	// provider room's ask_owner call; nil resolves them unattended.
	Elicitations *Elicitations
	// Network probes host connectivity before a provider-unreachable turn
	// burns its retries; nil keeps the retry loop's old blindness.
	Network dservice.NetworkProbe
	// Contacts re-resolves and quotas channel-carried turns. Nil refuses
	// them: a channel input without contact access cannot be verified.
	Contacts ContactAccess
	// Uploads is the owner upload store a permitted channel turn's file
	// tools may read room-referenced attachments from. It serves the
	// exception only when it also implements drepo.PinnedUploadReader;
	// anything else leaves the ordinary path policy unchanged.
	Uploads drepo.Uploads
	// ChannelProgress hears each stretch of answer text a channel turn says
	// before it goes on working (ADR-0015 §9). The text the turn closes with is
	// not reported here: that is the reply its channel fact carries. It is
	// called on the turn's event path, so it must not block. Nil reports
	// nothing.
	ChannelProgress func(convID string, fact valueobject.ChannelTurnFact, text string)
	// ChannelRefused tells the chat a message came from that a hook refused it
	// after a running turn had already taken it (ADR-0023 §6). It is called on
	// the turn's path, so it must not block. Nil tells nobody.
	ChannelRefused func(source valueobject.ChatSource)
	// Guard is the guard use case (ADR-0015 §4). Nil with a checkpoint on
	// fails closed: the checkpoint denies.
	Guard GuardChecker
	// Browser resolves browser_tab references at send: the tab list of
	// the room's browser session decides live vs closed. Nil treats every
	// tab as closed — the client's URL is kept, the send still runs.
	Browser dservice.Browser
	// AgentPages is the browser use case's page watcher: a qualifying web
	// turn's local servers open in the thread's tab. Nil watches nothing.
	AgentPages dservice.AgentPages
	// Calls is the telemetry store one agent turn records its model_calls
	// row into (provider calls record through their adapters). Nil records
	// nothing.
	Calls drepo.ModelCalls
	// Confinement answers what a confined room's turns may touch and
	// whether this host can hold them there (#395, ADR-0019 §8): the
	// composition root fills in facts, the rules live in confinement.go.
	// Nil refuses every confined turn and compaction
	// with sandbox_unavailable — a marked room never runs unconfined.
	Confinement *Confinement
}

// Base is the shared machinery for room jobs: the bound conversation id,
// the caller's result channel, and interruption as ctx cancellation.
// Embedding it satisfies the worker.Job Interrupt contract plus the
// Reply/Bind plumbing the application consumes.
type Base struct {
	Result chan error // buffered 1 — Reply never blocks

	convID      string
	interrupted atomic.Bool
	cancel      atomic.Value                  // context.CancelFunc of the live Execute
	bound       atomic.Pointer[worker.Worker] // executor the broker last bound
}

// Bind pins the job to a room and the worker serving it — idempotent;
// the broker calls it at post time and again on every repost across
// workers, so Worker() names the executor the job was last handed to.
func (j *Base) Bind(convID string, w *worker.Worker) {
	j.convID = convID
	j.bound.Store(w)
}

// ConvID is the room this job runs against.
func (j *Base) ConvID() string { return j.convID }

// Worker is the executor the job was last bound to — the worker that
// runs it — or nil until the first Bind. Its Done channel closes only
// after the loop's OnTerminate hook ran, so waiting on it observes a
// fully retired worker.
func (j *Base) Worker() *worker.Worker { return j.bound.Load() }

// Reply delivers the terminal error to whoever submitted the job. A nil
// Result — a hand-built job — is a no-op rather than a blocking send
// that would wedge the worker goroutine forever.
func (j *Base) Reply(err error) {
	if j.Result != nil {
		j.Result <- err
	}
}

// IsPreempt reports whether the job cuts the queue line — ordinary jobs
// inherit false; control jobs (edit, delete) override it. The broker
// reads it at post time, so a job reposted across workers keeps its
// preemption.
func (j *Base) IsPreempt() bool { return false }

// finish is the deferred tail of every Execute: a job panic becomes a
// 500 instead of propagating through the worker, and the caller's result
// channel is always served — a wedged waiter is worse than an error.
// worker.ErrTerminate is a control signal, not an op result — the caller
// gets the success it earned, not the sentinel.
func (j *Base) finish(err *error) {
	if r := recover(); r != nil {
		serverlog.ReportPanic("job.Base.finish", r)
		slog.Error("job panicked", "conversation", j.convID, "panic", r, "stack", string(debug.Stack()))
		*err = apperror.New(500, "NusaShell hit an internal bug (panic) while running this turn; the stack trace is in the server log", fmt.Errorf("panic: %v", r))
	}
	if errors.Is(*err, worker.ErrTerminate) {
		j.Reply(nil)
		return
	}
	j.Reply(*err)
}

// Interrupt cancels the Execute ctx — the default stop for room jobs. The
// flag is sticky and stored before the cancel is loaded, pairing with
// Cancellable's store-then-check so a racing Interrupt can't slip through.
// The cause names the owner: a tool whose process this killed says
// "interrupted by user" instead of reporting an unexplained SIGKILL.
// IsTurn reports whether this job is a turn. A background job does not fix a
// runtime, so a pick may still be applied while it runs; a turn does, so the pick
// waits.
func (j *Base) IsTurn() bool { return false }

func (j *Base) Interrupt() {
	j.interrupted.Store(true)
	if c, ok := j.cancel.Load().(context.CancelCauseFunc); ok {
		c(dservice.ErrInterruptedByUser)
	}
}

// Cancellable derives the execution ctx: it dies on Interrupt, on the
// worker's own ctx (Terminate's hard stop), or on the caller's ctx.
// Cancellable gives the job a ctx that dies with either the worker's
// execCtx or the caller's own ctx, and returns it already canceled when
// the caller was gone before the job started. The direct check matters:
// AfterFunc's cancel runs on its own goroutine, so a job whose caller
// died while it sat in the queue could pass its first ctx checks and
// persist against a 408 that already told the caller nothing did.
func (j *Base) Cancellable(execCtx, callerCtx context.Context) context.Context {
	if callerCtx == nil {
		callerCtx = context.Background()
	}
	ctx, cancel := context.WithCancelCause(execCtx)
	j.cancel.Store(cancel)
	// The caller's own cause travels with its cancellation: a hub stopping on
	// a restart says "nusashell restarted", an owner's Stop says "user", and a
	// tab that just closed says nothing — the neutral canceled, never a name
	// nobody earned.
	context.AfterFunc(callerCtx, func() { cancel(context.Cause(callerCtx)) })
	if callerCtx.Err() != nil {
		cancel(context.Cause(callerCtx))
	} else if j.interrupted.Load() {
		cancel(dservice.ErrInterruptedByUser)
	}
	return ctx
}
