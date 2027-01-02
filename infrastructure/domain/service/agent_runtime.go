package service

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Elicitor gets the owner's answer to an agent's request for input. It
// blocks until the owner answers or ctx ends.
type Elicitor func(ctx context.Context, e valueobject.Elicitation) (valueobject.ElicitationAnswer, error)

// Approver answers a permission request an agent raised mid-turn. It
// returns the chosen option id. It blocks until the owner decides or ctx
// ends; on ctx end it returns ctx's error and the runtime declines.
type Approver func(ctx context.Context, req valueobject.ApprovalRequest) (optionID string, err error)

// ThreadHistory locates the folder a thread's past is written to for agents
// that search it with their own tools. Zero when nothing was said yet.
type ThreadHistory struct {
	// Dir is the folder; its index.md says what is in it.
	Dir string
	// Seqs answers a live message's seq by its id: its position in the whole
	// thread, the number the folder and the conversation tools use.
	Seqs map[string]int
}

// LearnedSkills is where a room's turns may write learned skills and the
// rule that says so; both empty when the room gets none.
type LearnedSkills struct {
	// Dir is the folder the rule names, in the machine's own path language.
	Dir string
	// Rule is the standing instruction rendered for this room's machine.
	Rule string
}

// AgentPrompt is one user turn handed to an external agent.
type AgentPrompt struct {
	// Agent is the launch configuration, environment resolved.
	Agent *aggregate.Agent
	// Conversation is the live room. Prompt appends exactly one assistant
	// message to it and records the agent's session handle on it.
	Conversation *aggregate.Conversation
	// SessionOpened hears that Conversation now names another session than it
	// did, before anything is prompted in it. Prompt calls it on its caller's
	// goroutine.
	SessionOpened func()
	// Workspace is the directory the agent works in.
	Workspace string
	// ExtraFolders are further directories the agent may work in (a
	// project's non-primary folders). Agents that cannot take extra
	// directories work in Workspace only.
	ExtraFolders []string
	// RoomFolders is the subset of ExtraFolders backed by NusaShell room
	// stores. Runtime adapters use it only to describe or emulate those
	// roots; attachment still uses ExtraFolders alone.
	RoomFolders []string
	// LearnedSkills is the learned-skill folder this room's agent may write
	// — already joined into ExtraFolders — and the standing rule that says
	// so. Isolated turns drop it with the room stores.
	LearnedSkills LearnedSkills
	// History brings the thread's history folder up to the message before
	// Inputs, sealed history included, and says where it is. The runtime
	// calls it before every prompt, so what the agent finds there is current
	// when its own context is new, or was compacted. Nil, or an error, leaves
	// the agent without the folder.
	History func(ctx context.Context) (ThreadHistory, error)
	// ReadThrough is the last message of the thread the agent's session has
	// seen, when other models answered after it; "" when it saw them all. A
	// session that goes on is told what came after it. The caller clears it
	// once the agent answered.
	ReadThrough string
	// Inputs are the user messages this prompt carries, in history order.
	// At least one, except a follow, which sends none.
	Inputs []entity.Message
	// Origin says where this turn started — the web UI, a chat channel,
	// an automation, or another thread. The runtime sends it as turn
	// context ahead of the prompt; the zero value adds nothing.
	Origin valueobject.TurnOrigin
	// Interrupted is how the room's previous turn was cut, when it was. The
	// runtime tells the agent when the owner was not the one who stopped it.
	Interrupted *valueobject.TurnInterruption
	// Completions answers the background finishes the room has not read yet,
	// rendered for the agent. The runtime calls it only for a prompt that
	// carries context, so a slash command leaves them unread. Nil, or "",
	// adds nothing.
	Completions func() string
	// GuardFeedback is the input denial this turn carries (ADR-0015 §4);
	// the runtime renders it beside the user's message as control-plane
	// feedback, never as the contact's words. Nil adds nothing.
	GuardFeedback *valueobject.GuardFeedback
	// Model is the explicit agent model to run the turn on. When empty, a
	// model pick in Options may select it; otherwise the session keeps its choice.
	Model string
	// Persona is the room's persona as the model reads it; "" adds nothing.
	// The runtime tells the session again only when it changes.
	Persona string
	// ProjectInstructions is the project's instructions as the application
	// gated them; "" adds nothing. The runtime only renders them: it tells
	// the session again when they change, and revokes them in words when
	// they are cleared.
	ProjectInstructions string
	// FusionSides is what a fusion lead is told its sides can take in; ""
	// adds nothing. The runtime tells the session again when it changes,
	// and revokes it in words when it no longer applies.
	FusionSides string
	// ContactBrief is the Standing() text of the channel contact's (or
	// group's) register brief (ADR-0015 §3); "" adds nothing. The runtime
	// tells the session again only when it changes, and revokes it in
	// words when it is removed — it shapes tone only.
	ContactBrief string
	// Instructions, when set, replace NusaShell's standing session guidance
	// for a one-off task outside any thread (a web search): the session reads
	// these instead, and is sent no owner profile.
	Instructions string
	// MCPServers are the tool servers the agent gets in this room's
	// session.
	MCPServers []MCPServer
	// Options are the owner's picks of the agent's session options,
	// applied in list order before the turn: agent defaults first, room
	// picks after, the model pick ahead of what it materializes.
	Options valueobject.ConfigSelections
	// Elicit asks the owner for input the agent requests; nil declines
	// every request.
	Elicit Elicitor
	// AlwaysAsk marks a contact-scoped turn: the runtime opens a fresh
	// session that cannot resume the owner's, requires the agent's
	// advertised always-ask mode before prompting, and answers every
	// permission request from the contact's access rules instead of the
	// owner's policy or broker.
	AlwaysAsk bool
	// OnStarted runs once, after the current prompt is sent to the agent.
	// It must not block. Nil skips the notification.
	OnStarted func()
}

