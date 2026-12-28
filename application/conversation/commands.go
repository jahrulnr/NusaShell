package appconversation

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// The native command names. They are reserved words on a draft's first line:
// a name in the catalog always dispatches as a command, never as text.
const (
	CommandCompact = "compact"
	CommandClear   = "clear"
	CommandFork    = "fork"
)

// Command sources — who owns a catalog row.
const (
	CommandSourceNative = "native"
	CommandSourceAgent  = "agent"
)

// Why a native command is off. The composer shows the reason beside the row it
// disables, so each says what the owner would have to change.
const (
	reasonNoRoom        = "Send a message first"
	reasonBusy          = "Wait for the turn to finish"
	reasonNothingToFold = "Nothing to compact yet"
	reasonEmptyThread   = "This thread is empty"
	reasonNothingToFork = "Nothing to fork yet"
)

// Command is one row of the composer's slash-command catalog: a name, what it
// does, where it comes from, and this room's verdict on it.
type Command struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Hint        string `json:"hint"`
	// Source is native for a command NusaShell runs itself, agent for one the
	// room's agent session offers.
	Source string `json:"source"`
	// Enabled and Reason are the server's verdict for this room. A refused row
	// stays visible: the reason says what would make it available.
	Enabled bool   `json:"enabled"`
	Reason  string `json:"reason"`
}

// nativeCommands is the whole native catalog, in the order the composer shows
// it. Every row is one action the application owns; none of them writes a
// message or reaches a model.
// Command classes. Compact is context: an agent room offers it only when
// the agent reports it. Clear and fork are thread commands and stay ours.
const (
	commandContext = "context"
	commandThread  = "thread"
)

func commandClass(name string) string {
	switch name {
	case CommandCompact:
		return commandContext
	case CommandClear, CommandFork:
		return commandThread
	}
	return ""
}

func nativeCommands() []Command {
	return []Command{
		{Name: CommandCompact, Description: "Summarize older history into a checkpoint", Source: CommandSourceNative},
		{Name: CommandClear, Description: "Empty this thread without changing what it is", Source: CommandSourceNative},
		{Name: CommandFork, Description: "Copy this thread into a new one", Source: CommandSourceNative},
	}
}

// UseTurnSurface wires the live-turn surface a queued job opens its journal
// through: a turn no socket admitted still has an audience — its room. Nil leaves
// those turns unjournaled, which is the CLI's composition.
func (app *ConversationApp) UseTurnSurface(s appjob.TurnSurface) {
	app.mu.Lock()
	app.deps.TurnSurface = s
	app.mu.Unlock()
}

// UseToolAllowlist wires the per-room tool boundary the turn jobs enforce:
// the resolver names the exact tools one room's turns may use, and a room it
// does not bind runs the unrestricted catalog. Nil resolves nothing.
func (app *ConversationApp) UseToolAllowlist(fn func(conv *aggregate.Conversation) ([]string, bool)) {
	app.mu.Lock()
	app.deps.ToolAllowlist = fn
	app.mu.Unlock()
}

// UseTurnLimits wires the per-room turn budgets the turn jobs enforce:
// the resolver names the step and compaction limits one room's turns run
// under, and a room it does not bind runs the shared config. Nil resolves
// nothing.
func (app *ConversationApp) UseTurnLimits(fn func(conv *aggregate.Conversation) (dservice.TurnLimits, bool)) {
	app.mu.Lock()
	app.deps.TurnLimits = fn
	app.mu.Unlock()
}

// UseRoomScope wires the per-room confined scope the turn jobs enforce:
// the resolver names the access rules and exec sandbox one scoped room's
// turns run under — a skill builder room or a sandboxed automation's —
// and a room it does not bind runs as an ordinary turn. Nil resolves
// nothing.
func (app *ConversationApp) UseRoomScope(fn func(conv *aggregate.Conversation) (appjob.RoomScope, bool, error)) {
	app.mu.Lock()
	app.deps.RoomScope = fn
	app.mu.Unlock()
}

