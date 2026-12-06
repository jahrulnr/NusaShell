package enum

// Runtime identifies who runs a conversation's turns. The harness runs
// NusaShell's provider-call loop. An agent runs inference and tools through
// its own session. A studio calls one media model directly. A new kind is
// added here, on the matrix methods, and nowhere else.
type Runtime string

const (
	RuntimeHarness Runtime = "harness"
	RuntimeAgent   Runtime = "agent"
	RuntimeStudio  Runtime = "studio"
)

func (r Runtime) String() string { return string(r) }

// RuntimeOfBinding is the only derivation of a kind from a binding — a
// room's current one, or the one recorded on a reply. A stored studio kind
// is a studio, a stored agent id is an agent, and anything else is the
// harness. The conversation invariant keeps studio and agent mutually
// exclusive; the studio word wins here so a corrupt mixed record cannot
// silently become an agent room. A new kind changes this function, not its
// callers.
func RuntimeOfBinding(agentID string, studio ModelType) Runtime {
	if studio != "" {
		return RuntimeStudio
	}
	if agentID != "" { // binding-constructor
		return RuntimeAgent
	}
	return RuntimeHarness
}

// UsesProviderRoute is provider and model resolution with the chat-role
// fallback. The harness resolves that route; an agent and a studio do not.
func (r Runtime) UsesProviderRoute() bool { return r == RuntimeHarness }

// AcceptsProviderPicks is effort and upstream. They are settings of a
// provider chat call. An agent and a studio take neither.
func (r Runtime) AcceptsProviderPicks() bool { return r == RuntimeHarness }

// HarnessOwnsContext is native compaction and the footer's harness
// estimate. Usage accounting is not this rule: an agent turn records
// usage too.
func (r Runtime) HarnessOwnsContext() bool { return r == RuntimeHarness }

// MirrorsAgentCommands is the agent's command surface. A harness or studio
// room carries NusaShell's own commands.
func (r Runtime) MirrorsAgentCommands() bool { return r == RuntimeAgent }

// QueriesAgentSessionOptions is the agent's session-option catalog and
// the picks stored against it.
func (r Runtime) QueriesAgentSessionOptions() bool { return r == RuntimeAgent }

// ReadsAgentLaunchEnvironment is the bound agent's launch environment,
// including typed [[env:NAME]] resolution.
func (r Runtime) ReadsAgentLaunchEnvironment() bool { return r == RuntimeAgent }

// ReplaysAsAnothersWork is how the harness replays a reply this kind
// wrote: an agent's reply is another runtime's work, not the model's own
// earlier output.
func (r Runtime) ReplaysAsAnothersWork() bool { return r == RuntimeAgent }

// RequiresLocalExecution is where the kind may run. An agent process is
// local; a studio writes generated media into the room workspace through
// the local workspace port. The harness drives a provider from any
// environment.
func (r Runtime) RequiresLocalExecution() bool { return r == RuntimeAgent || r == RuntimeStudio }

// IsConversational reports whether turns run a conversation rather than one direct generation.
func (r Runtime) IsConversational() bool { return r == RuntimeHarness || r == RuntimeAgent }