// AgentFollow is a run the agent started on its own — a background task it
// launched finished and it woke itself — on the room's live session.
type AgentFollow struct {
	// Agent is the launch configuration the room's session runs under.
	Agent *aggregate.Agent
	// Conversation is the live room. Follow appends exactly one assistant
	// message to it when a held run exists.
	Conversation *aggregate.Conversation
	// Workspace is the directory the agent works in — same meaning as
	// AgentPrompt.Workspace, for the sink's attachments.
	Workspace string
	// Elicit asks the owner for input the agent requests; nil declines
	// every request. Same meaning as AgentPrompt.Elicit.
	Elicit Elicitor
}

// AgentOption is one of an agent's session options (a mode, a model
// parameter, …) other than the model itself.
type AgentOption struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Category    string         `json:"category,omitempty"`
	Type        string         `json:"type"` // select or boolean
	Current     string         `json:"current"`
	Choices     []OptionChoice `json:"choices,omitempty"`
	// Deferred marks an entry that is not a real offered option: a stored
	// pick whose id the session does not offer. It carries the picked value
	// apart from Current — deferred is a stored intent, never the active
	// choice — and the entry disappears when the option materializes.
	Deferred string `json:"deferred,omitempty"`
}

// Offers reports whether value is one this option accepts: a listed choice for
// a select, "true" or "false" for a boolean, and any non-empty value for free
// text. It is the single answer to "may this value be recorded for this
// option" — the picker's validation, the live session's refusal, and the turn
// that replays a stored pick all refuse the same set.
func (o AgentOption) Offers(value string) bool {
	switch o.Type {
	case "select":
		return slices.ContainsFunc(o.Choices, func(c OptionChoice) bool { return c.Value == value })
	case "boolean":
		return value == "true" || value == "false"
	}
	return value != ""
}

// AgentCommand is a slash command an agent session offers. It runs by
// sending "/name input" as the prompt.
type AgentCommand struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Hint        string `json:"hint,omitempty"`
}