// UseLiveTurns sets the source of "a transport turn is live in this room",
// read on each command so a turn started anywhere — this browser, a chat, an
// automation — refuses history commands. Nil reads every room as idle, which
// is the right answer for a composition without the hub and for tests.
func (app *ConversationApp) UseLiveTurns(fn func(convID string) bool) {
	app.mu.Lock()
	app.liveTurns = fn
	app.mu.Unlock()
}

// running reports whether a turn is live in the room. A turn claims the room for
// its whole run and releases it before its result reaches the caller, so a pick
// taken right after a turn is over sees an idle room — the worker's own "what is
// running" carries a moment past that and would park the pick for nothing.
func (app *ConversationApp) running(convID string) bool {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.turning[convID] > 0
}

// TurnActive reports whether work is executing in the room right now — a turn, a
// fold, or a fork. It answers about execution only: a job waiting in the queue
// has not started, so it does not count. The claim the jobs take is the single
// definition; this is its read side.
func (app *ConversationApp) TurnActive(convID string) bool {
	return app.running(convID)
}

// RoomBusy reports whether the room's worker has a running or queued job —
// the same read the idle-guarded post makes at enqueue, so a caller that
// must not overlap the room's work sees exactly what a guarded post would.
func (app *ConversationApp) RoomBusy(convID string) bool {
	app.mu.Lock()
	w := app.workers[convID]
	app.mu.Unlock()
	return w != nil && (w.Running() != nil || w.Depth() > 0)
}

// Compacting reports whether the room's history is being folded right now. It
// is the projection's one compaction field: the owner's /compact, the idle
// warm-cache fold, and a turn's own mid-turn fold all pass through the same
// Deps.compact, so this is true for every one of them.
func (app *ConversationApp) Compacting(convID string) bool {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.folding[convID] > 0
}

// BeginFold marks a history fold started in the room and tells open views, so
// the room reads "Compacting" at once rather than on its next read.
func (app *ConversationApp) BeginFold(convID string) {
	app.mu.Lock()
	if app.folding == nil {
		app.folding = map[string]int{}
	}
	app.folding[convID]++
	app.mu.Unlock()
	app.notifyChanged(convID)
}

// EndFold releases the fold mark and tells open views the room is no longer
// folding.
func (app *ConversationApp) EndFold(convID string) {
	app.mu.Lock()
	if n := app.folding[convID]; n > 1 {
		app.folding[convID] = n - 1
	} else {
		delete(app.folding, convID)
	}
	app.mu.Unlock()
	app.notifyChanged(convID)
}

// BeginTurn records that a turn started in the room — the job calls it through
// appjob.TurnGate.
func (app *ConversationApp) BeginTurn(convID string) {
	app.mu.Lock()
	if app.turning == nil {
		app.turning = map[string]int{}
	}
	app.turning[convID]++
	app.mu.Unlock()
}

// EndTurn releases the claim.
func (app *ConversationApp) EndTurn(convID string) {
	app.mu.Lock()
	if n := app.turning[convID]; n > 1 {
		app.turning[convID] = n - 1
	} else {
		delete(app.turning, convID)
	}
	// Released after the turn's clear (the jobs clear inside Execute, this runs
	// as its defer), so a failed save leaves both the file and the projection
	// honest: the pick is visible again until a turn applies it.
	delete(app.consumed, convID)
	app.mu.Unlock()
}

// ConsumePending records the pick a turn just applied. EndTurn releases it.
func (app *ConversationApp) ConsumePending(convID string, acceptedAt time.Time) {
	app.mu.Lock()
	if app.consumed == nil {
		app.consumed = map[string]time.Time{}
	}
	app.consumed[convID] = acceptedAt
	app.mu.Unlock()
}

// busy reports whether a transport turn is live in the room.
func (app *ConversationApp) busy(convID string) bool {
	app.mu.Lock()
	fn := app.liveTurns
	app.mu.Unlock()
	return fn != nil && fn(convID)
}