// OptionChoice is one value of a select option.
type OptionChoice struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// AgentPromptText is the text one prompt input reaches the agent as: a
// selected path at the very start ("/README.md …") would read as an agent
// command, so it is prefixed with "Reference: "; only a command selection may
// lead the text.
func AgentPromptText(in valueobject.UserInput) string {
	text := in.Text
	if len(in.References) > 0 && in.References[0].Start() == 0 && in.References[0].Kind() != enum.ReferenceCommand && strings.HasPrefix(in.References[0].Label(), "/") {
		text = "Reference: " + text
	}
	return text
}

// AgentPromptCommand reports whether a prompt input reaches the agent as a
// slash command: the agent takes it as a command, not as a message, so app
// context — the standing preamble and the owner's hooks alike — waits for the
// input after it.
func AgentPromptCommand(in valueobject.UserInput) bool {
	return strings.HasPrefix(AgentPromptText(in), "/")
}

// MCPServer is an MCP server an agent gets for a session: a command it
// launches on stdio, or a URL it reaches over http or sse. An agent that
// cannot speak a server's transport goes without that server.
type MCPServer struct {
	Name      string
	Transport enum.MCPTransport // "" is stdio
	Command   string
	Args      []string
	Env       map[string]string
	URL       string
	Headers   map[string]string
	// ThreadEnv names the environment variable that carries the
	// conversation id into a stdio server's process — one process per
	// room. Empty is the ordinary shared server.
	ThreadEnv string
	// Relay marks one of NusaShell's own servers: its calls come back to this
	// process, which judges each one itself.
	Relay bool
	// Live marks a server whose tools the session also reaches through the
	// owner_mcp relay as soon as the server connects. Adding one is no reason
	// to give up a session its agent cannot restore.
	Live bool
}

// MCPEnvForThread is a server's environment for one conversation: the
// threadEnv name, when set, carries the conversation id so the server can
// scope itself to the room. Discovery and listing pass "" — the variable
// is present but empty — and a server without the opt-in gets no variable
// at all.
func MCPEnvForThread(env map[string]string, name, conversationID string) map[string]string {
	if name == "" {
		return env
	}
	next := maps.Clone(env)
	if next == nil {
		next = map[string]string{}
	}
	next[name] = conversationID
	return next
}

// AgentModel is one model an agent offers — or, when the agent advertises
// bracketed variant ids the session options do not declare, the group key
// those member ids share (#285 design B).
type AgentModel struct {
	ID   string
	Name string
	// Current marks the model a new session starts on.
	Current bool
	// Members lists the advertised ids this group key stands for, in advertised
	// order. Empty for a plain id and for a split id.
	Members []AgentModelMember
	// InputModalities is what the agent itself reports the model reads; nil
	// when it does not say.
	InputModalities []enum.Modality
}

// AgentModelMember is one advertised id of a model group.
type AgentModelMember struct {
	ID string
	// Options are the bracket keys of this id that the agent does not declare as
	// session options, as advertised, in bracket order.
	Options valueobject.ConfigSelections
}

// AgentProbe is what one unauthenticated initialize attempt established about
// a candidate definition: whether the harness wants a sign-in first, which
// methods it offers, and the models it reports. Empty Models with AuthNeeded
// false means the harness answered but offers none — still not usable.
type AgentProbe struct {
	AuthNeeded  bool
	AuthMethods []AgentAuthMethod // reuse the type Status already carries
	Models      []string
}

// AgentSession is one session an agent keeps in its own history.
type AgentSession struct {
	ID    string
	Title string
	// Folder is where the session worked.
	Folder string
	// UpdatedAt is its last activity, zero when the agent does not say.
	UpdatedAt time.Time
}

// AgentSessionList is what an agent answers about its sessions. Supported is
// false for an agent that cannot list them or cannot hand one over, which is
// not the same as having none. More says the list was cut short.
type AgentSessionList struct {
	Supported bool
	More      bool
	Sessions  []AgentSession
}

// OptionsState says what an Options answer means for a picker right now.
type OptionsState string

const (
	// OptionsReady is the authoritative offered list — empty included. An
	// empty ready list means the agent offers no session options, and the
	// picker may say so. It never comes from a live session: a session
	// reporting nothing is warming up or shrinking transiently, which is
	// OptionsEmpty instead.
	OptionsReady OptionsState = "ready"
	// OptionsEmpty is a reachable agent whose offered surface is empty at
	// this moment — a live session that has not offered anything yet or
	// just retracted its options. It is transient: the picker should say
	// "nothing offered right now" and offer a refresh, never the permanent
	// "this agent has no options".
	OptionsEmpty OptionsState = "empty"
	// OptionsUnavailable means the agent could not be asked; err carries
	// the cause.
	OptionsUnavailable OptionsState = "unavailable"
)

// OptionsSource says where an offered option list came from. Only
// OptionsSourceSession is the room's live session; catalog and default answers
// are fallback evidence for an idle room, never the options in force now.
type OptionsSource string

const (
	OptionsSourceSession      OptionsSource = "session"
	OptionsSourceCatalog      OptionsSource = "catalog"
	OptionsSourceAgentDefault OptionsSource = "agent-default"
	OptionsSourceNone         OptionsSource = ""
)

// ErrAgentSessionLost marks a Prompt failure the agent reported for a
// session it no longer has. The runtime releases its own session state and
// wraps this sentinel into the returned error chain, so the caller can drop
// the room's stored session handle with errors.Is — without inspecting the
// wire error or its status.
var ErrAgentSessionLost = errors.New("agent session lost")

// ErrAgentHistoryUnsupported marks an agent that cannot hand over the history
// of a session: it offers neither session/load nor the read extension.
var ErrAgentHistoryUnsupported = errors.New("the agent cannot hand over a session's history")

// MissingToolResult stands in for the result of a call the agent's history
// leaves open: the session ended, or the agent does not keep it.
const MissingToolResult = "(no result in the agent's history)"

// ErrAgentModelRefused marks a model pick the agent would not take: the
// pre-wire refusal of an id it never advertised (400) and its own refusal of
// the wire change (502). A room never keeps such a binding.
var ErrAgentModelRefused = errors.New("the agent refused the model")