// Commands is the room's slash-command catalog. A harness room carries the
// native commands; an agent room carries the thread commands NusaShell owns
// plus exactly the commands its agent session reports, with the agent winning
// a claimed name. Without a conversation id it answers the native set with
// every row off: a composer with no room yet.
func (app *ConversationApp) Commands(ctx context.Context, convID string) ([]Command, error) {
	rows := nativeCommands()
	if convID == "" {
		for i := range rows {
			rows[i].Enabled, rows[i].Reason = false, reasonNoRoom
		}
		return rows, nil
	}
	deps := app.depsSnapshot()
	info, err := deps.Convs.Info(ctx, convID)
	if err != nil {
		return nil, err
	}
	busy := app.busy(convID)
	agentCommands := app.AgentCommands(ctx, convID)
	if info.Kind().MirrorsAgentCommands() {
		// In an agent room NusaShell proxies the agent's command surface.
		// Context operations are never invented natively, and a name the agent
		// claims belongs to the agent — even when it collides with a thread
		// command we own. Compact is the harness's context operation, so it is
		// always absent here unless the agent itself reports it below.
		claimed := map[string]bool{}
		for _, c := range agentCommands {
			if c.Name != "" {
				claimed[c.Name] = true
			}
		}
		rows = slices.DeleteFunc(rows, func(c Command) bool {
			return commandClass(c.Name) == commandContext || claimed[c.Name]
		})
	}
	// Foldability is the aggregate's decision; ask it once, unless the room
	// cannot fold at all (a live turn, or a kind that does not own context).
	canFold := false
	if !busy && info.Kind().HarnessOwnsContext() {
		if canFold, err = app.CanCompact(ctx, convID); err != nil {
			return nil, err
		}
	}
	for i, row := range rows {
		rows[i].Enabled, rows[i].Reason = availability(row.Name, info, busy, canFold)
	}
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		seen[row.Name] = true
	}
	for _, c := range agentCommands {
		if c.Name == "" || seen[c.Name] {
			continue
		}
		seen[c.Name] = true
		enabled, reason := true, ""
		if busy {
			enabled, reason = false, reasonBusy
		}
		rows = append(rows, Command{Name: c.Name, Description: c.Description, Hint: c.Hint, Source: CommandSourceAgent, Enabled: enabled, Reason: reason})
	}
	return rows, nil
}

// availability is the server's verdict on one native command in one room. The
// order is the reason that matters most: a live turn refuses everything, and
// an empty room has nothing to act on.
func availability(name string, info drepo.ConversationInfo, busy, canFold bool) (bool, string) {
	switch {
	case busy:
		return false, reasonBusy
	case info.MessageCount == 0:
		return false, emptyReason(name)
	case name == CommandCompact && !canFold:
		return false, reasonNothingToFold
	}
	return true, ""
}

// emptyReason names why an empty room offers nothing for one command.
func emptyReason(name string) string {
	switch name {
	case CommandClear:
		return reasonEmptyThread
	case CommandFork:
		return reasonNothingToFork
	}
	return reasonNothingToFold
}

// CommandInput is one command invocation, as a composer or a chat ingress
// sends it: the catalog name, its arguments, and the confirmation a
// destructive command needs.
type CommandInput struct {
	Name    string
	Args    string
	Confirm bool
}

// CommandResult is what a command did: the room the caller is left on — the
// new room for a fork.
type CommandResult struct {
	Command      string
	Conversation drepo.ConversationInfo
}