// AgentRuntime runs turns on external agents — the agent-side counterpart
// of TextModelService. One Prompt is one agent turn: the agent runs its own
// tool loop, streams progress through onEvent, asks approve for permission
// decisions, and the runtime appends the resulting assistant message to
// the conversation — partial and stamped interrupted when ctx ends first.
//
// onEvent and approve may be called from the runtime's own goroutines;
// callers that need ordering serialize inside them.
type AgentRuntime interface {
	Prompt(ctx context.Context, p AgentPrompt, onEvent event.TurnEventHandler, approve Approver) error
	// Follow attaches to a run the agent started without a prompt on the
	// room's live session and records it like a prompted turn: events
	// stream through onEvent, permissions go to approve, and the
	// assistant message is appended — partial and stamped interrupted
	// when ctx ends first. With no such run held for the room it returns
	// nil and appends nothing.
	Follow(ctx context.Context, p AgentFollow, onEvent event.TurnEventHandler, approve Approver) error
	// Models lists the models the agent offers — empty when the agent
	// does not let clients choose.
	Models(ctx context.Context, agent *aggregate.Agent) ([]AgentModel, error)
	// Probe runs one initialize-and-list attempt against a definition that is
	// not stored — the wizard's proof before it registers an agent. It writes
	// nothing: no record, no session kept, no process left behind.
	Probe(ctx context.Context, agent *aggregate.Agent) (AgentProbe, error)
	// Sessions lists the sessions the agent keeps, whichever client opened
	// them, newest first.
	Sessions(ctx context.Context, agent *aggregate.Agent) (AgentSessionList, error)
	// SessionHistory reads one session whole and leaves it as it is: nothing
	// is prompted and no thread is bound to it. The messages carry no times
	// of their own. folder is where the session works; "" looks it up in the
	// agent's list. An agent that cannot hand a session over answers
	// ErrAgentHistoryUnsupported.
	SessionHistory(ctx context.Context, agent *aggregate.Agent, sessionID, folder string) (AgentSession, []entity.Message, error)
	// Options lists the agent's session options for a room: its live
	// session's when one runs, else the best fallback evidence available. State
	// says what the answer means and source says where it came from.
	Options(ctx context.Context, agent *aggregate.Agent, conversationID, modelID string) ([]AgentOption, OptionsState, OptionsSource, error)
	// SetOption applies one option to the room's live session, if any.
	SetOption(ctx context.Context, conversationID, id, value string) error
	// DeleteCommands drops the conversation's stored command report after the
	// room is deleted; absence is success.
	DeleteCommands(ctx context.Context, conversationID string)
	// Commands lists the slash commands the room's agent offers: the live
	// session's once it has reported them, otherwise the last list that
	// conversation's session reported for the same agent. Empty means the
	// agent never reported one here.
	Commands(ctx context.Context, conversationID, agentID string) []AgentCommand
	// Steer delivers input into the room's running turn when the agent
	// takes input mid-turn, and reports whether it did. record is the user
	// line acceptance already committed for this input, nil for the owner's
	// own unrecorded steer; the runtime uses that line's provenance when it
	// announces the fold. appContext is empty or a complete system-reminder
	// text; on the same steer or prompt request it rides as a separate text
	// block after the input — app context the turn was shown, never the
	// input's own words and never an owner message. delivered runs just
	// before the input is recorded in the turn and announced, so the caller
	// can settle its receipt first. False leaves the input with the caller,
	// which sends it after the turn.
	Steer(ctx context.Context, conversationID string, input valueobject.UserInput, record *entity.Message, appContext string, delivered func()) bool
	// Status reports the agent's process: whether it runs, its recent
	// stderr, and how it can be signed in to. It never starts the agent.
	Status(agentID string) AgentStatus
	// Authenticate signs the agent in with one of the methods it offers,
	// starting it when needed. A terminal method cannot run here: it is
	// interactive, so the owner runs SignInCommand in a terminal.
	Authenticate(ctx context.Context, agent *aggregate.Agent, methodID string) error
	// SignInCommand is the command line of one of the agent's terminal
	// sign-in methods, with the environment the agent itself launches
	// with, starting the agent when needed to learn its methods.
	SignInCommand(ctx context.Context, agent *aggregate.Agent, methodID string) (ShellCommand, error)
	// Logout signs the running agent out, when it supports that.
	Logout(ctx context.Context, agent *aggregate.Agent) error
	// Yield asks the room's running turn to stop at its next safe point —
	// once every tool call the agent has reported has finished — so the
	// turn ends in the ordinary way and the caller can start the next
	// prompt with the input the agent could not take mid-turn. It waits
	// for a safe point or the context to end, and reports whether a
	// running turn was marked to yield. Prompt owns the completion barrier.
	Yield(ctx context.Context, conversationID string) bool
	// Release ends the agent-side session bound to a conversation — on
	// delete, or when the agent's configuration changed.
	Release(ctx context.Context, conversationID string)
	// Discard removes one agent-side session a room no longer uses — the
	// one a deleted room had, or the one an edit or a change of runtime
	// left behind — when the agent can delete or close sessions. It starts
	// the agent's process when it must. The room's live session is dropped
	// only when it is that session: a room that already moved on to a new
	// one keeps it.
	Discard(ctx context.Context, agent *aggregate.Agent, conversationID, sessionID string)
	// Warm starts the agent's process ahead of its first prompt.
	Warm(ctx context.Context, agent *aggregate.Agent) error
	// ReapIdle stops the processes of agents that ran nothing for maxIdle,
	// except those kept resident (Agent.AutoStart) and those still holding
	// an agent-launched background task inside its idle ceiling. A room's
	// next prompt starts the process again and restores its session.
	ReapIdle(maxIdle time.Duration)
	// Exclusive runs fn while no agent process launched from executable — a
	// real path or an installation key from SelfUpdate, symlinks resolved —
	// is running; processes running from any version folder of that
	// installation count. It waits for as long as those
	// processes hold work: an operation in flight, an agent-started run or
	// background task, a terminal, or anything heard from the agent in the
	// last few seconds. It then stops them, and holds new launches of that
	// executable until fn returns; a held launch starts afterwards. fn's error
	// is returned as is. Calls for one executable run one at a time.
	Exclusive(ctx context.Context, executable string, fn func(ctx context.Context) error) error
	// Command is the path the agent's command resolves to on the PATH its
	// process launches with. Symlinks are kept, and nothing is started.
	Command(agent *aggregate.Agent) (string, error)
	// Reload stops the processes of one agent so the next prompt launches
	// it with its current configuration.
	Reload(agentID string)
	// Shutdown stops every agent process.
	Shutdown(ctx context.Context) error
}

// AgentState is where an agent process stands.
type AgentState string

const (
	AgentStopped AgentState = "stopped"
	AgentRunning AgentState = "running"
	AgentFailed  AgentState = "error"
)

// AgentAuthMethod is one way an agent can be signed in. A "terminal"
// method is interactive: Command is the command line the owner runs.
type AgentAuthMethod struct {
	ID          string
	Name        string
	Description string
	Type        string
	Command     []string
	// Env is the terminal method's redacted environment projection. It is
	// display data only; SignInCommand reads the agent's original values.
	Env map[string]string
	// LocalBrowser says signing in with this method may open a browser on
	// the machine that runs NusaShell — a device-code flow opens one on
	// another device instead, and terminal/api-key methods open none.
	LocalBrowser bool
}

// AgentSignInPrompt is where an agent's in-flight sign-in sends the owner:
// a URL to open and the message that goes with it.
type AgentSignInPrompt struct {
	URL     string
	Message string
}

// AgentStatus is an agent process as the owner sees it. Logs are the
// latest stderr lines, kept across restarts; AuthMethods come from the
// last launch that got as far as initialize.
type AgentStatus struct {
	State       AgentState
	PID         int
	Uptime      time.Duration
	LastError   string
	Logs        []string
	AuthMethods []AgentAuthMethod
	CanLogout   bool
	AuthNeeded  bool
	// SignInPrompt is the URL an in-flight Authenticate asked the owner to
	// open; nil when no sign-in is waiting on one.
	SignInPrompt *AgentSignInPrompt
}

// AgentCandidate is a known agent CLI found on this host, ready to be
// registered as an Agent.
type AgentCandidate struct {
	ID          string
	Name        string
	Description string
	Command     string
	Args        []string
}

// AgentDetector finds known agent CLIs installed on the host.
type AgentDetector interface {
	Detect() []AgentCandidate
	// Version asks a known agent CLI for its version. known is false for any
	// other command, which is not run.
	Version(ctx context.Context, command string) (version string, known bool)
	// SelfUpdate names the installation behind command when it is a known
	// agent CLI in a layout its own updater is proven to update. The key
	// stays the same across that CLI's versions. ok is false for anything
	// else. Nothing is run.
	SelfUpdate(command string) (installation string, ok bool)
	// RunSelfUpdate runs the CLI's own updater on such an installation and
	// returns once it has exited; the caller reads the version again to
	// learn what is installed. onOutput is called whenever the updater
	// prints, with the percentage it reported (0-100), or -1 when that
	// output names none; calls may be concurrent. It refuses a command
	// SelfUpdate refuses.
	RunSelfUpdate(ctx context.Context, command string, onOutput func(percent int)) error
	// RunInstall runs one install command from the harness catalog in the
	// host's own shell — bash, or PowerShell on Windows — and returns once it
	// has exited. output is the end of what it printed, cleaned for display.
	// onOutput is called whenever it prints, with the percentage it reported
	// (0-100), or -1 when that output names none; calls may be concurrent.
	RunInstall(ctx context.Context, command string, onOutput func(percent int)) (output string, err error)
}

// AgentPackages reads and installs published agent packages.
type AgentPackages interface {
	// Latest is the newest stable version published for a package.
	Latest(ctx context.Context, packageName string) (string, error)
	// Install puts exactly that version of the package under prefix. It
	// returns once the package manager has exited; the caller reads the
	// installation again to learn what is on disk.
	Install(ctx context.Context, prefix, packageName, version string) error
}