// RunCommand executes one native command. A command is an action, not a turn:
// it writes no message and emits no turn frame. Every precondition lives here —
// the room must be idle, the command must apply to its kind, the room must hold
// something to act on, and a destructive command must be confirmed — so a chat
// ingress reuses the same rules instead of restating them.
func (app *ConversationApp) RunCommand(ctx context.Context, convID string, in CommandInput) (CommandResult, error) {
	name := strings.TrimSpace(in.Name)
	if !slices.ContainsFunc(nativeCommands(), func(c Command) bool { return c.Name == name }) {
		return CommandResult{}, apperror.NewCoded(400, "invalid_argument", "unknown command", fmt.Errorf("no native command named %q", in.Name))
	}
	// A command's arguments are fixed in this version: clear takes the word
	// confirm, the others take nothing. A recognized command with the wrong
	// arguments is refused, never downgraded to text.
	confirmed := in.Confirm
	switch args := strings.Fields(in.Args); name {
	case CommandClear:
		for _, arg := range args {
			if arg != "confirm" {
				return CommandResult{}, apperror.NewCoded(400, "invalid_argument", fmt.Sprintf("clear takes no argument %q", arg), nil)
			}
			confirmed = true
		}
	case CommandCompact, CommandFork:
		if len(args) > 0 {
			return CommandResult{}, apperror.NewCoded(400, "invalid_argument", name+" takes no arguments", nil)
		}
	}

	deps := app.depsSnapshot()
	info, err := deps.Convs.Info(ctx, convID)
	if err != nil {
		return CommandResult{}, err
	}
	if app.busy(convID) {
		return CommandResult{}, apperror.NewCoded(409, "busy", reasonBusy, nil)
	}
	switch name {
	case CommandCompact:
		if !info.Kind().HarnessOwnsContext() {
			return CommandResult{}, apperror.NewCoded(409, "unavailable", "native compaction belongs to harness rooms; use the agent's own compact command when it reports one", nil)
		}
		canFold, err := app.CanCompact(ctx, convID)
		if err != nil {
			return CommandResult{}, err
		}
		if !canFold {
			return CommandResult{}, apperror.NewCoded(400, "nothing_to_compact", reasonNothingToFold, nil)
		}
		if err := app.Compact(ctx, convID); err != nil {
			return CommandResult{}, err
		}
		// The answer is a room projection the web applies to its list, so the
		// chats that answer the room ride it like every other projection's.
		if info, err = app.Info(ctx, convID); err != nil {
			return CommandResult{}, err
		}
		app.notifyChanged(convID)
	case CommandClear:
		if !confirmed {
			return CommandResult{}, apperror.NewCoded(409, "confirmation_required", "nothing is cleared without confirm", nil)
		}
		if info.MessageCount == 0 {
			return CommandResult{}, apperror.NewCoded(400, "nothing_to_clear", reasonEmptyThread, nil)
		}
		if err := app.Clear(ctx, convID); err != nil {
			return CommandResult{}, err
		}
		if info, err = app.Info(ctx, convID); err != nil {
			return CommandResult{}, err
		}
		app.notifyChanged(convID)
	case CommandFork:
		if info.MessageCount == 0 {
			return CommandResult{}, apperror.NewCoded(400, "nothing_to_fork", reasonNothingToFork, nil)
		}
		conv, err := deps.Convs.Load(ctx, convID)
		if err != nil {
			return CommandResult{}, err
		}
		dst, err := conv.Fork()
		if err != nil {
			return CommandResult{}, err
		}
		if err := app.Fork(ctx, convID, dst); err != nil {
			return CommandResult{}, err
		}
		if info, err = app.Info(ctx, dst.ID()); err != nil {
			return CommandResult{}, err
		}
		// The copy is a new room every tab's list lacks; its projection rides
		// the answer, and the notice tells the others to re-read.
		app.notifyChanged(dst.ID())
	}
	return CommandResult{Command: name, Conversation: info}, nil
}

// Clear empties the room's history and tool output on the room's worker —
// queued like a send, so a turn already running finishes first — and keeps the
// room's identity.
func (app *ConversationApp) Clear(ctx context.Context, convID string) error {
	res := make(chan error, 1)
	j := &appjob.Clear{Ctx: ctx}
	j.Result = res
	app.post(convID, j)
	select {
	case err := <-res:
		return err
	case <-ctx.Done():
		return apperror.New(408, "clear request canceled", ctx.Err())
	}
}

// Fork copies the room's history into dst on the room's worker, so the copy
// reads a history no turn is writing.
func (app *ConversationApp) Fork(ctx context.Context, convID string, dst *aggregate.Conversation) error {
	res := make(chan error, 1)
	j := &appjob.Fork{Ctx: ctx, Dst: dst}
	j.Result = res
	app.post(convID, j)
	select {
	case err := <-res:
		return err
	case <-ctx.Done():
		return apperror.New(408, "fork request canceled", ctx.Err())
	}
}
